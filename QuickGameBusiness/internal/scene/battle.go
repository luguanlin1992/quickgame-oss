package scene

import (
	"context"
	"errors"
	"math"
	"sort"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
	"google.golang.org/protobuf/proto"
)

const (
	gridSize         = 64.0
	explosionDisplay = 500 * time.Millisecond
	defaultFuse      = 3 * time.Second
)

// Rules 是一局开始时固定使用的战斗规则。
type Rules struct {
	Fuse          time.Duration
	MaxBombs      int
	Damage        int
	InitialHP     int
	BlastRange    int // 每个方向最多传播的格数，范围为 1–32。
	ConfigVersion string
}

func defaultRules() Rules {
	return Rules{Fuse: defaultFuse, MaxBombs: 4, Damage: 10, InitialHP: 100, BlastRange: 3, ConfigVersion: "default"}
}
func (r Rules) validate() error {
	if r.Fuse <= 0 || r.Fuse/time.Millisecond > time.Duration(math.MaxUint32) || r.MaxBombs < 1 || r.Damage < 1 || r.InitialHP < 1 || r.BlastRange < 1 || r.BlastRange > 32 || uint64(r.InitialHP) > math.MaxInt32 || uint64(r.Damage) > math.MaxUint32 || r.MaxBombs > math.MaxInt32 {
		return errors.New("battle rules are outside supported range")
	}
	return nil
}

type bomb struct {
	id       string
	owner    int64
	x, y     float64
	explodes time.Time
}

// Cell 表示地图上的整数格坐标，X 向右、Y 向下。
type Cell struct{ X, Y int }

var blastDirections = [...]Cell{{X: -1}, {X: 1}, {Y: -1}, {Y: 1}}

// blastCells 在同一份不可变地图快照上计算单枚炸弹影响的格子与软墙；障碍格被命中后立即截断该方向。
func blastCells(tiles []Tile, width, height, centerX, centerY, rangeCells int) (hitCells []Cell, destroyed []Cell) {
	if width <= 0 || height <= 0 || len(tiles) != width*height || centerX < 0 || centerY < 0 || centerX >= width || centerY >= height || rangeCells <= 0 {
		return nil, nil
	}
	hitCells = append(hitCells, Cell{X: centerX, Y: centerY})
	for _, dir := range blastDirections {
		for distance := 1; distance <= rangeCells; distance++ {
			x, y := centerX+dir.X*distance, centerY+dir.Y*distance
			if x < 0 || y < 0 || x >= width || y >= height {
				break
			}
			cell := Cell{X: x, Y: y}
			switch tiles[y*width+x] {
			case 1:
				break
			case 2:
				hitCells = append(hitCells, cell)
				destroyed = append(destroyed, cell)
				break
			default:
				hitCells = append(hitCells, cell)
				continue
			}
			break
		}
	}
	return hitCells, destroyed
}

func blastTouchesPlayer(cells []Cell, x, y, radius float64) bool {
	for _, cell := range cells {
		left, top := float64(cell.X)*gridSize, float64(cell.Y)*gridSize
		closestX := math.Max(left, math.Min(x, left+gridSize))
		closestY := math.Max(top, math.Min(y, top+gridSize))
		dx, dy := x-closestX, y-closestY
		if dx*dx+dy*dy <= radius*radius {
			return true
		}
	}
	return false
}

type explosion struct {
	id      string
	x, y    float64
	expires time.Time
	cells   []Cell // 爆炸展示使用结算时记录的受影响格，不能因软墙已销毁而重新扩散。
}
type participant struct {
	hp   int
	left bool
}

// battleState 仅由 World 单令牌保护；SETTLING 保留待确认结果，FINISHED 保留已发布结果至展示期结束。
type battleState struct {
	phase         gamev1.BattlePhase // 本局生命周期阶段；只有 ACTIVE 接受战斗输入和伤害结算。
	id            string
	started       time.Time // 结算记录使用的本局开始时间。
	ended         time.Time // SETTLING 时为判定时刻，FINISHED 时为确认时刻并驱动展示期。
	participants  map[int64]*participant
	bombs         map[string]*bomb
	explosions    map[string]*explosion
	winner        int64
	draw          bool
	result        *gamev1.SceneBattleResult          // 确认后对客户端发布，保留到本局展示结束。
	pending       *scenev1.PendingResult             // 未确认前不随订阅者或成员离场删除。
	bombsByChunk  map[chunkCoord]map[string]struct{} // 炸弹中心所在区块索引，供 AOI 局部枚举。
	blastsByChunk map[chunkCoord]map[string]struct{} // 爆炸影响格所在区块索引。
}

