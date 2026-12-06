package scene

import (
	"context"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
	"google.golang.org/protobuf/proto"
)

func enterAOITest(t *testing.T, w *World, realm uint32, player int64, generation uint64, now time.Time) (*scenev1.Identity, string) {
	t.Helper()
	id := &scenev1.Identity{RealmId: realm, PlayerId: player, NodeId: "node", Epoch: 1, Generation: generation}
	resp, err := w.Enter(&scenev1.EnterRequest{Identity: id, EnterSequence: 1}, now)
	if err != nil || resp.GetStatus() != scenev1.Status_STATUS_OK {
		t.Fatalf("Enter = %v, %v", resp, err)
	}
	return id, resp.GetMembership()
}

func TestAOIChunkRevisionIsSharedAcrossMembersAndResnapshot(t *testing.T) {
	w, err := NewWorld(Options{Map: Map{Width: 16, Height: 16, Tiles: make([]Tile, 256)}, MaxPlayersPerRealm: 2})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id1, m1 := enterAOITest(t, w, 1, 7, 1, now)
	id2, m2 := enterAOITest(t, w, 1, 9, 1, now)
	if _, err = w.ViewSnapshotContext(context.Background(), id1, m1); err != nil {
		t.Fatal(err)
	}
	if _, err = w.ViewSnapshotContext(context.Background(), id2, m2); err != nil {
		t.Fatal(err)
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	s.tiles[3] = 2
	w.markTileCells(s, []Cell{{X: 3, Y: 0}})
	expectedRevision := s.chunkRevisions[chunkCoord{}]
	w.unlock()
	for _, ref := range []ViewRef{{Identity: id1, Membership: m1}, {Identity: id2, Membership: m2}} {
		updates, e := w.PollViewsContext(context.Background(), []ViewRef{ref})
		if e != nil || len(updates) != 1 || len(updates[0].Patch.GetTileChanges()) != 1 {
			t.Fatalf("tile patch = %v, %v", updates, e)
		}
		if got := updates[0].Patch.GetTileChanges()[0].GetRevision(); got != expectedRevision {
			t.Fatalf("member revision = %d, want shared revision %d", got, expectedRevision)
		}
	}
	view, err := w.ViewSnapshotContext(context.Background(), id1, m1)
	if err != nil {
		t.Fatal(err)
	}
	if got := view.GetMapChunks()[0].GetRevision(); got != expectedRevision {
		t.Fatalf("resnapshot revision = %d, want %d", got, expectedRevision)
	}
}

func TestAOIRevisionJumpResendsAbsoluteChunkIncludingRevertedTile(t *testing.T) {
	for _, tc := range []struct {
		name   string
		revert bool
	}{{name: "multiple changes"}, {name: "changed then restored", revert: true}} {
		t.Run(tc.name, func(t *testing.T) {
			w, err := NewWorld(Options{Map: Map{Width: 16, Height: 16, Tiles: make([]Tile, 256)}, MaxPlayersPerRealm: 1})
			if err != nil {
				t.Fatal(err)
			}
			id, membership := enterAOITest(t, w, 1, 7, 1, time.Now())
			baseline, err := w.ViewSnapshotContext(context.Background(), id, membership)
			if err != nil {
				t.Fatal(err)
			}
			if err = w.lockContext(context.Background()); err != nil {
				t.Fatal(err)
			}
			s := w.scenes[1]
			s.tiles[0] = 1
			w.markTileCells(s, []Cell{{X: 0, Y: 0}})
			if tc.revert {
				s.tiles[0] = 0
			} else {
				s.tiles[0] = 2
			}
			w.markTileCells(s, []Cell{{X: 0, Y: 0}})
			w.unlock()
			updates, err := w.PollViewsContext(context.Background(), []ViewRef{{Identity: id, Membership: membership}})
			if err != nil || len(updates) != 1 {
				t.Fatalf("poll = %v, %v", updates, err)
			}
			p := updates[0].Patch
			if len(p.GetTileChanges()) != 0 || len(p.GetChunksEntered()) != 1 {
				t.Fatalf("revision gap must resend full chunk: %v", p)
			}
			chunk := p.GetChunksEntered()[0]
			if chunk.GetRevision() != baseline.GetMapChunks()[0].GetRevision()+2 || chunk.GetTiles()[0] != byte(s.tiles[0]) {
				t.Fatalf("resync chunk revision/data = %d/%d", chunk.GetRevision(), chunk.GetTiles()[0])
			}
		})
	}
}

func TestAOIExplosionCenterOutsideViewOnlyExposesVisibleBlastCells(t *testing.T) {
	rules := defaultRules()
	rules.BlastRange = 20
	w, err := NewWorld(Options{Map: Map{Width: 64, Height: 16, Tiles: make([]Tile, 64*16)}, MaxPlayersPerRealm: 2, Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, membership := enterAOITest(t, w, 1, 7, 1, now)
	_, _ = enterAOITest(t, w, 1, 9, 1, now)
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	m := s.members[id.PlayerId]
	old := memberChunk(m)
	m.x, m.y = float64(2*aoiChunkSize)*gridSize+gridSize/2, 4*gridSize+gridSize/2
	w.moveMemberIndex(s, m, old)
	e := &explosion{id: "outside-center", x: 15*gridSize + gridSize/2, y: 4*gridSize + gridSize/2, expires: now.Add(time.Second), cells: []Cell{{X: 15, Y: 4}, {X: 16, Y: 4}}}
	s.battle.explosions[e.id] = e
	w.addExplosionIndex(s, e)
	w.markSceneDirty(s, []chunkCoord{{x: 1, y: 0}}, nil, false)
	w.unlock()
	view, err := w.ViewSnapshotContext(context.Background(), id, membership)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.GetExplosions()) != 0 {
		t.Fatalf("AOI leaked outside explosion center: %v", view.GetExplosions())
	}
	var visibleCell bool
	for _, chunk := range view.GetBlastChunks() {
		index := ((4-int(chunk.GetY())*aoiChunkSize)*int(chunk.GetWidth()) + (16 - int(chunk.GetX())*aoiChunkSize)) * 8
		if chunk.GetX() == 1 && binary.LittleEndian.Uint64(chunk.GetExpiresAtUnixMsLe()[index:index+8]) != 0 {
			visibleCell = true
		}
	}
	if !visibleCell {
		t.Fatal("visible part of outside-centered blast was omitted")
	}
}

func TestAOI512Map192MembersOnlyRebuildsAffectedViews(t *testing.T) {
	const count = 192
	w, err := NewWorld(Options{Map: Map{Width: 512, Height: 512, Tiles: make([]Tile, 512*512)}, MaxPlayersPerRealm: count})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	refs := make([]ViewRef, 0, count)
	for i := 1; i <= count; i++ {
		id, membership := enterAOITest(t, w, 1, int64(i), 1, now)
		refs = append(refs, ViewRef{Identity: id, Membership: membership})
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	for i, ref := range refs {
		m := s.members[ref.Identity.PlayerId]
		old := memberChunk(m)
		cx, cy := (i%16)*2, (i/16)*2
		m.x, m.y = float64(cx*aoiChunkSize+8)*gridSize, float64(cy*aoiChunkSize+8)*gridSize
		w.moveMemberIndex(s, m, old)
	}
	w.markSceneDirty(s, nil, nil, true)
	w.unlock()
	for _, ref := range refs {
		if _, err = w.ViewSnapshotContext(context.Background(), ref.Identity, ref.Membership); err != nil {
			t.Fatal(err)
		}
	}
	baseline := make(map[int64]*gamev1.SceneSnapshot, count)
	for _, ref := range refs {
		baseline[ref.Identity.PlayerId] = w.aoi[keyFor(ref.Identity)].snapshot
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	m := s.members[refs[0].Identity.PlayerId]
	old := memberChunk(m)
	m.x += 1
	w.markSceneDirty(s, []chunkCoord{old, memberChunk(m)}, []int64{refs[0].Identity.PlayerId}, false)
	w.unlock()
	updates, err := w.PollViewsContext(context.Background(), refs)
	if err != nil || len(updates) != 1 || updates[0].Identity.GetPlayerId() != refs[0].Identity.GetPlayerId() {
		t.Fatalf("local changes = %d, %v", len(updates), err)
	}
	for _, ref := range refs[1:] {
		if got := w.aoi[keyFor(ref.Identity)].snapshot; got != baseline[ref.Identity.PlayerId] {
			t.Fatalf("remote view for player %d was rebuilt", ref.Identity.PlayerId)
		}
	}
	updates, err = w.PollViewsContext(context.Background(), refs)
	if err != nil || len(updates) != 0 {
		t.Fatalf("idle poll = %d, %v", len(updates), err)
	}
}

func TestAOIOversizedNonTilePatchDoesNotBlockLaterMember(t *testing.T) {
	w, err := NewWorld(Options{MaxPlayersPerRealm: 192})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	largeID, largeMembership := enterAOITest(t, w, 1, 7, 1, now)
	nextID, nextMembership := enterAOITest(t, w, 2, 7, 1, now)
	if _, err = w.ViewSnapshotContext(context.Background(), largeID, largeMembership); err != nil {
		t.Fatal(err)
	}
	if _, err = w.ViewSnapshotContext(context.Background(), nextID, nextMembership); err != nil {
		t.Fatal(err)
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	for i := int64(1000); i < 1090; i++ {
		id := &scenev1.Identity{RealmId: 1, PlayerId: i, NodeId: "n", Epoch: 1, Generation: 1}
		m := &member{identity: id, membership: "synthetic", x: gridSize / 2, y: gridSize / 2, hp: 100, participating: true}
		s.members[i] = m
		w.addMemberIndex(s, m)
		w.replays[keyFor(id)] = &replayRecord{nodeID: id.NodeId, epoch: id.Epoch, generation: id.Generation, enterSequence: 1, member: m}
	}
	w.markSceneDirty(s, []chunkCoord{{}}, nil, false)
	other := w.scenes[2].members[nextID.PlayerId]
	other.x += 1
	w.markSceneDirty(w.scenes[2], []chunkCoord{memberChunk(other)}, nil, false)
	firstSeq, nextSeq := w.aoi[keyFor(largeID)].seq, w.aoi[keyFor(nextID)].seq
	w.unlock()
	updates, err := w.PollViewsLimitContext(context.Background(), []ViewRef{{Identity: largeID, Membership: largeMembership}, {Identity: nextID, Membership: nextMembership}}, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 || updates[0].Identity.GetRealmId() != 2 {
		t.Fatalf("oversized member blocked later member: %v", updates)
	}
	if w.aoi[keyFor(largeID)].seq != firstSeq || w.aoi[keyFor(nextID)].seq != nextSeq+1 {
		t.Fatal("cursor advanced for omitted patch or failed to advance for included patch")
	}
	updates, err = w.PollViewsLimitContext(context.Background(), []ViewRef{{Identity: largeID, Membership: largeMembership}}, 256<<10)
	if err != nil || len(updates) != 1 || len(updates[0].Patch.GetPlayersEntered()) != 90 {
		t.Fatalf("oversized patch was not resumable: %v, %v", updates, err)
	}
}

func TestAOIMaxConfiguredEntityDeltaFitsProductionBudget(t *testing.T) {
	const players = 192
	w, err := NewWorld(Options{Map: Map{Width: 512, Height: 512, Tiles: make([]Tile, 512*512)}, MaxPlayersPerRealm: players})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var id *scenev1.Identity
	var membership string
	for i := 1; i <= players; i++ {
		current, token := enterAOITest(t, w, 1, int64(i), 1, now)
		if i == 1 {
			id, membership = current, token
		}
	}
	if _, err = w.ViewSnapshotContext(context.Background(), id, membership); err != nil {
		t.Fatal(err)
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	maxEntities := players * s.rules.MaxBombs
	for _, m := range s.members {
		old := memberChunk(m)
		m.x, m.y = float64((5*aoiChunkSize+8))*gridSize, float64((5*aoiChunkSize+8))*gridSize
		w.moveMemberIndex(s, m, old)
	}
	w.markSceneDirty(s, nil, nil, true)
	w.unlock()
	if _, err = w.ViewSnapshotContext(context.Background(), id, membership); err != nil {
		t.Fatal(err)
	}

	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	s = w.scenes[1]
	visible := visibleChunks(s.members[id.PlayerId], s)
	cells := make([]Cell, 0, len(visible)*aoiChunkSize*aoiChunkSize)
	for c := range visible {
		for y := c.y * aoiChunkSize; y < (c.y+1)*aoiChunkSize; y++ {
			for x := c.x * aoiChunkSize; x < (c.x+1)*aoiChunkSize; x++ {
				s.tiles[y*s.mapWidth+x] = 1
				cells = append(cells, Cell{X: x, Y: y})
			}
		}
	}
	w.markTileCells(s, cells)
	for _, m := range s.members {
		m.x += 1
		w.markSceneDirty(s, []chunkCoord{memberChunk(m)}, nil, false)
	}
	blastCells := make([]Cell, 0, len(visible))
	for c := range visible {
		blastCells = append(blastCells, Cell{X: c.x * aoiChunkSize, Y: c.y * aoiChunkSize})
	}
	for i := 0; i < maxEntities; i++ {
		bombID := fmt.Sprintf("%047dB", i)
		b := &bomb{id: bombID, owner: id.PlayerId, x: s.members[id.PlayerId].x, y: s.members[id.PlayerId].y, explodes: now.Add(time.Second)}
		s.battle.bombs[bombID] = b
		w.addBombIndex(s, b)
		explosionID := fmt.Sprintf("%047dE", i)
		e := &explosion{id: explosionID, x: s.members[id.PlayerId].x, y: s.members[id.PlayerId].y, expires: now.Add(time.Second), cells: blastCells}
		s.battle.explosions[explosionID] = e
		w.addExplosionIndex(s, e)
	}
	w.unlock()

	maxBytes := w.MinimumAOIMessageBytes()
	updates, err := w.PollViewsLimitContext(context.Background(), []ViewRef{{Identity: id, Membership: membership}}, maxBytes)
	if err != nil || len(updates) != 1 {
		t.Fatalf("production-budget poll = %d, %v", len(updates), err)
	}
	resp := &scenev1.PollViewsResponse{Status: scenev1.Status_STATUS_OK, Updates: updatesToProto(updates)}
	if size := proto.Size(resp); size > maxBytes {
		t.Fatalf("worst configured delta size %d exceeds budget %d", size, maxBytes)
	}
	if len(updates[0].Patch.GetBombsEntered()) != maxEntities {
		t.Fatalf("bomb delta count = %d, want %d", len(updates[0].Patch.GetBombsEntered()), maxEntities)
	}
	if len(updates[0].Patch.GetTileChanges()) != len(cells) || len(updates[0].Patch.GetPlayersChanged()) != players {
		t.Fatalf("worst patch omitted state changes: tile=%d/%d players=%d/%d", len(updates[0].Patch.GetTileChanges()), len(cells), len(updates[0].Patch.GetPlayersChanged()), players)
	}
}

func TestAOIFullSnapshotContainsClippedNineChunks(t *testing.T) {
	m := Map{Width: 40, Height: 35, Tiles: make([]Tile, 40*35)}
	m.Tiles[0] = 2
	w, err := NewWorld(Options{Map: m, MaxPlayersPerRealm: 2})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, membership := enterAOITest(t, w, 1, 7, 1, now)
	view, err := w.ViewSnapshotContext(context.Background(), id, membership)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.GetMapChunks()) != 4 {
		t.Fatalf("corner view chunks = %d, want 4", len(view.GetMapChunks()))
	}
	if view.GetMapChunks()[0].GetTiles()[0] != 2 {
		t.Fatal("local map chunk omitted tile data")
	}
	if view.GetStreamSeq() == 0 {
		t.Fatal("full view must establish stream sequence")
	}
}

func TestAOIIdlePollDoesNotEmitAndSingleTileIsAbsoluteChange(t *testing.T) {
	tileMap := Map{Width: 16, Height: 16, Tiles: make([]Tile, 16*16)}
	tileMap.Tiles[2*16+2] = 2
	w, err := NewWorld(Options{Map: tileMap, MaxPlayersPerRealm: 2})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, membership := enterAOITest(t, w, 1, 7, 1, now)
	if _, err := w.ViewSnapshotContext(context.Background(), id, membership); err != nil {
		t.Fatal(err)
	}
	baseline := w.aoi[keyFor(id)].snapshot
	for i := 0; i < 60; i++ {
		updates, err := w.PollViewsContext(context.Background(), []ViewRef{{Identity: id, Membership: membership}})
		if err != nil || len(updates) != 0 {
			t.Fatalf("idle poll %d = %v, %v", i, updates, err)
		}
	}
	if w.aoi[keyFor(id)].snapshot != baseline {
		t.Fatal("idle polls rebuilt the member's local snapshot")
	}
	// 直接改变受 AOI 跟踪的单格状态，验证补丁只含该格绝对值。
	id2, membership2 := enterAOITest(t, w, 1, 9, 1, now)
	_, _ = id2, membership2
	if err := w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	s.tiles[2*16+2] = 0
	w.markTileCells(s, []Cell{{X: 2, Y: 2}})
	w.unlock()
	updates, err := w.PollViewsContext(context.Background(), []ViewRef{{Identity: id, Membership: membership}})
	if err != nil || len(updates) != 1 {
		t.Fatalf("tile poll = %v, %v", updates, err)
	}
	patch := updates[0].Patch
	if len(patch.GetTileChanges()) != 1 || patch.GetTileChanges()[0].GetTile() != 0 {
		t.Fatalf("tile patch = %v", patch)
	}
	if len(patch.GetChunksEntered()) != 0 {
		t.Fatalf("unchanged chunk resent: %v", patch.GetChunksEntered())
	}
	if proto.Size(patch) == 0 {
		t.Fatal("patch must be protobuf-serializable")
	}
}

func TestAOIIdentityReplacementInvalidatesOldCursor(t *testing.T) {
	w, err := NewWorld(Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	oldID, oldMembership := enterAOITest(t, w, 1, 7, 1, now)
	if _, err := w.ViewSnapshotContext(context.Background(), oldID, oldMembership); err != nil {
		t.Fatal(err)
	}
	newID := proto.CloneOf(oldID)
	newID.Generation = 2
	resp, err := w.Enter(&scenev1.EnterRequest{Identity: newID, EnterSequence: 2}, now.Add(time.Second))
	if err != nil || resp.GetStatus() != scenev1.Status_STATUS_OK {
		t.Fatalf("replacement Enter = %v, %v", resp, err)
	}
	updates, err := w.PollViewsContext(context.Background(), []ViewRef{{Identity: oldID, Membership: oldMembership}})
	if err != nil || len(updates) != 0 {
		t.Fatalf("stale cursor poll = %v, %v", updates, err)
	}
	if _, err := w.ViewSnapshotContext(context.Background(), oldID, oldMembership); err == nil {
		t.Fatal("old identity retained a view cursor")
	}
}

func TestAOISameInstanceResnapshotAdvancesPastDelayedPatch(t *testing.T) {
	w, err := NewWorld(Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, membership := enterAOITest(t, w, 1, 7, 1, now)
	first, err := w.ViewSnapshotContext(context.Background(), id, membership)
	if err != nil {
		t.Fatal(err)
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	m := w.scenes[1].members[id.PlayerId]
	m.x += 1
	w.markSceneDirty(w.scenes[1], []chunkCoord{memberChunk(m)}, []int64{id.PlayerId}, false)
	w.unlock()
	old, err := w.PollViewsContext(context.Background(), []ViewRef{{Identity: id, Membership: membership}})
	if err != nil || len(old) != 1 {
		t.Fatalf("old patch = %v, %v", old, err)
	}
	resync, err := w.ViewSnapshotContext(context.Background(), id, membership)
	if err != nil {
		t.Fatal(err)
	}
	if resync.GetInstanceId() != first.GetInstanceId() || resync.GetStreamSeq() <= old[0].Patch.GetStreamSeq() {
		t.Fatalf("same-instance resync seq %d must advance past delayed patch seq %d", resync.GetStreamSeq(), old[0].Patch.GetStreamSeq())
	}
	if old[0].Patch.GetBaseSeq() == resync.GetStreamSeq() {
		t.Fatal("delayed patch would be accepted after resnapshot")
	}
}

func TestAOIOversizeFullSnapshotDoesNotCommitCursor(t *testing.T) {
	w, err := NewWorld(Options{})
	if err != nil {
		t.Fatal(err)
	}
	id, membership := enterAOITest(t, w, 1, 7, 1, time.Now())
	view, err := w.ViewSnapshotContext(context.Background(), id, membership)
	if err != nil {
		t.Fatal(err)
	}
	old := w.aoi[keyFor(id)]
	if _, err = w.ViewSnapshotLimitContext(context.Background(), id, membership, 1); err == nil {
		t.Fatal("oversize full view unexpectedly fit")
	}
	if w.aoi[keyFor(id)] != old || old.seq != view.GetStreamSeq() || old.snapshot.StreamSeq != view.GetStreamSeq() {
		t.Fatal("failed snapshot request advanced or replaced the cursor")
	}
}

func TestAOICrossChunkReplacesOnlyEnteredAndLeftChunks(t *testing.T) {
	w, err := NewWorld(Options{Map: Map{Width: 64, Height: 16, Tiles: make([]Tile, 64*16)}, MaxPlayersPerRealm: 2})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, membership := enterAOITest(t, w, 1, 7, 1, now)
	if _, err := w.ViewSnapshotContext(context.Background(), id, membership); err != nil {
		t.Fatal(err)
	}
	if err := w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	m := s.members[id.PlayerId]
	old := memberChunk(m)
	m.x = 2*float64(aoiChunkSize*mapTileSize) + 32
	w.moveMemberIndex(s, m, old)
	w.markSceneDirty(s, []chunkCoord{old, memberChunk(m)}, nil, false)
	w.unlock()
	updates, err := w.PollViewsContext(context.Background(), []ViewRef{{Identity: id, Membership: membership}})
	if err != nil || len(updates) != 1 {
		t.Fatalf("cross-chunk poll = %v, %v", updates, err)
	}
	p := updates[0].Patch
	if len(p.GetChunksLeft()) != 1 || p.GetChunksLeft()[0].GetX() != 0 {
		t.Fatalf("left chunks = %v", p.GetChunksLeft())
	}
	if len(p.GetChunksEntered()) != 2 || p.GetChunksEntered()[0].GetX() != 2 || p.GetChunksEntered()[1].GetX() != 3 {
		t.Fatalf("entered chunks = %v", p.GetChunksEntered())
	}
	if len(p.GetPlayersEntered()) != 0 || len(p.GetPlayersLeft()) != 0 {
		t.Fatalf("self must remain in view: %v", p)
	}
}

func TestAOIEntitiesLeaveAndReenterPerMemberRegion(t *testing.T) {
	w, err := NewWorld(Options{Map: Map{Width: 64, Height: 16, Tiles: make([]Tile, 64*16)}, MaxPlayersPerRealm: 2})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id1, m1 := enterAOITest(t, w, 1, 7, 1, now)
	id2, m2 := enterAOITest(t, w, 1, 9, 1, now)
	if _, err = w.ViewSnapshotContext(context.Background(), id1, m1); err != nil {
		t.Fatal(err)
	}
	if _, err = w.ViewSnapshotContext(context.Background(), id2, m2); err != nil {
		t.Fatal(err)
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	m := s.members[id2.PlayerId]
	old := memberChunk(m)
	m.x = 3*float64(aoiChunkSize*mapTileSize) + 32
	w.moveMemberIndex(s, m, old)
	w.markSceneDirty(s, []chunkCoord{old, memberChunk(m)}, nil, false)
	w.unlock()
	updates, err := w.PollViewsContext(context.Background(), []ViewRef{{Identity: id1, Membership: m1}})
	if err != nil || len(updates) != 1 {
		t.Fatalf("entity exit poll = %v, %v", updates, err)
	}
	if got := updates[0].Patch.GetPlayersLeft(); len(got) != 1 || got[0] != id2.PlayerId {
		t.Fatalf("out-of-AOI entity removal = %v", got)
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	m = s.members[id2.PlayerId]
	old = memberChunk(m)
	m.x = 96
	w.moveMemberIndex(s, m, old)
	w.markSceneDirty(s, []chunkCoord{old, memberChunk(m)}, nil, false)
	w.unlock()
	updates, err = w.PollViewsContext(context.Background(), []ViewRef{{Identity: id1, Membership: m1}})
	if err != nil || len(updates) != 1 {
		t.Fatalf("entity reentry poll = %v, %v", updates, err)
	}
	if got := updates[0].Patch.GetPlayersEntered(); len(got) != 1 || got[0].GetPlayerId() != id2.PlayerId {
		t.Fatalf("reentered entity state = %v", got)
	}
}

func TestAOIRoomAndMembershipIsolation(t *testing.T) {
	w, err := NewWorld(Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id1, m1 := enterAOITest(t, w, 1, 7, 1, now)
	id2, m2 := enterAOITest(t, w, 2, 7, 1, now)
	if _, err = w.ViewSnapshotContext(context.Background(), id1, m1); err != nil {
		t.Fatal(err)
	}
	if _, err = w.ViewSnapshotContext(context.Background(), id2, m2); err != nil {
		t.Fatal(err)
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	m := w.scenes[1].members[id1.PlayerId]
	old := memberChunk(m)
	m.x += 12
	w.markSceneDirty(w.scenes[1], []chunkCoord{old, memberChunk(m)}, nil, false)
	w.unlock()
	updates, err := w.PollViewsContext(context.Background(), []ViewRef{{Identity: id1, Membership: "wrong"}, {Identity: id2, Membership: m2}, {Identity: id1, Membership: m1}})
	if err != nil || len(updates) != 1 || updates[0].Identity.GetRealmId() != 1 || updates[0].Membership != m1 {
		t.Fatalf("room/membership isolation updates = %v, %v", updates, err)
	}
}

func TestAOIPlayerFieldsAreAbsoluteOptionalChanges(t *testing.T) {
	w, err := NewWorld(Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, membership := enterAOITest(t, w, 1, 7, 1, now)
	if err := w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	m := w.scenes[1].members[id.PlayerId]
	m.hp = 100
	m.participating = true
	w.markSceneDirty(w.scenes[1], []chunkCoord{memberChunk(m)}, nil, false)
	w.unlock()
	if _, err = w.ViewSnapshotContext(context.Background(), id, membership); err != nil {
		t.Fatal(err)
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	m = w.scenes[1].members[id.PlayerId]
	old := memberChunk(m)
	m.x += 10
	m.hp = 0
	m.participating = false
	w.markSceneDirty(w.scenes[1], []chunkCoord{old, memberChunk(m)}, nil, false)
	w.unlock()
	updates, err := w.PollViewsContext(context.Background(), []ViewRef{{Identity: id, Membership: membership}})
	if err != nil || len(updates) != 1 {
		t.Fatalf("player poll = %v, %v", updates, err)
	}
	changes := updates[0].Patch.GetPlayersChanged()
	if len(changes) != 1 || changes[0].X == nil || changes[0].Hp == nil || *changes[0].Hp != 0 || changes[0].Participating == nil || *changes[0].Participating {
		t.Fatalf("player changes lost absolute values/presence: %v", changes)
	}
}

func TestAOIOverBudgetTileChangesCompactToBoundedChunk(t *testing.T) {
	w, err := NewWorld(Options{Map: Map{Width: 16, Height: 16, Tiles: make([]Tile, 256)}, MaxPlayersPerRealm: 1})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, membership := enterAOITest(t, w, 1, 7, 1, now)
	if _, err = w.ViewSnapshotContext(context.Background(), id, membership); err != nil {
		t.Fatal(err)
	}
	if err = w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	cells := make([]Cell, 0, len(s.tiles))
	for i := range s.tiles {
		s.tiles[i] = 1
		cells = append(cells, Cell{X: i % s.mapWidth, Y: i / s.mapWidth})
	}
	w.markTileCells(s, cells)
	w.unlock()
	updates, err := w.PollViewsLimitContext(context.Background(), []ViewRef{{Identity: id, Membership: membership}}, 512)
	if err != nil || len(updates) != 1 {
		t.Fatalf("bounded tile resync = %v, %v", updates, err)
	}
	p := updates[0].Patch
	if len(p.GetTileChanges()) != 0 || len(p.GetChunksEntered()) != 1 || len(p.GetChunksEntered()[0].GetTiles()) != 256 {
		t.Fatalf("over-budget tile changes were not compacted to one full chunk: %v", p)
	}
	if size := proto.Size(&scenev1.PollViewsResponse{Status: scenev1.Status_STATUS_OK, Updates: []*scenev1.ViewUpdate{{Identity: id, Membership: membership, Patch: p}}}); size > 512 {
		t.Fatalf("compacted response size %d exceeds bound", size)
	}
}

func TestAOIBombExplosionLifecycleAndHeartbeatSequence(t *testing.T) {
	tiles := make([]Tile, 16*16)
	tiles[1] = 2
	w, err := NewWorld(Options{Map: Map{Width: 16, Height: 16, Tiles: tiles}, MaxPlayersPerRealm: 2})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, membership := enterAOITest(t, w, 1, 7, 1, now)
	_, _ = enterAOITest(t, w, 1, 9, 1, now)
	if _, err = w.ViewSnapshotContext(context.Background(), id, membership); err != nil {
		t.Fatal(err)
	}
	placed, err := w.PlaceBombContext(context.Background(), &scenev1.PlaceBombRequest{Identity: id, Membership: membership, InputSequence: 1}, now)
	if err != nil || placed.GetStatus() != scenev1.Status_STATUS_OK {
		t.Fatalf("PlaceBomb = %v, %v", placed, err)
	}
	ref := []ViewRef{{Identity: id, Membership: membership}}
	updates, err := w.PollViewsContext(context.Background(), ref)
	if err != nil || len(updates) != 1 || len(updates[0].Patch.GetBombsEntered()) != 1 {
		t.Fatalf("bomb entry patch = %v, %v", updates, err)
	}
	if err = w.TickContext(context.Background(), now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	updates, err = w.PollViewsContext(context.Background(), ref)
	if err != nil || len(updates) != 1 {
		t.Fatalf("explosion patch = %v, %v", updates, err)
	}
	p := updates[0].Patch
	if len(p.GetBombsLeft()) != 1 || len(p.GetBlastChunksChanged()) != 1 {
		t.Fatalf("bomb removal/explosion missing: %v", p)
	}
	if len(p.GetTileChanges()) != 1 || p.GetTileChanges()[0].GetX() != 1 || p.GetTileChanges()[0].GetTile() != 0 {
		t.Fatalf("soft wall destruction tile patch = %v", p.GetTileChanges())
	}
	data := p.GetBlastChunksChanged()[0].GetExpiresAtUnixMsLe()
	if binary.LittleEndian.Uint64(data[0:8]) == 0 || binary.LittleEndian.Uint64(data[8:16]) == 0 || binary.LittleEndian.Uint64(data[16:24]) != 0 {
		t.Fatalf("blast passed through destroyed soft wall: %v", data[:24])
	}
	hb, err := w.Heartbeat(&scenev1.HeartbeatRequest{Identity: id, Membership: membership, LastAppliedSeq: p.GetStreamSeq()}, now.Add(3*time.Second))
	if err != nil || hb.GetLatestSeq() != p.GetStreamSeq() {
		t.Fatalf("heartbeat latest sequence = %v, %v", hb, err)
	}
	if err = w.TickContext(context.Background(), now.Add(3501*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	updates, err = w.PollViewsContext(context.Background(), ref)
	if err != nil || len(updates) != 1 || len(updates[0].Patch.GetBlastChunksChanged()) != 1 {
		t.Fatalf("explosion expiry patch = %v, %v", updates, err)
	}
	expired := updates[0].Patch.GetBlastChunksChanged()[0].GetExpiresAtUnixMsLe()
	for i := 0; i < len(expired); i++ {
		if expired[i] != 0 {
			t.Fatal("expired explosion retained in blast chunk")
		}
	}
}
