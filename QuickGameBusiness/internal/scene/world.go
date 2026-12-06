// Package scene 提供不依赖网络或数据库的共享场景内存运行时。
package scene

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
	"example.local/demo/gen/tables"
)

const (
	defaultMoveSpeed     = 180.0
	defaultMaxPlayers    = 32
	defaultMaxScenes     = 16
	defaultReplayRecords = 10000
	maxBattleSpawnSlots  = 192 // 16×12 出生网格要求每位可加入成员都有唯一格点。
	maxTickElapsed       = 100 * time.Millisecond
	inputExpiry          = 500 * time.Millisecond
	memberExpiry         = 5 * time.Second
	maxNodeIDBytes       = 128
)

// Options 固定场景规则，并允许部署侧调整内存容量上限；零值采用默认容量。
type Options struct {
	MaxPlayersPerRealm int
	MaxScenes          int
	MaxReplayRecords   int
	Rules              Rules
	Map                Map // 启动时固定的原始房间地图；零值沿用旧版 16×12 空地图。
}

type playerKey struct {
	realm  uint32
	player int64
}
type member struct {
	identity       *scenev1.Identity
	membership     string
	x, y           float64
	dx, dy         float64
	inputSequence  uint64
	bombSequence   uint64
	hp             int
	participating  bool
	lastInputAt    time.Time
	lastSeen       time.Time
	lastIntegrated time.Time
}
type sceneState struct {
	instanceID     string
	version        uint64
	members        map[int64]*member
	membersByChunk map[chunkCoord]map[int64]struct{} // 当前成员位置索引，仅查询 AOI 邻域时读取。
	dirtyChunks    map[chunkCoord]uint64             // 区块最近一次相关变化的场景版本。
	globalDirty    uint64                            // 房间级战斗信息最近一次变化版本。
	chunkRevisions map[chunkCoord]uint64             // 地形权威修订号，所有成员共享。
	battle         *battleState
	rules          Rules
	tiles          []Tile // 本场景独占的局内可变副本；创建时复制原图，每局开战时从 World 原图恢复。
	mapWidth       int
	mapHeight      int
}
type replayRecord struct {
	nodeID        string
	epoch         int64
	generation    uint64
	enterSequence uint64
	member        *member
	left          bool
}

// Stats 返回当前内存场景和成员数量，用于 RPC Health，不暴露内部状态对象。
type Stats struct{ SceneCount, MemberCount int }

// World 管理所有区服各自唯一的场景。单令牌串行准入保护成员、版本及防重放屏障，临界区只执行内存操作。
type World struct {
	gate             chan struct{} // 单令牌串行准入；等待者可由 context 取消。
	opts             Options
	legacyDefaultMap bool // 仅未配置地图时启用旧单人入场坐标，显式地图一律从空地选出生格。
	scenes           map[uint32]*sceneState
	replays          map[playerKey]*replayRecord
	tokenSource      func() (string, error)
	pendingCursor    uint32                   // 待确认结果轮转起点；指向上批最后区服之后的区服 ID。
	aoi              map[playerKey]*aoiCursor // 每个有效身份独立维护已宣布的局部视图与流序号。
}