func (w *World) beginBattle(_ uint32, s *sceneState, now time.Time, id string) {
	ids := memberIDs(s)
	if len(ids) < 2 {
		return
	}
	b := &battleState{phase: gamev1.BattlePhase_BATTLE_PHASE_ACTIVE, id: id, started: now, participants: make(map[int64]*participant), bombs: make(map[string]*bomb), explosions: make(map[string]*explosion), bombsByChunk: make(map[chunkCoord]map[string]struct{}), blastsByChunk: make(map[chunkCoord]map[string]struct{})}
	// 每局从原始房间地图恢复局内副本；出生点按稳定成员顺序分配空地格。
	oldTiles := append([]Tile(nil), s.tiles...)
	s.tiles = append(s.tiles[:0], w.opts.Map.Tiles...)
	w.markChangedTileRevisions(s, oldTiles)
	spawn := openSpawns(s.tiles, s.mapWidth, s.mapHeight)
	for i, player := range ids {
		m := s.members[player]
		m.participating = true
		m.hp = w.opts.Rules.InitialHP
		// 单人等待场景保留旧坐标；正式开局时所有出生点都位于不同网格中心。
		m.x, m.y = spawn[i][0], spawn[i][1]
		m.dx, m.dy = 0, 0
		m.lastIntegrated = now
		b.participants[player] = &participant{hp: w.opts.Rules.InitialHP}
	}
	s.battle = b
	w.rebuildMemberIndex(s)
	w.markSceneDirty(s, nil, nil, true)
}

