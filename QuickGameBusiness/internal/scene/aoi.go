package scene

import (
	"context"
	"encoding/binary"
	"errors"
	"sort"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
	"google.golang.org/protobuf/proto"
)

const aoiChunkSize = 16

// ViewRef 标识一个当前有效的场景成员订阅；身份和 membership 必须同时匹配。
type ViewRef struct {
	Identity   *scenev1.Identity
	Membership string
}

// ViewUpdate 将一条增量绑定到成员身份，避免批量响应串到其他会话。
type ViewUpdate struct {
	Identity   *scenev1.Identity
	Membership string
	Patch      *gamev1.ScenePatch
}

type aoiCursor struct {
	identity   *scenev1.Identity
	membership string
	seq        uint64 // 最近一个已加入 RPC 响应的补丁序号。
	version    uint64 // 已检查到的场景版本；脏区块不相关时只推进此值。
	snapshot   *gamev1.SceneSnapshot
	visible    map[chunkCoord]struct{} // 上一份已宣布视图的区块集合，用于识别 AOI 边界变化。
}

type chunkCoord struct{ x, y int }

func newSceneState(instanceID string, m Map, rules Rules) *sceneState {
	s := &sceneState{instanceID: instanceID, members: make(map[int64]*member), membersByChunk: make(map[chunkCoord]map[int64]struct{}), dirtyChunks: make(map[chunkCoord]uint64), chunkRevisions: make(map[chunkCoord]uint64), rules: rules, tiles: append([]Tile(nil), m.Tiles...), mapWidth: m.Width, mapHeight: m.Height}
	for cy := 0; cy < (m.Height+aoiChunkSize-1)/aoiChunkSize; cy++ {
		for cx := 0; cx < (m.Width+aoiChunkSize-1)/aoiChunkSize; cx++ {
			s.chunkRevisions[chunkCoord{cx, cy}] = 1
		}
	}
	return s
}

func memberChunk(m *member) chunkCoord {
	return chunkCoord{int(m.x/gridSize) / aoiChunkSize, int(m.y/gridSize) / aoiChunkSize}
}
func chunkForPosition(x, y float64) chunkCoord {
	return chunkCoord{int(x/gridSize) / aoiChunkSize, int(y/gridSize) / aoiChunkSize}
}
func (w *World) addMemberIndex(s *sceneState, m *member) {
	c := memberChunk(m)
	if s.membersByChunk[c] == nil {
		s.membersByChunk[c] = make(map[int64]struct{})
	}
	s.membersByChunk[c][m.identity.PlayerId] = struct{}{}
}
func (w *World) removeMemberIndex(s *sceneState, m *member) {
	c := memberChunk(m)
	delete(s.membersByChunk[c], m.identity.PlayerId)
	if len(s.membersByChunk[c]) == 0 {
		delete(s.membersByChunk, c)
	}
}
func (w *World) moveMemberIndex(s *sceneState, m *member, old chunkCoord) {
	next := memberChunk(m)
	if old == next {
		return
	}
	delete(s.membersByChunk[old], m.identity.PlayerId)
	if len(s.membersByChunk[old]) == 0 {
		delete(s.membersByChunk, old)
	}
	if s.membersByChunk[next] == nil {
		s.membersByChunk[next] = make(map[int64]struct{})
	}
	s.membersByChunk[next][m.identity.PlayerId] = struct{}{}
}
func (w *World) rebuildMemberIndex(s *sceneState) {
	s.membersByChunk = make(map[chunkCoord]map[int64]struct{}, len(s.members))
	for _, m := range s.members {
		w.addMemberIndex(s, m)
	}
}

func (w *World) markSceneDirty(s *sceneState, chunks []chunkCoord, _ []int64, global bool) {
	s.version++
	for _, c := range chunks {
		s.dirtyChunks[c] = s.version
	}
	if global {
		s.globalDirty = s.version
	}
}

func (w *World) markTileCells(s *sceneState, cells []Cell) []chunkCoord {
	chunks := w.incrementChunkRevisions(s, cells)
	if len(chunks) > 0 {
		w.markSceneDirty(s, chunks, nil, false)
	}
	return chunks
}