// NewWorld 创建内存场景运行时；实例标识和成员凭据使用密码学随机数，随机源失败时返回错误。
func NewWorld(opts Options) (*World, error) {
	if opts.Rules == (Rules{}) {
		pkg, err := tables.Load(tables.Default())
		if err != nil {
			return nil, err
		}
		row, ok := pkg.BattleRules(1)
		if !ok {
			return nil, errors.New("BattleRules ID=1 is missing")
		}
		opts.Rules = Rules{Fuse: time.Duration(row.FuseMs) * time.Millisecond, MaxBombs: int(row.MaxBombs), Damage: int(row.Damage), InitialHP: int(row.InitialHP), BlastRange: int(row.BlastRange), ConfigVersion: pkg.Version()}
	}
	if err := opts.Rules.validate(); err != nil {
		return nil, err
	}
	if opts.MaxPlayersPerRealm == 0 {
		opts.MaxPlayersPerRealm = defaultMaxPlayers
	}
	if opts.MaxScenes == 0 {
		opts.MaxScenes = defaultMaxScenes
	}
	if opts.MaxReplayRecords == 0 {
		opts.MaxReplayRecords = defaultReplayRecords
	}
	legacyDefaultMap := opts.Map.Width == 0 && opts.Map.Height == 0 && len(opts.Map.Tiles) == 0
	if legacyDefaultMap {
		opts.Map = DefaultMap()
	}
	if err := opts.Map.Validate(opts.MaxPlayersPerRealm); err != nil {
		return nil, fmt.Errorf("invalid scene map: %w", err)
	}
	opts.Map.Tiles = append([]Tile(nil), opts.Map.Tiles...)
	if opts.MaxPlayersPerRealm < 1 || opts.MaxScenes < 1 || opts.MaxReplayRecords < 1 {
		return nil, errors.New("scene capacities must be positive")
	}
	if opts.MaxPlayersPerRealm > maxBattleSpawnSlots {
		return nil, errors.New("scene player capacity exceeds unique battle spawn slots")
	}
	gate := make(chan struct{}, 1)
	gate <- struct{}{}
	return &World{gate: gate, opts: opts, legacyDefaultMap: legacyDefaultMap, scenes: make(map[uint32]*sceneState), replays: make(map[playerKey]*replayRecord), aoi: make(map[playerKey]*aoiCursor), tokenSource: randomToken}, nil
}

// MinimumAOIMessageBytes 返回服务端可承载最坏局部视图和一次完整 AOI 变更的保守最小消息上限。
func (w *World) MinimumAOIMessageBytes() int {
	players := w.opts.MaxPlayersPerRealm
	bombs := players * w.opts.Rules.MaxBombs
	return 50<<10 + bombs*224
}

func (w *World) lockContext(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.gate:
	}
	if err := ctx.Err(); err != nil {
		w.unlock()
		return err
	}
	return nil
}

func (w *World) unlock() { w.gate <- struct{}{} }

func randomToken() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
func validIdentity(id *scenev1.Identity) bool {
	return id != nil && id.RealmId != 0 && id.PlayerId > 0 && id.NodeId != "" && len(id.NodeId) <= maxNodeIDBytes && id.Epoch > 0 && id.Generation > 0
}
func keyFor(id *scenev1.Identity) playerKey { return playerKey{id.RealmId, id.PlayerId} }
func sameIdentity(a, b *scenev1.Identity) bool {
	return a != nil && b != nil && a.RealmId == b.RealmId && a.PlayerId == b.PlayerId && a.NodeId == b.NodeId && a.Epoch == b.Epoch && a.Generation == b.Generation
}
func stale() scenev1.Status { return scenev1.Status_STATUS_STALE_MEMBERSHIP }

// Enter 幂等处理同一代身份的入场序号，并保留离场后的序号墓碑以阻止迟到重试复活。
func (w *World) Enter(req *scenev1.EnterRequest, now time.Time) (*scenev1.EnterResponse, error) {
	return w.EnterContext(context.Background(), req, now)
}