func memberIDs(s *sceneState) []int64 {
	ids := make([]int64, 0, len(s.members))
	for id := range s.members {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// PlaceBombContext 使用成员凭据和严格递增序号创建权威炸弹；重复序号幂等成功但不重复放置。
func (w *World) PlaceBombContext(ctx context.Context, req *scenev1.PlaceBombRequest, now time.Time) (*scenev1.PlaceBombResponse, error) {
	resp := &scenev1.PlaceBombResponse{}
	if req == nil || !validIdentity(req.Identity) || req.Membership == "" || req.InputSequence == 0 {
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
	if s.battle == nil || s.battle.phase != gamev1.BattlePhase_BATTLE_PHASE_ACTIVE || !m.participating || m.hp <= 0 {
		resp.Status = scenev1.Status_STATUS_UNAVAILABLE
		return resp, nil
	}
	if req.InputSequence <= m.bombSequence {
		resp.Status = scenev1.Status_STATUS_OK
		return resp, nil
	}
	if now.Before(m.lastIntegrated) {
		resp.Status = scenev1.Status_STATUS_INVALID
		return resp, nil
	}
	owned := 0
	for _, b := range s.battle.bombs {
		if b.owner == req.Identity.PlayerId {
			owned++
		}
	}
	if owned >= w.opts.Rules.MaxBombs {
		resp.Status = scenev1.Status_STATUS_CAPACITY
		return resp, nil
	}
	// 在随机 ID 与取消检查完成前只对副本积分；失败请求不得推进位置、时间戳或版本。
	candidate := *m
	oldChunk := memberChunk(m)
	integrateMember(&candidate, s.tiles, s.mapWidth, s.mapHeight, now)
	id, err := w.tokenSource()
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	tileX, tileY := int(candidate.x/gridSize), int(candidate.y/gridSize)
	if tileX < 0 || tileY < 0 || tileX >= s.mapWidth || tileY >= s.mapHeight || s.tiles[tileY*s.mapWidth+tileX] != 0 {
		resp.Status = scenev1.Status_STATUS_UNAVAILABLE
		return resp, nil
	}
	x := float64(tileX)*gridSize + gridSize/2
	y := float64(tileY)*gridSize + gridSize/2
	m.x, m.y = candidate.x, candidate.y
	m.dx, m.dy = candidate.dx, candidate.dy
	m.lastIntegrated = candidate.lastIntegrated
	newBomb := &bomb{id: id, owner: req.Identity.PlayerId, x: x, y: y, explodes: now.Add(w.opts.Rules.Fuse)}
	s.battle.bombs[id] = newBomb
	w.moveMemberIndex(s, m, oldChunk)
	w.addBombIndex(s, newBomb)
	m.bombSequence = req.InputSequence
	m.lastSeen = now
	w.markSceneDirty(s, []chunkCoord{oldChunk, memberChunk(m), chunkForPosition(x, y)}, []int64{req.Identity.PlayerId}, false)
	resp.Status = scenev1.Status_STATUS_OK
	return resp, nil
}

func (w *World) tickBattle(realm uint32, s *sceneState, now time.Time) bool {
	b := s.battle
	if b == nil {
		return false
	}
	if b.phase == gamev1.BattlePhase_BATTLE_PHASE_FINISHED && !now.Before(b.ended.Add(3*time.Second)) {
		id, err := w.tokenSource()
		if err != nil {
			return false
		}
		s.battle = nil
		for _, m := range s.members {
			m.participating = false
			m.hp = 0
		}
		if len(s.members) >= 2 {
			w.beginBattle(realm, s, now, id)
		} else {
			w.restoreWaitingMap(s)
		}
		w.markSceneDirty(s, nil, nil, true)
		return true
	}
	dirtyChunks := make([]chunkCoord, 0)
	dirtyPlayers := make([]int64, 0)
	expiredBlast := false
	for id, e := range b.explosions {
		if !now.Before(e.expires) {
			w.removeExplosionIndex(s, e)
			for c := range cellChunks(e.cells) {
				dirtyChunks = append(dirtyChunks, c)
			}
			delete(b.explosions, id)
			expiredBlast = true
		}
	}
	if b.phase != gamev1.BattlePhase_BATTLE_PHASE_ACTIVE {
		if expiredBlast {
			w.markSceneDirty(s, dirtyChunks, nil, false)
		}
		return expiredBlast
	}
	expired := make([]*bomb, 0)
	for _, bo := range b.bombs {
		if !now.Before(bo.explodes) {
			expired = append(expired, bo)
		}
	}
	if len(expired) == 0 {
		if expiredBlast {
			w.markSceneDirty(s, dirtyChunks, nil, false)
		}
		return expiredBlast
	}
	damage := make(map[int64]int)
	// 所有射线均读取 Tick 开始时的格子快照，避免迭代顺序让后续炸弹穿过刚炸毁的软墙。
	mapAtTickStart := append([]Tile(nil), s.tiles...)
	destroyed := make(map[Cell]struct{})
	for _, bo := range expired {
		centerX, centerY := int(bo.x/gridSize), int(bo.y/gridSize)
		hitCells, destroyedCells := blastCells(mapAtTickStart, s.mapWidth, s.mapHeight, centerX, centerY, w.opts.Rules.BlastRange)
		explosionCells := append([]Cell(nil), hitCells...)
		for _, cell := range destroyedCells {
			destroyed[cell] = struct{}{}
		}
		for player, p := range b.participants {
			m := s.members[player]
			if p.hp > 0 && m != nil && !p.left && blastTouchesPlayer(hitCells, m.x, m.y, 12) {
				damage[player] += w.opts.Rules.Damage
			}
		}
		w.removeBombIndex(s, bo)
		delete(b.bombs, bo.id)
		e := &explosion{id: bo.id, x: bo.x, y: bo.y, expires: now.Add(explosionDisplay), cells: explosionCells}
		b.explosions[bo.id] = e
		w.addExplosionIndex(s, e)
		for c := range cellChunks(hitCells) {
			dirtyChunks = append(dirtyChunks, c)
		}
	}
	destroyedCells := make([]Cell, 0, len(destroyed))
	for cell := range destroyed {
		index := cell.Y*s.mapWidth + cell.X
		if s.tiles[index] != 0 {
			s.tiles[index] = 0
			destroyedCells = append(destroyedCells, cell)
		}
	}
	dirtyChunks = append(dirtyChunks, w.incrementChunkRevisions(s, destroyedCells)...)
	for player, d := range damage {
		p := b.participants[player]
		p.hp -= d
		if p.hp < 0 {
			p.hp = 0
		}
		if m := s.members[player]; m != nil {
			m.hp = p.hp
			dirtyChunks = append(dirtyChunks, memberChunk(m))
			dirtyPlayers = append(dirtyPlayers, player)
		}
	}
	survivors := int64(0)
	alive := 0
	for player, p := range b.participants {
		if p.hp > 0 && !p.left {
			alive++
			survivors = player
		}
	}
	if alive <= 1 {
		b.phase = gamev1.BattlePhase_BATTLE_PHASE_SETTLING
		b.ended = now
		b.winner = survivors
		b.draw = alive == 0
		b.pending = pendingFor(realm, s, b, w.opts.Rules)
		w.markSceneDirty(s, dirtyChunks, dirtyPlayers, true)
	} else {
		w.markSceneDirty(s, dirtyChunks, dirtyPlayers, false)
	}
	return true
}

// memberLeft 清除离场成员的未爆炸炸弹；不足两名存活参战者时作废本局，不生成战果。
func (w *World) memberLeft(s *sceneState, player int64) {
	b := s.battle
	if b == nil {
		return
	}
	dirty := make([]chunkCoord, 0)
	if m := s.members[player]; m != nil {
		dirty = append(dirty, memberChunk(m))
	}
	if p := b.participants[player]; p != nil {
		p.left = true
	}
	for id, bo := range b.bombs {
		if bo.owner == player {
			w.removeBombIndex(s, bo)
			dirty = append(dirty, chunkForPosition(bo.x, bo.y))
			delete(b.bombs, id)
		}
	}
	if b.phase == gamev1.BattlePhase_BATTLE_PHASE_ACTIVE {
		alive := 0
		for id, p := range b.participants {
			if p.hp > 0 && !p.left && s.members[id] != nil {
				alive++
			}
		}
		if alive < 2 {
			s.battle = nil
			for _, m := range s.members {
				m.participating = false
				m.hp = 0
			}
			w.restoreWaitingMap(s)
			w.markSceneDirty(s, nil, []int64{player}, true)
			return
		}
	}
	w.markSceneDirty(s, dirty, []int64{player}, false)
}

// restoreWaitingMap 恢复房间原图，并把因此落入障碍的等待成员移到最近的可用空地格。
// 调用时由 World 单令牌保护；成员按玩家 ID 稳定处理，避免多人重定位占用同一格。
func (w *World) restoreWaitingMap(s *sceneState) {
	oldTiles := append([]Tile(nil), s.tiles...)
	s.tiles = append(s.tiles[:0], w.opts.Map.Tiles...)
	ids := memberIDs(s)
	reserved := make([][2]float64, 0, len(ids))
	for _, id := range ids {
		m := s.members[id]
		if !collidesCircle(s.tiles, s.mapWidth, s.mapHeight, m.x, m.y, playerRadius) {
			reserved = append(reserved, [2]float64{m.x, m.y})
		}
	}
	spawns := openSpawns(s.tiles, s.mapWidth, s.mapHeight)
	for _, id := range ids {
		m := s.members[id]
		if !collidesCircle(s.tiles, s.mapWidth, s.mapHeight, m.x, m.y, playerRadius) {
			continue
		}
		best := -1
		bestDistance := math.Inf(1)
		for i, spawn := range spawns {
			if collidesCircle(s.tiles, s.mapWidth, s.mapHeight, spawn[0], spawn[1], playerRadius) || occupiedByMember(spawn, reserved) {
				continue
			}
			dx, dy := spawn[0]-m.x, spawn[1]-m.y
			distance := dx*dx + dy*dy
			if distance < bestDistance {
				best, bestDistance = i, distance
			}
		}
		if best < 0 {
			// 地图启动校验保证配置人数有足够空格；若运行时人数超出该上限，保留原坐标以免瞬移到障碍内无可用目标。
			continue
		}
		m.x, m.y = spawns[best][0], spawns[best][1]
		m.dx, m.dy = 0, 0
		reserved = append(reserved, spawns[best])
	}
	w.rebuildMemberIndex(s)
	w.markChangedTileRevisions(s, oldTiles)
}

// markChangedTileRevisions 为批量地图恢复推进所有受影响区块的权威修订号。
func (w *World) markChangedTileRevisions(s *sceneState, previous []Tile) {
	changed := make([]Cell, 0)
	for i, tile := range s.tiles {
		if tile != previous[i] {
			changed = append(changed, Cell{X: i % s.mapWidth, Y: i / s.mapWidth})
		}
	}
	w.markTileCells(s, changed)
}

func occupiedByMember(spawn [2]float64, positions [][2]float64) bool {
	for _, position := range positions {
		dx, dy := spawn[0]-position[0], spawn[1]-position[1]
		if dx*dx+dy*dy < (2*playerRadius)*(2*playerRadius) {
			return true
		}
	}
	return false
}

// PendingResultsContext 返回按区服轮转的有界待确认结果，避免故障区服长期占满批次。
func (w *World) PendingResultsContext(ctx context.Context, limit int) ([]*scenev1.PendingResult, error) {
	if err := w.lockContext(ctx); err != nil {
		return nil, err
	}
	defer w.unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		return []*scenev1.PendingResult{}, nil
	}
	realms := make([]uint32, 0)
	for realm, s := range w.scenes {
		if s.battle != nil && s.battle.pending != nil {
			realms = append(realms, realm)
		}
	}
	sort.Slice(realms, func(i, j int) bool { return realms[i] < realms[j] })
	out := make([]*scenev1.PendingResult, 0, limit)
	if len(realms) == 0 {
		w.pendingCursor = 0
		return out, nil
	}
	start := sort.Search(len(realms), func(i int) bool { return realms[i] >= w.pendingCursor })
	if start == len(realms) {
		start = 0
	}
	for n := 0; n < len(realms) && len(out) < limit; n++ {
		realm := realms[(start+n)%len(realms)]
		out = append(out, clonePending(w.scenes[realm].battle.pending))
	}
	// 下次从本批最后一个区服之后开始，limit>1 时也不会重复占用批次首位。
	lastIndex := (start + len(out) - 1) % len(realms)
	w.pendingCursor = realms[(lastIndex+1)%len(realms)]
	return out, nil
}
func clonePending(p *scenev1.PendingResult) *scenev1.PendingResult {
	return proto.Clone(p).(*scenev1.PendingResult)
}

// AckResultContext 仅在区服和 battle_id 同时匹配时发布已持久化结果。
func (w *World) AckResultContext(ctx context.Context, realm uint32, battleID string, now time.Time) (scenev1.Status, error) {
	if err := w.lockContext(ctx); err != nil {
		return scenev1.Status_STATUS_UNSPECIFIED, err
	}
	defer w.unlock()
	s := w.scenes[realm]
	if s == nil || s.battle == nil || s.battle.id != battleID {
		return scenev1.Status_STATUS_STALE_MEMBERSHIP, nil
	}
	if s.battle.phase == gamev1.BattlePhase_BATTLE_PHASE_FINISHED && s.battle.result != nil {
		// 持久化方可在响应丢失后重试；已确认的同一战局幂等成功且不延长展示时间。
		return scenev1.Status_STATUS_OK, nil
	}
	if s.battle.pending == nil {
		return scenev1.Status_STATUS_STALE_MEMBERSHIP, nil
	}
	if err := ctx.Err(); err != nil {
		return scenev1.Status_STATUS_UNSPECIFIED, err
	}
	b := s.battle
	b.phase = gamev1.BattlePhase_BATTLE_PHASE_FINISHED
	b.ended = now
	b.result = &gamev1.SceneBattleResult{BattleId: b.id, WinnerId: b.winner, Draw: b.draw}
	b.pending = nil
	w.markSceneDirty(s, nil, nil, true)
	return scenev1.Status_STATUS_OK, nil
}

func renderBattle(s *sceneState, out *gamev1.SceneSnapshot) {
	renderBattleMetadata(s, out)
	if s.battle == nil {
		return
	}
	b := s.battle
	bombIDs := make([]string, 0, len(b.bombs))
	for id := range b.bombs {
		bombIDs = append(bombIDs, id)
	}
	sort.Strings(bombIDs)
	for _, id := range bombIDs {
		bo := b.bombs[id]
		out.Bombs = append(out.Bombs, &gamev1.SceneBomb{BombId: bo.id, OwnerId: bo.owner, X: float32(bo.x), Y: float32(bo.y), ExplodeAtUnixMs: bo.explodes.UnixMilli()})
	}
	explosionIDs := make([]string, 0, len(b.explosions))
	for id := range b.explosions {
		explosionIDs = append(explosionIDs, id)
	}
	sort.Strings(explosionIDs)
	for _, id := range explosionIDs {
		e := b.explosions[id]
		out.Explosions = append(out.Explosions, &gamev1.SceneExplosion{BombId: e.id, X: float32(e.x), Y: float32(e.y), ExpiresAtUnixMs: e.expires.UnixMilli()})
	}
}

func renderBattleMetadata(s *sceneState, out *gamev1.SceneSnapshot) {
	rules := s.rules
	if rules == (Rules{}) {
		rules = defaultRules()
	}
	if s.battle == nil {
		out.Phase = gamev1.BattlePhase_BATTLE_PHASE_WAITING
		out.Rules = rulesProto(rules)
		return
	}
	b := s.battle
	out.Phase = b.phase
	out.BattleId = b.id
	out.Rules = rulesProto(rules)
	if b.result != nil {
		out.Result = proto.Clone(b.result).(*gamev1.SceneBattleResult)
	}
}

func renderLocalBattle(s *sceneState, out *gamev1.SceneSnapshot, visible map[chunkCoord]struct{}) {
	if s.battle == nil {
		return
	}
	b := s.battle
	bombIDs := make([]string, 0)
	explosionIDs := make([]string, 0)
	for c := range visible {
		for id := range b.bombsByChunk[c] {
			bombIDs = append(bombIDs, id)
		}
		for id := range b.blastsByChunk[c] {
			explosionIDs = append(explosionIDs, id)
		}
	}
	sort.Strings(bombIDs)
	sort.Strings(explosionIDs)
	for _, id := range bombIDs {
		if bo := b.bombs[id]; bo != nil {
			out.Bombs = append(out.Bombs, &gamev1.SceneBomb{BombId: bo.id, OwnerId: bo.owner, X: float32(bo.x), Y: float32(bo.y), ExplodeAtUnixMs: bo.explodes.UnixMilli()})
		}
	}
	for _, id := range uniqueStrings(explosionIDs) {
		if e := b.explosions[id]; e != nil {
			if _, centerVisible := visible[chunkForPosition(e.x, e.y)]; !centerVisible {
				continue
			}
			out.Explosions = append(out.Explosions, &gamev1.SceneExplosion{BombId: e.id, X: float32(e.x), Y: float32(e.y), ExpiresAtUnixMs: e.expires.UnixMilli()})
		}
	}
}

func uniqueStrings(in []string) []string {
	if len(in) < 2 {
		return in
	}
	out := in[:1]
	for _, v := range in[1:] {
		if v != out[len(out)-1] {
			out = append(out, v)
		}
	}
	return out
}
func rulesProto(r Rules) *gamev1.BattleRules {
	return &gamev1.BattleRules{ConfigVersion: r.ConfigVersion, FuseMs: uint32(r.Fuse / time.Millisecond), MaxBombs: uint32(r.MaxBombs), Damage: uint32(r.Damage), InitialHp: uint32(r.InitialHP), BlastRange: uint32(r.BlastRange)}
}

func pendingFor(realm uint32, s *sceneState, b *battleState, r Rules) *scenev1.PendingResult {
	p := &scenev1.PendingResult{RealmId: realm, BattleId: b.id, ConfigVersion: r.ConfigVersion, StartedAtUnixMs: b.started.UnixMilli(), EndedAtUnixMs: b.ended.UnixMilli(), WinnerId: b.winner}
	for _, id := range memberIDs(s) {
		part := b.participants[id]
		if part != nil {
			m := s.members[id]
			p.Participants = append(p.Participants, &scenev1.PendingParticipantResult{PlayerId: id, FinalHp: uint32(part.hp), Left: part.left || m == nil})
		}
	}
	// 离场成员不在当前 member map 中，仍需写入不可变结算名单。
	for id, part := range b.participants {
		found := false
		for _, v := range p.Participants {
			if v.PlayerId == id {
				found = true
				break
			}
		}
		if !found {
			p.Participants = append(p.Participants, &scenev1.PendingParticipantResult{PlayerId: id, FinalHp: uint32(part.hp), Left: true})
		}
	}
	sort.Slice(p.Participants, func(i, j int) bool { return p.Participants[i].PlayerId < p.Participants[j].PlayerId })
	return p
}
