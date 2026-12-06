package scene

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
)

func TestWorldContextDeadlineDoesNotApplyAfterLockWait(t *testing.T) {
	w, err := NewWorld(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.lockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := w.EnterContext(ctx, &scenev1.EnterRequest{Identity: identity(1, 44, 1, 1), EnterSequence: 1}, time.Now())
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("EnterContext error = %v", err)
		}
	case <-time.After(time.Second):
		w.unlock()
		t.Fatal("EnterContext did not stop waiting after deadline")
	}
	w.unlock()
	stats := w.Stats()
	if stats.SceneCount != 0 || stats.MemberCount != 0 {
		t.Fatalf("expired Enter mutated World: %+v", stats)
	}
}

func identity(realm uint32, player int64, epoch int64, generation uint64) *scenev1.Identity {
	return &scenev1.Identity{RealmId: realm, PlayerId: player, NodeId: "node-a", Epoch: epoch, Generation: generation}
}

func enter(t *testing.T, w *World, id *scenev1.Identity, seq uint64, at time.Time) *scenev1.EnterResponse {
	t.Helper()
	got, err := w.Enter(&scenev1.EnterRequest{Identity: id, EnterSequence: seq}, at)
	if err != nil {
		t.Fatalf("Enter: %v", err)
	}
	if got.Status != scenev1.Status_STATUS_OK {
		t.Fatalf("Enter status = %v", got.Status)
	}
	return got
}

func snap(t *testing.T, w *World, realm uint32) *gamev1.SceneSnapshot {
	t.Helper()
	got, err := w.Snapshot(realm)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	return got
}

func TestWorldSharedSceneAndRealmIsolation(t *testing.T) {
	w, err := NewWorld(Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(100, 0)
	enter(t, w, identity(1, 1, 1, 1), 1, now)
	enter(t, w, identity(1, 2, 1, 1), 1, now)
	enter(t, w, identity(2, 1, 1, 1), 1, now)
	if got := len(snap(t, w, 1).Players); got != 2 {
		t.Fatalf("realm 1 players = %d, want 2", got)
	}
	if got := len(snap(t, w, 2).Players); got != 1 {
		t.Fatalf("realm 2 players = %d, want 1", got)
	}
	copy := snap(t, w, 1)
	copy.Players[0].X = -99
	if snap(t, w, 1).Players[0].X == -99 {
		t.Fatal("snapshot exposed mutable world state")
	}
}

func TestWorldMovementAndBounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		x, y int32
	}{{"straight", 1, 0}, {"diagonal", 1, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			w, err := NewWorld(Options{})
			if err != nil {
				t.Fatal(err)
			}
			now := time.Unix(200, 0)
			id := identity(1, 1, 1, 1)
			entered := enter(t, w, id, 1, now)
			_, err = w.Move(&scenev1.MoveRequest{Identity: id, Membership: entered.Membership, InputSequence: 1, DirectionX: tc.x, DirectionY: tc.y}, now)
			if err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= 20; i++ {
				if i == 8 || i == 16 {
					_, err = w.Move(&scenev1.MoveRequest{Identity: id, Membership: entered.Membership, InputSequence: uint64(i/8 + 1), DirectionX: tc.x, DirectionY: tc.y}, now.Add(time.Duration(i-1)*50*time.Millisecond))
					if err != nil {
						t.Fatal(err)
					}
				}
				w.Tick(now.Add(time.Duration(i) * 50 * time.Millisecond))
			}
			p := snap(t, w, 1).Players[0]
			distance := math.Hypot(float64(p.X-512), float64(p.Y-384))
			if math.Abs(distance-180) > 0.01 {
				t.Fatalf("distance = %v, want 180", distance)
			}
			if p.X < 0 || p.X > 1024 || p.Y < 0 || p.Y > 768 {
				t.Fatalf("out of bounds: (%v,%v)", p.X, p.Y)
			}
		})
	}
}

func TestWorldInputExpiryAndMemberExpiry(t *testing.T) {
	w, _ := NewWorld(Options{})
	now := time.Unix(300, 0)
	id := identity(1, 1, 1, 1)
	e := enter(t, w, id, 1, now)
	_, _ = w.Move(&scenev1.MoveRequest{Identity: id, Membership: e.Membership, InputSequence: 1, DirectionX: 1}, now)
	w.Tick(now.Add(500 * time.Millisecond))
	p := snap(t, w, 1).Players[0]
	if p.X != 530 {
		t.Fatalf("at 500ms x=%v, want 530", p.X)
	}
	w.Tick(now.Add(5 * time.Second))
	if _, err := w.Snapshot(1); err == nil {
		t.Fatal("timeout should reclaim the empty realm scene")
	}
}