func (w *World) incrementChunkRevisions(s *sceneState, cells []Cell) []chunkCoord {
	set := make(map[chunkCoord]struct{})
	for _, cell := range cells {
		c := chunkCoord{cell.X / aoiChunkSize, cell.Y / aoiChunkSize}
		set[c] = struct{}{}
	}
	chunks := make([]chunkCoord, 0, len(set))
	for c := range set {
		chunks = append(chunks, c)
		s.chunkRevisions[c]++
	}
	return chunks
}

func addIDIndex(index map[chunkCoord]map[string]struct{}, c chunkCoord, id string) {
	if index[c] == nil {
		index[c] = make(map[string]struct{})
	}
	index[c][id] = struct{}{}
}
func removeIDIndex(index map[chunkCoord]map[string]struct{}, c chunkCoord, id string) {
	delete(index[c], id)
	if len(index[c]) == 0 {
		delete(index, c)
	}
}
func (w *World) addBombIndex(s *sceneState, b *bomb) {
	addIDIndex(s.battle.bombsByChunk, chunkForPosition(b.x, b.y), b.id)
}
func (w *World) removeBombIndex(s *sceneState, b *bomb) {
	removeIDIndex(s.battle.bombsByChunk, chunkForPosition(b.x, b.y), b.id)
}
func (w *World) addExplosionIndex(s *sceneState, e *explosion) {
	for c := range cellChunks(e.cells) {
		addIDIndex(s.battle.blastsByChunk, c, e.id)
	}
}
func (w *World) removeExplosionIndex(s *sceneState, e *explosion) {
	for c := range cellChunks(e.cells) {
		removeIDIndex(s.battle.blastsByChunk, c, e.id)
	}
}
func cellChunks(cells []Cell) map[chunkCoord]struct{} {
	out := make(map[chunkCoord]struct{})
	for _, v := range cells {
		out[chunkCoord{v.X / aoiChunkSize, v.Y / aoiChunkSize}] = struct{}{}
	}
	return out
}

func visibleChunks(own *member, s *sceneState) map[chunkCoord]struct{} {
	cx, cy := memberChunk(own).x, memberChunk(own).y
	out := make(map[chunkCoord]struct{}, 9)
	for y := cy - 1; y <= cy+1; y++ {
		for x := cx - 1; x <= cx+1; x++ {
			if x >= 0 && y >= 0 && x*aoiChunkSize < s.mapWidth && y*aoiChunkSize < s.mapHeight {
				out[chunkCoord{x, y}] = struct{}{}
			}
		}
	}
	return out
}

func viewDirty(s *sceneState, c *aoiCursor, own *member) bool {
	if c.version == s.version {
		return false
	}
	if s.globalDirty > c.version {
		return true
	}
	now := visibleChunks(own, s)
	if len(now) != len(c.visible) {
		return true
	}
	for ch := range now {
		if _, ok := c.visible[ch]; !ok {
			return true
		}
	}
	for ch := range now {
		if s.dirtyChunks[ch] > c.version {
			return true
		}
	}
	for ch := range c.visible {
		if s.dirtyChunks[ch] > c.version {
			return true
		}
	}
	return false
}

// ViewSnapshotContext 返回完整局部视图并以单调递增序号建立新基准。
func (w *World) ViewSnapshotContext(ctx context.Context, id *scenev1.Identity, membership string) (*gamev1.SceneSnapshot, error) {
	return w.ViewSnapshotLimitContext(ctx, id, membership, 0)
}

// ViewSnapshotLimitContext 在响应确认可装入 RPC 上限后才提交基准，失败不会改变同步游标。
func (w *World) ViewSnapshotLimitContext(ctx context.Context, id *scenev1.Identity, membership string, maxBytes int) (*gamev1.SceneSnapshot, error) {
	if !validIdentity(id) || membership == "" {
		return nil, errors.New("invalid scene view identity")
	}
	if err := w.lockContext(ctx); err != nil {
		return nil, err
	}
	defer w.unlock()
	m := w.currentMember(id, membership)
	if m == nil {
		return nil, errors.New("stale scene membership")
	}
	s := w.scenes[id.RealmId]
	key := keyFor(id)
	seq := uint64(1)
	if previous := w.aoi[key]; previous != nil && previous.membership == membership && sameIdentity(previous.identity, id) && previous.snapshot.GetInstanceId() == s.instanceID {
		seq = previous.seq + 1
	}
	view := localSnapshot(id.RealmId, s, m)
	view.StreamSeq = seq
	if maxBytes > 0 {
		response := &scenev1.ViewSnapshotResponse{Status: scenev1.Status_STATUS_OK, Identity: cloneIdentity(id), Membership: membership, Snapshot: view}
		if proto.Size(response) > maxBytes {
			return nil, errors.New("scene view exceeds RPC message limit")
		}
	}
	cursor := &aoiCursor{identity: cloneIdentity(id), membership: membership, seq: seq, version: s.version, snapshot: view, visible: visibleChunks(m, s)}
	w.aoi[key] = cursor
	return proto.Clone(view).(*gamev1.SceneSnapshot), nil
}