// EnterContext 在可取消的串行准入后处理入场；过期请求不会等待锁后再提交状态。
func (w *World) EnterContext(ctx context.Context, req *scenev1.EnterRequest, now time.Time) (*scenev1.EnterResponse, error) {
	resp := &scenev1.EnterResponse{}
	if req == nil || !validIdentity(req.Identity) || req.EnterSequence == 0 {
		resp.Status = scenev1.Status_STATUS_INVALID
		return resp, nil
	}
	id := req.Identity
	k := keyFor(id)
	if err := w.lockContext(ctx); err != nil {
		return nil, err
	}
	defer w.unlock()
	record, exists := w.replays[k]
	newRecord := !exists
	replacing := false
	if exists {
		switch {
		case id.Epoch < record.epoch:
			resp.Status = stale()
			return resp, nil
		case id.Epoch == record.epoch && id.NodeId != record.nodeID:
			// 同一 epoch 只能由原 node 续接，避免不同所有者借更高 generation 并发接管。
			resp.Status = stale()
			return resp, nil
		case id.Epoch == record.epoch && id.Generation < record.generation:
			resp.Status = stale()
			return resp, nil
		case id.Epoch > record.epoch || id.Generation > record.generation:
			replacing = true
		default:
			if req.EnterSequence < record.enterSequence {
				resp.Status = stale()
				return resp, nil
			}
			if req.EnterSequence == record.enterSequence {
				if record.left || record.member == nil {
					resp.Status = stale()
					return resp, nil
				}
				resp.Status = scenev1.Status_STATUS_OK
				resp.Membership = record.member.membership
				resp.Snapshot = snapshotLocked(id.RealmId, w.scenes[id.RealmId])
				return resp, nil
			}
		}
	}
	if newRecord && len(w.replays) >= w.opts.MaxReplayRecords {
		resp.Status = scenev1.Status_STATUS_CAPACITY
		return resp, nil
	}
	s := w.scenes[id.RealmId]
	if s == nil && len(w.scenes) >= w.opts.MaxScenes {
		resp.Status = scenev1.Status_STATUS_CAPACITY
		return resp, nil
	}
	oldMember := (*member)(nil)
	if replacing && record.member != nil {
		oldMember = record.member
	}
	if s != nil {
		occupant := s.members[id.PlayerId]
		if occupant != nil && occupant != oldMember {
			resp.Status = stale()
			return resp, nil
		}
		memberCount := len(s.members)
		if occupant == oldMember && oldMember != nil {
			memberCount--
		}
		if memberCount >= w.opts.MaxPlayersPerRealm {
			resp.Status = scenev1.Status_STATUS_CAPACITY
			return resp, nil
		}
	}
	shouldStart := s != nil && (s.battle == nil || s.battle.phase == gamev1.BattlePhase_BATTLE_PHASE_WAITING)
	if shouldStart {
		count := len(s.members)
		if oldMember != nil {
			count--
		}
		shouldStart = count+1 >= 2
	}
	startID := ""
	if shouldStart {
		var startErr error
		startID, startErr = w.tokenSource()
		if startErr != nil {
			return nil, startErr
		}
	}
	// 所有可能失败的随机生成先于共享状态修改，确保凭据失败不会半途摘除旧成员。
	instanceID := ""
	if s == nil {
		var err error
		instanceID, err = w.tokenSource()
		if err != nil {
			return nil, err
		}
	}
	credential, err := w.tokenSource()
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil {
		s = newSceneState(instanceID, w.opts.Map, w.opts.Rules)
	}
	if oldMember != nil {
		// 身份换代与显式 Leave 具有相同战斗语义；新身份不会继承旧参战资格。
		delete(w.aoi, k)
		oldChunk := memberChunk(oldMember)
		w.memberLeft(s, id.PlayerId)
		w.removeMemberIndex(s, oldMember)
		delete(s.members, id.PlayerId)
		w.markSceneDirty(s, []chunkCoord{oldChunk}, []int64{id.PlayerId}, true)
	}
	spawnX, spawnY := 512.0, 384.0
	if !w.legacyDefaultMap {
		spawnX, spawnY = firstOpenSpawn(s.tiles, s.mapWidth, s.mapHeight)
	}
	m := &member{identity: cloneIdentity(id), membership: credential, x: spawnX, y: spawnY, lastSeen: now, lastIntegrated: now}
	w.scenes[id.RealmId] = s
	s.members[id.PlayerId] = m
	w.addMemberIndex(s, m)
	w.replays[k] = &replayRecord{nodeID: id.NodeId, epoch: id.Epoch, generation: id.Generation, enterSequence: req.EnterSequence, member: m}
	w.markSceneDirty(s, []chunkCoord{memberChunk(m)}, []int64{id.PlayerId}, false)
	if shouldStart {
		w.beginBattle(id.RealmId, s, now, startID)
	}
	resp.Status = scenev1.Status_STATUS_OK
	resp.Membership = credential
	resp.Snapshot = snapshotLocked(id.RealmId, s)
	return resp, nil
}