func TestWorldTickCapsElapsedTime(t *testing.T) {
	w, _ := NewWorld(Options{})
	now := time.Unix(400, 0)
	id := identity(1, 1, 1, 1)
	e := enter(t, w, id, 1, now)
	_, _ = w.Move(&scenev1.MoveRequest{Identity: id, Membership: e.Membership, InputSequence: 1, DirectionX: 1}, now)
	w.Tick(now.Add(150 * time.Millisecond))
	p := snap(t, w, 1).Players[0]
	if p.X != 530 {
		t.Fatalf("x after capped tick=%v, want 530", p.X)
	}
	w.Tick(now.Add(4 * time.Second))
	p = snap(t, w, 1).Players[0]
	if math.IsNaN(float64(p.X)) || math.IsInf(float64(p.X), 0) || p.X != 530 {
		t.Fatalf("expired input moved after long pause: %v, want 530", p.X)
	}
}

func TestWorldMembershipFencing(t *testing.T) {
	w, _ := NewWorld(Options{})
	now := time.Unix(500, 0)
	low := identity(1, 1, 1, 9)
	old := enter(t, w, low, 1, now)
	high := identity(1, 1, 2, 2)
	fresh := enter(t, w, high, 1, now.Add(time.Millisecond))
	if old.Membership == fresh.Membership {
		t.Fatal("replacement reused membership")
	}
	// 同 epoch 才比较 generation，旧凭据的所有操作都不能触及新成员。
	olderGen := identity(1, 1, 2, 1)
	response, err := w.Enter(&scenev1.EnterRequest{Identity: olderGen, EnterSequence: 2}, now)
	if err != nil {
		t.Fatal(err)
	}
	if response.Status != scenev1.Status_STATUS_STALE_MEMBERSHIP {
		t.Fatalf("stale generation status=%v", response.Status)
	}
	for name, run := range map[string]func() scenev1.Status{
		"enter": func() scenev1.Status {
			r, _ := w.Enter(&scenev1.EnterRequest{Identity: low, EnterSequence: 2}, now)
			return r.Status
		},
		"move": func() scenev1.Status {
			r, _ := w.Move(&scenev1.MoveRequest{Identity: low, Membership: old.Membership, InputSequence: 5, DirectionX: 1}, now)
			return r.Status
		},
		"heartbeat": func() scenev1.Status {
			r, _ := w.Heartbeat(&scenev1.HeartbeatRequest{Identity: low, Membership: old.Membership}, now)
			return r.Status
		},
		"leave": func() scenev1.Status {
			r, _ := w.Leave(&scenev1.LeaveRequest{Identity: low, Membership: old.Membership}, now)
			return r.Status
		},
	} {
		t.Run(name, func(t *testing.T) {
			if s := run(); s != scenev1.Status_STATUS_STALE_MEMBERSHIP {
				t.Fatalf("status=%v", s)
			}
		})
	}
	if got := len(snap(t, w, 1).Players); got != 1 || snap(t, w, 1).Players[0].Generation != 2 {
		t.Fatal("stale operation changed current member")
	}
}