// PollViewsContext 只为当前有效订阅者计算待发视图；场景版本未变时不构造或序列化局部快照。
func (w *World) PollViewsContext(ctx context.Context, refs []ViewRef) ([]ViewUpdate, error) {
	return w.PollViewsLimitContext(ctx, refs, 0)
}

// PollViewsLimitContext 按 protobuf 编码上限截取批次；未纳入响应的订阅者游标不会前移。
func (w *World) PollViewsLimitContext(ctx context.Context, refs []ViewRef, maxBytes int) ([]ViewUpdate, error) {
	if err := w.lockContext(ctx); err != nil {
		return nil, err
	}
	defer w.unlock()
	out := make([]ViewUpdate, 0, len(refs))
	responseSize := proto.Size(&scenev1.PollViewsResponse{Status: scenev1.Status_STATUS_OK})
	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !validIdentity(ref.Identity) || ref.Membership == "" {
			continue
		}
		m := w.currentMember(ref.Identity, ref.Membership)
		if m == nil {
			continue
		}
		s := w.scenes[ref.Identity.RealmId]
		key := keyFor(ref.Identity)
		cursor := w.aoi[key]
		if cursor == nil || cursor.membership != ref.Membership || !sameIdentity(cursor.identity, ref.Identity) || cursor.snapshot == nil {
			continue
		}
		if !viewDirty(s, cursor, m) {
			cursor.version = s.version
			cursor.visible = visibleChunks(m, s)
			continue
		}
		current := localSnapshot(ref.Identity.RealmId, s, m)
		patch := diffSnapshot(cursor.snapshot, current)
		if patch == nil {
			cursor.version, cursor.snapshot, cursor.visible = s.version, current, visibleChunks(m, s)
			continue
		}
		patch.BaseSeq, patch.StreamSeq = cursor.seq, cursor.seq+1
		update := ViewUpdate{Identity: cloneIdentity(ref.Identity), Membership: ref.Membership, Patch: patch}
		itemSize := proto.Size(updateToProto(update))
		candidateSize := responseSize + protobufRepeatedSize(itemSize)
		if maxBytes > 0 && candidateSize > maxBytes {
			patch = compactTileChanges(patch, current)
			update.Patch = patch
			itemSize = proto.Size(updateToProto(update))
			candidateSize = responseSize + protobufRepeatedSize(itemSize)
		}
		if maxBytes > 0 && candidateSize > maxBytes {
			// 单个变更仍超过预算时保留游标并继续处理后续成员，避免队首成员阻塞整批。
			continue
		}
		out = append(out, update)
		responseSize = candidateSize
		cursor.seq++
		cursor.version, cursor.snapshot, cursor.visible = s.version, current, visibleChunks(m, s)
	}
	return out, nil
}

func updateToProto(u ViewUpdate) *scenev1.ViewUpdate {
	return &scenev1.ViewUpdate{Identity: u.Identity, Membership: u.Membership, Patch: u.Patch}
}
func updatesToProto(in []ViewUpdate) []*scenev1.ViewUpdate {
	out := make([]*scenev1.ViewUpdate, 0, len(in))
	for _, v := range in {
		out = append(out, updateToProto(v))
	}
	return out
}
func protobufRepeatedSize(n int) int { return 1 + varintSize(uint64(n)) + n }
func varintSize(n uint64) int {
	size := 1
	for n >= 0x80 {
		n >>= 7
		size++
	}
	return size
}