// Move 校验成员凭据并仅接受严格递增的输入序号；方向只允许八个单位方向。
func (w *World) Move(req *scenev1.MoveRequest, now time.Time) (*scenev1.MoveResponse, error) {
	return w.MoveContext(context.Background(), req, now)
}

// MoveContext 在提交移动输入前检查取消状态，避免排队超时的请求迟到后改变方向或序号。
func (w *World) MoveContext(ctx context.Context, req *scenev1.MoveRequest, now time.Time) (*scenev1.MoveResponse, error) {
	resp := &scenev1.MoveResponse{}
	if req == nil || !validIdentity(req.Identity) || req.Membership == "" {
		resp.Status = scenev1.Status_STATUS_INVALID
		return resp, nil
	}
	if (req.DirectionX == 0 && req.DirectionY == 0) || absInt32(req.DirectionX) > 1 || absInt32(req.DirectionY) > 1 {
		resp.Status = scenev1.Status_STATUS_INVALID
		return resp, nil
	}
	if err := w.lockContext(ctx); err != nil {
		return nil, err
	}
	defer w.unlock()
	m := w.currentMember(req.Identity, req.Membership)
	if m == nil {
		resp.Status = stale()
		return resp, nil
	}
	s := w.scenes[req.Identity.RealmId]
	if s.battle != nil && s.battle.phase != gamev1.BattlePhase_BATTLE_PHASE_WAITING && (s.battle.phase != gamev1.BattlePhase_BATTLE_PHASE_ACTIVE || m.hp == 0 || !m.participating) {
		resp.Status = scenev1.Status_STATUS_UNAVAILABLE
		return resp, nil
	}
	if req.InputSequence <= m.inputSequence {
		resp.Status = scenev1.Status_STATUS_OK
		return resp, nil
	}
	if now.Before(m.lastIntegrated) {
		resp.Status = scenev1.Status_STATUS_INVALID
		return resp, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	oldChunk := memberChunk(m)
	if integrateMember(m, s.tiles, s.mapWidth, s.mapHeight, now) {
		w.moveMemberIndex(s, m, oldChunk)
		w.markSceneDirty(s, []chunkCoord{oldChunk, memberChunk(m)}, []int64{req.Identity.PlayerId}, false)
	}
	m.inputSequence = req.InputSequence
	m.dx = float64(req.DirectionX)
	m.dy = float64(req.DirectionY)
	length := math.Hypot(m.dx, m.dy)
	m.dx /= length
	m.dy /= length
	m.lastInputAt = now
	m.lastSeen = now
	resp.Status = scenev1.Status_STATUS_OK
	return resp, nil
}
func absInt32(v int32) int64 {
	n := int64(v)
	if n < 0 {
		return -n
	}
	return n
}

// Heartbeat 仅续租当前身份及成员凭据对应的成员。
func (w *World) Heartbeat(req *scenev1.HeartbeatRequest, now time.Time) (*scenev1.HeartbeatResponse, error) {
	return w.HeartbeatContext(context.Background(), req, now)
}

// HeartbeatContext 只在调用未取消且身份有效时续租当前成员。
func (w *World) HeartbeatContext(ctx context.Context, req *scenev1.HeartbeatRequest, now time.Time) (*scenev1.HeartbeatResponse, error) {
	resp := &scenev1.HeartbeatResponse{}
	if req == nil || !validIdentity(req.Identity) || req.Membership == "" {
		resp.Status = scenev1.Status_STATUS_INVALID
		return resp, nil
	}
	if err := w.lockContext(ctx); err != nil {
		return nil, err
	}
	defer w.unlock()
	m := w.currentMember(req.Identity, req.Membership)
	if m == nil {
		resp.Status = stale()
		return resp, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.lastSeen = now
	if cursor := w.aoi[keyFor(req.Identity)]; cursor != nil && cursor.membership == req.Membership && sameIdentity(cursor.identity, req.Identity) {
		resp.LatestSeq = cursor.seq
	}
	resp.Status = scenev1.Status_STATUS_OK
	return resp, nil
}

// Leave 删除当前成员并保留 tombstone，使相同 enter_sequence 无法重新创建成员。
func (w *World) Leave(req *scenev1.LeaveRequest, now time.Time) (*scenev1.LeaveResponse, error) {
	return w.LeaveContext(context.Background(), req, now)
}

// LeaveContext 在移除成员和写入 tombstone 前检查取消，避免超时离场的迟到副作用。
func (w *World) LeaveContext(ctx context.Context, req *scenev1.LeaveRequest, now time.Time) (*scenev1.LeaveResponse, error) {
	resp := &scenev1.LeaveResponse{}
	if req == nil || !validIdentity(req.Identity) || req.Membership == "" {
		resp.Status = scenev1.Status_STATUS_INVALID
		return resp, nil
	}
	if err := w.lockContext(ctx); err != nil {
		return nil, err
	}
	defer w.unlock()
	m := w.currentMember(req.Identity, req.Membership)
	if m == nil {
		resp.Status = stale()
		return resp, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := w.scenes[req.Identity.RealmId]
	if s.battle != nil {
		w.memberLeft(s, req.Identity.PlayerId)
	}
	oldChunk := memberChunk(m)
	w.removeMemberIndex(s, m)
	delete(s.members, req.Identity.PlayerId)
	delete(w.aoi, keyFor(req.Identity))
	w.markSceneDirty(s, []chunkCoord{oldChunk}, []int64{req.Identity.PlayerId}, false)
	r := w.replays[keyFor(req.Identity)]
	r.member = nil
	r.left = true
	if len(s.members) == 0 && s.battle == nil {
		delete(w.scenes, req.Identity.RealmId)
	}
	resp.Status = scenev1.Status_STATUS_OK
	return resp, nil
}

// Snapshot 返回指定区服场景的独立快照；不存在的场景返回错误且不会隐式创建。
func (w *World) Snapshot(realm uint32) (*gamev1.SceneSnapshot, error) {
	return w.SnapshotContext(context.Background(), realm)
}

// SnapshotContext 以与写操作相同的串行边界读取快照，锁等待可被 deadline 取消。
func (w *World) SnapshotContext(ctx context.Context, realm uint32) (*gamev1.SceneSnapshot, error) {
	if err := w.lockContext(ctx); err != nil {
		return nil, err
	}
	defer w.unlock()
	s := w.scenes[realm]
	if s == nil {
		return nil, errors.New("realm scene does not exist")
	}
	return snapshotLocked(realm, s), nil
}

// Stats 在同一把状态锁下读取场景和成员数量，避免 Health 返回彼此不一致的计数。
func (w *World) Stats() Stats {
	stats, _ := w.StatsContext(context.Background())
	return stats
}

// StatsContext 在与场景修改相同的串行边界读取计数，取消时不返回半成品数据。
func (w *World) StatsContext(ctx context.Context) (Stats, error) {
	if err := w.lockContext(ctx); err != nil {
		return Stats{}, err
	}
	defer w.unlock()
	stats := Stats{SceneCount: len(w.scenes)}
	for _, s := range w.scenes {
		stats.MemberCount += len(s.members)
	}
	return stats, nil
}

// Tick 积分每位成员最多 100 ms 的位移；长时间暂停会丢弃超额时间，避免恢复时瞬移。
func (w *World) Tick(now time.Time) {
	_ = w.TickContext(context.Background(), now)
}

// TickContext 使用同一串行准入保护模拟状态；被取消的等待 Tick 不会在稍后清理成员。
func (w *World) TickContext(ctx context.Context, now time.Time) error {
	if err := w.lockContext(ctx); err != nil {
		return err
	}
	defer w.unlock()
	for realm, s := range w.scenes {
		for player, m := range s.members {
			if now.Sub(m.lastSeen) >= memberExpiry {
				if s.battle != nil {
					w.memberLeft(s, player)
				}
				w.rebuildMemberIndex(s)
				oldChunk := memberChunk(m)
				delete(s.members, player)
				delete(w.aoi, keyFor(m.identity))
				w.removeMemberIndex(s, m)
				w.markSceneDirty(s, []chunkCoord{oldChunk}, []int64{player}, false)
				if r := w.replays[keyFor(m.identity)]; r != nil {
					r.member = nil
					r.left = true
				}
				continue
			}
			if s.battle != nil && (s.battle.phase != gamev1.BattlePhase_BATTLE_PHASE_ACTIVE || !m.participating || m.hp <= 0) {
				// 非活动参战者不再积分已缓存方向，避免死亡或结算后继续移动。
				m.dx, m.dy = 0, 0
				m.lastIntegrated = now
				continue
			}
			oldChunk := memberChunk(m)
			if integrateMember(m, s.tiles, s.mapWidth, s.mapHeight, now) {
				w.moveMemberIndex(s, m, oldChunk)
				w.markSceneDirty(s, []chunkCoord{oldChunk, memberChunk(m)}, []int64{player}, false)
			}
		}
		w.tickBattle(realm, s, now)
		if len(s.members) == 0 && s.battle == nil {
			delete(w.scenes, realm)
		}
	}
	return nil
}

// integrateMember 仅积分 Tick 时刻前 100ms 窗口中、且属于输入有效期的交集，暂停超出窗口后不会补算旧位移。
func integrateMember(m *member, tiles []Tile, mapWidth, mapHeight int, now time.Time) bool {
	start := m.lastIntegrated
	if windowStart := now.Add(-maxTickElapsed); windowStart.After(start) {
		start = windowStart
	}
	if m.lastInputAt.After(start) {
		start = m.lastInputAt
	}
	end := now
	inputEnd := m.lastInputAt.Add(inputExpiry)
	if inputEnd.Before(end) {
		end = inputEnd
	}
	if now.Before(m.lastIntegrated) {
		return false
	}
	m.lastIntegrated = now
	moved := false
	if end.After(start) && (m.dx != 0 || m.dy != 0) {
		distance := defaultMoveSpeed * end.Sub(start).Seconds()
		oldX, oldY := m.x, m.y
		x := math.Max(playerRadius, math.Min(float64(mapWidth*mapTileSize)-playerRadius, m.x+m.dx*distance))
		if !collidesCircle(tiles, mapWidth, mapHeight, x, m.y, playerRadius) {
			m.x = x
		}
		y := math.Max(playerRadius, math.Min(float64(mapHeight*mapTileSize)-playerRadius, m.y+m.dy*distance))
		if !collidesCircle(tiles, mapWidth, mapHeight, m.x, y, playerRadius) {
			m.y = y
		}
		moved = m.x != oldX || m.y != oldY
	}
	if !now.Before(inputEnd) {
		m.dx = 0
		m.dy = 0
	}
	return moved
}

func (w *World) currentMember(id *scenev1.Identity, credential string) *member {
	r := w.replays[keyFor(id)]
	if r == nil || r.nodeID != id.NodeId || r.epoch != id.Epoch || r.generation != id.Generation || r.left || r.member == nil || !sameIdentity(r.member.identity, id) || r.member.membership != credential {
		return nil
	}
	return r.member
}
func cloneIdentity(id *scenev1.Identity) *scenev1.Identity {
	return &scenev1.Identity{RealmId: id.RealmId, PlayerId: id.PlayerId, NodeId: id.NodeId, Epoch: id.Epoch, Generation: id.Generation}
}
func snapshotLocked(realm uint32, s *sceneState) *gamev1.SceneSnapshot {
	out := &gamev1.SceneSnapshot{InstanceId: s.instanceID, RealmId: realm, SceneId: 1, Version: s.version, MapWidth: uint32(s.mapWidth * mapTileSize), MapHeight: uint32(s.mapHeight * mapTileSize), MoveSpeed: defaultMoveSpeed}
	ids := make([]int64, 0, len(s.members))
	for id := range s.members {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		m := s.members[id]
		out.Players = append(out.Players, &gamev1.ScenePlayer{PlayerId: id, Generation: m.identity.Generation, X: float32(m.x), Y: float32(m.y), Hp: uint32(m.hp), Participating: m.participating})
	}
	renderBattle(s, out)
	return out
}