func TestWorldEnterRetryAndLeaveTombstone(t *testing.T) {
	w, _ := NewWorld(Options{})
	now := time.Unix(600, 0)
	id := identity(1, 1, 1, 1)
	first := enter(t, w, id, 4, now)
	retry := enter(t, w, id, 4, now.Add(time.Second))
	if first.Membership != retry.Membership {
		t.Fatal("retry changed credential")
	}
	if first.Snapshot.Players[0].X != retry.Snapshot.Players[0].X {
		t.Fatal("retry changed position")
	}
	_, err := w.Move(&scenev1.MoveRequest{Identity: id, Membership: first.Membership, InputSequence: 9, DirectionX: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Move(&scenev1.MoveRequest{Identity: id, Membership: first.Membership, InputSequence: 8, DirectionX: -1}, now)
	leave, _ := w.Leave(&scenev1.LeaveRequest{Identity: id, Membership: first.Membership}, now)
	if leave.Status != scenev1.Status_STATUS_OK {
		t.Fatalf("leave=%v", leave.Status)
	}
	again, _ := w.Enter(&scenev1.EnterRequest{Identity: id, EnterSequence: 4}, now)
	if again.Status != scenev1.Status_STATUS_STALE_MEMBERSHIP {
		t.Fatalf("same seq after leave=%v", again.Status)
	}
	newer := enter(t, w, id, 5, now)
	if newer.Membership == first.Membership {
		t.Fatal("new sequence reused credential")
	}
	dup, _ := w.Leave(&scenev1.LeaveRequest{Identity: id, Membership: first.Membership}, now)
	if dup.Status != scenev1.Status_STATUS_STALE_MEMBERSHIP {
		t.Fatalf("old leave=%v", dup.Status)
	}
}

func TestWorldCapacityAndRecordLimit(t *testing.T) {
	w, err := NewWorld(Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(700, 0)
	for p := int64(1); p <= 32; p++ {
		enter(t, w, identity(1, p, 1, 1), 1, now)
	}
	r, _ := w.Enter(&scenev1.EnterRequest{Identity: identity(1, 33, 1, 1), EnterSequence: 1}, now)
	if r.Status != scenev1.Status_STATUS_CAPACITY {
		t.Fatalf("33rd player=%v", r.Status)
	}
	for realm := uint32(2); realm <= 16; realm++ {
		enter(t, w, identity(realm, 1, 1, 1), 1, now)
	}
	r, _ = w.Enter(&scenev1.EnterRequest{Identity: identity(17, 1, 1, 1), EnterSequence: 1}, now)
	if r.Status != scenev1.Status_STATUS_CAPACITY {
		t.Fatalf("17th realm=%v", r.Status)
	}
	limited, err := NewWorld(Options{MaxReplayRecords: 1})
	if err != nil {
		t.Fatal(err)
	}
	a := enter(t, limited, identity(1, 1, 1, 1), 1, now)
	_, _ = limited.Leave(&scenev1.LeaveRequest{Identity: identity(1, 1, 1, 1), Membership: a.Membership}, now)
	r, _ = limited.Enter(&scenev1.EnterRequest{Identity: identity(1, 2, 1, 1), EnterSequence: 1}, now)
	if r.Status != scenev1.Status_STATUS_CAPACITY {
		t.Fatalf("record full=%v", r.Status)
	}
	if _, err := NewWorld(Options{MaxPlayersPerRealm: -1}); err == nil {
		t.Fatal("zero capacity should be invalid")
	}
	w2, _ := NewWorld(Options{})
	x := enter(t, w2, identity(1, 9, 1, 1), 1, now)
	y := enter(t, w2, identity(1, 10, 1, 1), 1, now)
	if x.Membership == y.Membership {
		t.Fatal("credentials collided")
	}
	otherWorld, _ := NewWorld(Options{})
	other := enter(t, otherWorld, identity(1, 9, 1, 1), 1, now)
	if x.Snapshot.InstanceId == other.Snapshot.InstanceId {
		t.Fatal("instance id must be random across world instances")
	}
}

func TestWorldRejectsInvalidAndNonFiniteInputs(t *testing.T) {
	w, _ := NewWorld(Options{})
	now := time.Unix(800, 0)
	for _, id := range []*scenev1.Identity{nil, identity(0, 1, 1, 1), identity(1, 0, 1, 1), identity(1, 1, 0, 1)} {
		r, _ := w.Enter(&scenev1.EnterRequest{Identity: id, EnterSequence: 1}, now)
		if r.Status != scenev1.Status_STATUS_INVALID {
			t.Fatalf("invalid identity status=%v", r.Status)
		}
	}
	id := identity(1, 1, 1, 1)
	e := enter(t, w, id, 1, now)
	for _, d := range [][2]int32{{0, 0}, {2, 0}, {math.MaxInt32, math.MaxInt32}} {
		r, _ := w.Move(&scenev1.MoveRequest{Identity: id, Membership: e.Membership, InputSequence: uint64(d[0]) + 10, DirectionX: d[0], DirectionY: d[1]}, now)
		if r.Status != scenev1.Status_STATUS_INVALID {
			t.Fatalf("direction %v status=%v", d, r.Status)
		}
	}
}

func TestWorldCrossNodeEpochTakeover(t *testing.T) {
	w, _ := NewWorld(Options{})
	now := time.Unix(900, 0)
	oldID := identity(1, 7, 1, 3)
	oldID.NodeId = "node-a"
	old := enter(t, w, oldID, 4, now)
	newID := identity(1, 7, 2, 1)
	newID.NodeId = "node-b"
	fresh := enter(t, w, newID, 1, now.Add(time.Millisecond))
	if fresh.Membership == old.Membership {
		t.Fatal("cross-node takeover reused credential")
	}
	for name, status := range map[string]scenev1.Status{
		"old enter": func() scenev1.Status {
			r, _ := w.Enter(&scenev1.EnterRequest{Identity: oldID, EnterSequence: 5}, now)
			return r.Status
		}(),
		"old move": func() scenev1.Status {
			r, _ := w.Move(&scenev1.MoveRequest{Identity: oldID, Membership: old.Membership, InputSequence: 1, DirectionX: 1}, now)
			return r.Status
		}(),
		"old heartbeat": func() scenev1.Status {
			r, _ := w.Heartbeat(&scenev1.HeartbeatRequest{Identity: oldID, Membership: old.Membership}, now)
			return r.Status
		}(),
		"old leave": func() scenev1.Status {
			r, _ := w.Leave(&scenev1.LeaveRequest{Identity: oldID, Membership: old.Membership}, now)
			return r.Status
		}(),
	} {
		if status != scenev1.Status_STATUS_STALE_MEMBERSHIP {
			t.Errorf("%s status=%v", name, status)
		}
	}
	wrongNode := identity(1, 7, 2, 2)
	wrongNode.NodeId = "node-c"
	r, _ := w.Enter(&scenev1.EnterRequest{Identity: wrongNode, EnterSequence: 1}, now)
	if r.Status != scenev1.Status_STATUS_STALE_MEMBERSHIP {
		t.Fatalf("same epoch different node status=%v", r.Status)
	}
	_, _ = w.Leave(&scenev1.LeaveRequest{Identity: newID, Membership: fresh.Membership}, now)
	oldRetry, _ := w.Enter(&scenev1.EnterRequest{Identity: oldID, EnterSequence: 5}, now)
	if oldRetry.Status != scenev1.Status_STATUS_STALE_MEMBERSHIP {
		t.Fatalf("old node re-entered after takeover leave: %v", oldRetry.Status)
	}
}

func TestWorldMoveUsesArrivalTimeAndSettlesOldDirection(t *testing.T) {
	t.Run("arrival after idle interval", func(t *testing.T) {
		w, _ := NewWorld(Options{})
		start := time.Unix(1000, 0)
		id := identity(1, 1, 1, 1)
		e := enter(t, w, id, 1, start)
		_, _ = w.Move(&scenev1.MoveRequest{Identity: id, Membership: e.Membership, InputSequence: 1, DirectionX: 1}, start.Add(100*time.Millisecond))
		w.Tick(start.Add(150 * time.Millisecond))
		p := snap(t, w, 1).Players[0]
		if math.Abs(float64(p.X-521)) > 0.01 {
			t.Fatalf("x=%v, want 521", p.X)
		}
	})
	t.Run("direction changes between ticks", func(t *testing.T) {
		w, _ := NewWorld(Options{})
		start := time.Unix(1100, 0)
		id := identity(1, 1, 1, 1)
		e := enter(t, w, id, 1, start)
		_, _ = w.Move(&scenev1.MoveRequest{Identity: id, Membership: e.Membership, InputSequence: 1, DirectionX: 1}, start)
		w.Tick(start.Add(50 * time.Millisecond))
		_, _ = w.Move(&scenev1.MoveRequest{Identity: id, Membership: e.Membership, InputSequence: 2, DirectionY: 1}, start.Add(75*time.Millisecond))
		w.Tick(start.Add(125 * time.Millisecond))
		p := snap(t, w, 1).Players[0]
		if math.Abs(float64(p.X-525.5)) > 0.01 || math.Abs(float64(p.Y-393)) > 0.01 {
			t.Fatalf("position=(%v,%v), want (525.5,393)", p.X, p.Y)
		}
	})
}

func TestWorldFailedReplacementPreservesCurrentMember(t *testing.T) {
	w, _ := NewWorld(Options{})
	now := time.Unix(1200, 0)
	oldID := identity(1, 1, 1, 1)
	old := enter(t, w, oldID, 1, now)
	w.tokenSource = func() (string, error) { return "", errors.New("random source failed") }
	high := identity(1, 1, 2, 1)
	if _, err := w.Enter(&scenev1.EnterRequest{Identity: high, EnterSequence: 1}, now.Add(time.Millisecond)); err == nil {
		t.Fatal("replacement should return random source error")
	}
	w.tokenSource = randomToken
	move, err := w.Move(&scenev1.MoveRequest{Identity: oldID, Membership: old.Membership, InputSequence: 1, DirectionX: 1}, now.Add(time.Millisecond))
	if err != nil || move.Status != scenev1.Status_STATUS_OK {
		t.Fatalf("old member lost after failed replacement: response=%v err=%v", move, err)
	}
	if got := len(snap(t, w, 1).Players); got != 1 || snap(t, w, 1).Players[0].Generation != 1 {
		t.Fatal("failed replacement changed scene membership")
	}
}

func TestCustomMapSpawnsOnlyOnUniqueOpenTilesAndUsesMapBounds(t *testing.T) {
	m := Map{Width: 3, Height: 2, Tiles: []Tile{Tile(1), Tile(0), Tile(2), Tile(0), Tile(1), Tile(0)}}
	w, err := NewWorld(Options{MaxPlayersPerRealm: 2, Map: m})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	enter(t, w, identity(1, 1, 1, 1), 1, now)
	enter(t, w, identity(1, 2, 1, 1), 1, now)
	s := snap(t, w, 1)
	if s.MapWidth != 3*64 || s.MapHeight != 2*64 {
		t.Fatalf("map bounds=%dx%d, want 192x128", s.MapWidth, s.MapHeight)
	}
	used := map[[2]float32]bool{}
	for _, p := range s.Players {
		x, y := int(p.X/64), int(p.Y/64)
		if m.Tiles[y*m.Width+x] != Tile(0) {
			t.Fatalf("player %d spawned on blocked tile (%d,%d)", p.PlayerId, x, y)
		}
		if p.X != float32(x*64+32) || p.Y != float32(y*64+32) {
			t.Fatalf("player %d spawn not at tile center: (%v,%v)", p.PlayerId, p.X, p.Y)
		}
		key := [2]float32{p.X, p.Y}
		if used[key] {
			t.Fatalf("duplicate spawn at %v", key)
		}
		used[key] = true
	}
}

func TestCustomLegacySizeMapAvoidsBlockedCompatibilitySpawn(t *testing.T) {
	for _, obstacle := range []Tile{Tile(1), Tile(2)} {
		t.Run(map[Tile]string{Tile(1): "hard", Tile(2): "soft"}[obstacle], func(t *testing.T) {
			m := DefaultMap()
			m.Tiles[6*m.Width+8] = obstacle // 旧兼容坐标 (512,384) 的格子。
			w, err := NewWorld(Options{MaxPlayersPerRealm: 2, Map: m})
			if err != nil {
				t.Fatal(err)
			}
			now := time.Unix(1050, 0)
			id := identity(1, 1, 1, 1)
			entered := enter(t, w, id, 1, now)
			p := entered.Snapshot.Players[0]
			if collidesCircle(m.Tiles, m.Width, m.Height, float64(p.X), float64(p.Y), playerRadius) {
				t.Fatalf("single-player entry spawned inside tile %d at (%v,%v)", obstacle, p.X, p.Y)
			}
			if p.X == 512 && p.Y == 384 {
				t.Fatal("blocked compatibility coordinate was retained")
			}
			if got, err := w.Move(&scenev1.MoveRequest{Identity: id, Membership: entered.Membership, InputSequence: 1, DirectionX: 1}, now); err != nil || got.Status != scenev1.Status_STATUS_OK {
				t.Fatalf("Move status=%v err=%v", got.GetStatus(), err)
			}
			w.Tick(now.Add(100 * time.Millisecond))
			if moved := snap(t, w, 1).Players[0]; moved.X == p.X && moved.Y == p.Y {
				t.Fatal("player could not move after entering a custom map")
			}
		})
	}
}

func TestCustomMapBombDropsAtOpenTileCenter(t *testing.T) {
	m := Map{Width: 2, Height: 2, Tiles: []Tile{Tile(0), Tile(1), Tile(0), Tile(2)}}
	w, err := NewWorld(Options{MaxPlayersPerRealm: 2, Map: m})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1100, 0)
	first := enter(t, w, identity(1, 1, 1, 1), 1, now)
	enter(t, w, identity(1, 2, 1, 1), 1, now)
	resp, err := w.PlaceBombContext(context.Background(), &scenev1.PlaceBombRequest{Identity: identity(1, 1, 1, 1), Membership: first.Membership, InputSequence: 1}, now)
	if err != nil || resp.Status != scenev1.Status_STATUS_OK {
		t.Fatalf("PlaceBomb status=%v err=%v", resp.GetStatus(), err)
	}
	s := w.scenes[1]
	for _, bo := range s.battle.bombs {
		if bo.x != 32 || bo.y != 32 || s.tiles[0] != 0 {
			t.Fatalf("bomb=(%v,%v) on tiles=%v; want open tile center (32,32)", bo.x, bo.y, s.tiles)
		}
		return
	}
	t.Fatal("PlaceBomb succeeded without storing a bomb")
}