func localSnapshot(realm uint32, s *sceneState, own *member) *gamev1.SceneSnapshot {
	visible := visibleChunks(own, s)
	out := &gamev1.SceneSnapshot{InstanceId: s.instanceID, RealmId: realm, SceneId: 1, Version: s.version, MapWidth: uint32(s.mapWidth * mapTileSize), MapHeight: uint32(s.mapHeight * mapTileSize), MoveSpeed: defaultMoveSpeed}
	coords := make([]chunkCoord, 0, len(visible))
	for c := range visible {
		coords = append(coords, c)
	}
	sort.Slice(coords, func(i, j int) bool {
		if coords[i].y == coords[j].y {
			return coords[i].x < coords[j].x
		}
		return coords[i].y < coords[j].y
	})
	for _, c := range coords {
		chunk := mapChunk(s, c)
		out.MapChunks = append(out.MapChunks, chunk)
	}
	idSet := make(map[int64]struct{})
	for c := range visible {
		for id := range s.membersByChunk[c] {
			idSet[id] = struct{}{}
		}
	}
	idSet[own.identity.PlayerId] = struct{}{}
	ids := make([]int64, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		m := s.members[id]
		_, inAOI := visible[memberChunk(m)]
		if id == own.identity.PlayerId || inAOI {
			out.Players = append(out.Players, &gamev1.ScenePlayer{PlayerId: id, Generation: m.identity.Generation, X: float32(m.x), Y: float32(m.y), Hp: uint32(max(m.hp, 0)), Participating: m.participating})
		}
	}
	renderBattleMetadata(s, out)
	renderLocalBattle(s, out, visible)
	out.BlastChunks = make([]*gamev1.SceneBlastChunk, 0)
	if s.battle != nil {
		for _, c := range coords {
			out.BlastChunks = append(out.BlastChunks, blastChunk(s, c))
		}
	}
	return out
}

func mapChunk(s *sceneState, c chunkCoord) *gamev1.SceneMapChunk {
	x0, y0 := c.x*aoiChunkSize, c.y*aoiChunkSize
	width, height := min(aoiChunkSize, s.mapWidth-x0), min(aoiChunkSize, s.mapHeight-y0)
	chunk := &gamev1.SceneMapChunk{X: uint32(c.x), Y: uint32(c.y), Width: uint32(width), Height: uint32(height), Revision: s.chunkRevisions[c], Tiles: make([]byte, 0, width*height)}
	for y := y0; y < y0+height; y++ {
		for x := x0; x < x0+width; x++ {
			chunk.Tiles = append(chunk.Tiles, byte(s.tiles[y*s.mapWidth+x]))
		}
	}
	return chunk
}

func blastChunk(s *sceneState, c chunkCoord) *gamev1.SceneBlastChunk {
	x0, y0 := c.x*aoiChunkSize, c.y*aoiChunkSize
	width, height := min(aoiChunkSize, s.mapWidth-x0), min(aoiChunkSize, s.mapHeight-y0)
	data := make([]byte, width*height*8)
	ids := make([]string, 0, len(s.battle.blastsByChunk[c]))
	for id := range s.battle.blastsByChunk[c] {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		e := s.battle.explosions[id]
		if e == nil {
			continue
		}
		for _, cell := range e.cells {
			if cell.X >= x0 && cell.X < x0+width && cell.Y >= y0 && cell.Y < y0+height {
				idx := ((cell.Y-y0)*width + (cell.X - x0)) * 8
				v := uint64(e.expires.UnixMilli())
				if v > binary.LittleEndian.Uint64(data[idx:idx+8]) {
					binary.LittleEndian.PutUint64(data[idx:idx+8], v)
				}
			}
		}
	}
	return &gamev1.SceneBlastChunk{X: uint32(c.x), Y: uint32(c.y), Width: uint32(width), Height: uint32(height), ExpiresAtUnixMsLe: data}
}

// compactTileChanges 在逐格补丁超过消息预算时以当前完整区块替代；区块最多 16×16，因而路径有严格大小界。
func compactTileChanges(p *gamev1.ScenePatch, current *gamev1.SceneSnapshot) *gamev1.ScenePatch {
	if len(p.TileChanges) == 0 {
		return p
	}
	changed := make(map[chunkCoord]bool)
	for _, tile := range p.TileChanges {
		changed[chunkCoord{int(tile.X) / aoiChunkSize, int(tile.Y) / aoiChunkSize}] = true
	}
	for _, chunk := range current.MapChunks {
		c := chunkCoord{int(chunk.X), int(chunk.Y)}
		if changed[c] {
			p.ChunksEntered = append(p.ChunksEntered, chunk)
		}
	}
	p.TileChanges = nil
	return p
}

func diffSnapshot(old, now *gamev1.SceneSnapshot) *gamev1.ScenePatch {
	p := &gamev1.ScenePatch{InstanceId: now.InstanceId}
	oldChunks := make(map[chunkCoord]*gamev1.SceneMapChunk)
	newChunks := make(map[chunkCoord]*gamev1.SceneMapChunk)
	for _, c := range old.MapChunks {
		oldChunks[chunkCoord{int(c.X), int(c.Y)}] = c
	}
	for _, c := range now.MapChunks {
		newChunks[chunkCoord{int(c.X), int(c.Y)}] = c
	}
	coords := make([]chunkCoord, 0, len(newChunks))
	for c := range newChunks {
		coords = append(coords, c)
	}
	sort.Slice(coords, func(i, j int) bool {
		if coords[i].y == coords[j].y {
			return coords[i].x < coords[j].x
		}
		return coords[i].y < coords[j].y
	})
	oldCoords := make([]chunkCoord, 0, len(oldChunks))
	for c := range oldChunks {
		oldCoords = append(oldCoords, c)
	}
	sort.Slice(oldCoords, func(i, j int) bool {
		if oldCoords[i].y == oldCoords[j].y {
			return oldCoords[i].x < oldCoords[j].x
		}
		return oldCoords[i].y < oldCoords[j].y
	})
	for _, c := range oldCoords {
		prev := oldChunks[c]
		if newChunks[c] == nil {
			p.ChunksLeft = append(p.ChunksLeft, &gamev1.SceneChunkRef{X: uint32(c.x), Y: uint32(c.y)})
			continue
		}
		cur := newChunks[c]
		if !equalChunkShape(prev, cur) {
			p.ChunksEntered = append(p.ChunksEntered, cur)
			continue
		}
		// 合并窗口中遗漏的中间修订无法由逐格差异表示；整块绝对状态同时覆盖净值未变的恢复场景。
		if cur.Revision > prev.Revision+1 {
			p.ChunksEntered = append(p.ChunksEntered, cur)
			continue
		}
		changed := false
		for i, v := range cur.Tiles {
			if prev.Tiles[i] != v {
				changed = true
			}
		}
		if changed {
			for i, v := range cur.Tiles {
				if prev.Tiles[i] != v {
					p.TileChanges = append(p.TileChanges, &gamev1.SceneTileChange{X: uint32(c.x*aoiChunkSize + i%int(cur.Width)), Y: uint32(c.y*aoiChunkSize + i/int(cur.Width)), Tile: uint32(v), Revision: cur.Revision})
				}
			}
		}
	}
	for _, c := range coords {
		if oldChunks[c] == nil {
			p.ChunksEntered = append(p.ChunksEntered, newChunks[c])
		}
	}
	oldPlayers := map[int64]*gamev1.ScenePlayer{}
	newPlayers := map[int64]*gamev1.ScenePlayer{}
	for _, v := range old.Players {
		oldPlayers[v.PlayerId] = v
	}
	for _, v := range now.Players {
		newPlayers[v.PlayerId] = v
	}
	oldPlayerIDs := make([]int64, 0, len(oldPlayers))
	for id := range oldPlayers {
		oldPlayerIDs = append(oldPlayerIDs, id)
	}
	sort.Slice(oldPlayerIDs, func(i, j int) bool { return oldPlayerIDs[i] < oldPlayerIDs[j] })
	for _, id := range oldPlayerIDs {
		prev := oldPlayers[id]
		cur := newPlayers[id]
		if cur == nil {
			p.PlayersLeft = append(p.PlayersLeft, id)
			continue
		}
		ch := &gamev1.ScenePlayerChange{PlayerId: id}
		changed := false
		if prev.X != cur.X {
			v := cur.X
			ch.X = &v
			changed = true
		}
		if prev.Y != cur.Y {
			v := cur.Y
			ch.Y = &v
			changed = true
		}
		if prev.Hp != cur.Hp {
			v := cur.Hp
			ch.Hp = &v
			changed = true
		}
		if prev.Participating != cur.Participating {
			v := cur.Participating
			ch.Participating = &v
			changed = true
		}
		if changed {
			p.PlayersChanged = append(p.PlayersChanged, ch)
		}
	}
	newPlayerIDs := make([]int64, 0, len(newPlayers))
	for id := range newPlayers {
		newPlayerIDs = append(newPlayerIDs, id)
	}
	sort.Slice(newPlayerIDs, func(i, j int) bool { return newPlayerIDs[i] < newPlayerIDs[j] })
	for _, id := range newPlayerIDs {
		v := newPlayers[id]
		if oldPlayers[id] == nil {
			p.PlayersEntered = append(p.PlayersEntered, v)
		}
	}
	oldBombs := map[string]*gamev1.SceneBomb{}
	newBombs := map[string]*gamev1.SceneBomb{}
	for _, v := range old.Bombs {
		oldBombs[v.BombId] = v
	}
	for _, v := range now.Bombs {
		newBombs[v.BombId] = v
	}
	oldBombIDs := make([]string, 0, len(oldBombs))
	for id := range oldBombs {
		oldBombIDs = append(oldBombIDs, id)
	}
	sort.Strings(oldBombIDs)
	for _, id := range oldBombIDs {
		if newBombs[id] == nil {
			p.BombsLeft = append(p.BombsLeft, id)
		}
	}
	newBombIDs := make([]string, 0, len(newBombs))
	for id := range newBombs {
		newBombIDs = append(newBombIDs, id)
	}
	sort.Strings(newBombIDs)
	for _, id := range newBombIDs {
		v := newBombs[id]
		if oldBombs[id] == nil {
			p.BombsEntered = append(p.BombsEntered, v)
		}
	}
	oldBlast := map[chunkCoord]*gamev1.SceneBlastChunk{}
	for _, b := range old.BlastChunks {
		oldBlast[chunkCoord{int(b.X), int(b.Y)}] = b
	}
	for _, b := range now.BlastChunks {
		c := chunkCoord{int(b.X), int(b.Y)}
		if prev := oldBlast[c]; prev == nil || !proto.Equal(prev, b) {
			p.BlastChunksChanged = append(p.BlastChunksChanged, b)
		}
	}
	oldBlastCoords := make([]chunkCoord, 0, len(oldBlast))
	for c := range oldBlast {
		oldBlastCoords = append(oldBlastCoords, c)
	}
	sort.Slice(oldBlastCoords, func(i, j int) bool {
		if oldBlastCoords[i].y == oldBlastCoords[j].y {
			return oldBlastCoords[i].x < oldBlastCoords[j].x
		}
		return oldBlastCoords[i].y < oldBlastCoords[j].y
	})
	for _, c := range oldBlastCoords {
		b := oldBlast[c]
		if findBlast(now.BlastChunks, c) == nil {
			p.BlastChunksChanged = append(p.BlastChunksChanged, &gamev1.SceneBlastChunk{X: uint32(c.x), Y: uint32(c.y), Width: b.Width, Height: b.Height, ExpiresAtUnixMsLe: make([]byte, int(b.Width*b.Height)*8)})
		}
	}
	if old.Phase != now.Phase || old.BattleId != now.BattleId || !proto.Equal(old.Rules, now.Rules) || !proto.Equal(old.Result, now.Result) {
		p.Battle = &gamev1.SceneBattleState{Phase: now.Phase, Rules: proto.Clone(now.Rules).(*gamev1.BattleRules), BattleId: now.BattleId}
		if now.Result != nil {
			p.Battle.Result = proto.Clone(now.Result).(*gamev1.SceneBattleResult)
		}
	}
	if !patchHasChanges(p) {
		return nil
	}
	return p
}
func equalChunkShape(a, b *gamev1.SceneMapChunk) bool {
	return a.Width == b.Width && a.Height == b.Height && len(a.Tiles) == len(b.Tiles)
}
func findBlast(in []*gamev1.SceneBlastChunk, c chunkCoord) *gamev1.SceneBlastChunk {
	for _, b := range in {
		if int(b.X) == c.x && int(b.Y) == c.y {
			return b
		}
	}
	return nil
}
func patchHasChanges(p *gamev1.ScenePatch) bool {
	return len(p.ChunksEntered)+len(p.ChunksLeft)+len(p.TileChanges)+len(p.PlayersEntered)+len(p.PlayersChanged)+len(p.PlayersLeft)+len(p.BombsEntered)+len(p.BombsLeft)+len(p.BlastChunksChanged) > 0 || p.Battle != nil
}
