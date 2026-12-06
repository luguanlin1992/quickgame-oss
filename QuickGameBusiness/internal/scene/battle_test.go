package scene

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
)

func battleWorld(t *testing.T, realms ...uint32) (*World, map[uint32]map[int64]string, time.Time) {
	t.Helper()
	w, err := NewWorld(Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	credentials := make(map[uint32]map[int64]string)
	for _, realm := range realms {
		credentials[realm] = make(map[int64]string)
		for player := int64(1); player <= 2; player++ {
			id := identity(realm, player, 1, 1)
			e := enter(t, w, id, 1, now)
			credentials[realm][player] = e.Membership
		}
	}
	return w, credentials, now
}

func placeBomb(t *testing.T, w *World, realm uint32, player int64, credential string, seq uint64, now time.Time) scenev1.Status {
	t.Helper()
	resp, err := w.PlaceBombContext(t.Context(), &scenev1.PlaceBombRequest{Identity: identity(realm, player, 1, 1), Membership: credential, InputSequence: seq}, now)
	if err != nil {
		t.Fatal(err)
	}
	return resp.Status
}

func TestBattleStartsWithDistinctGridSpawnsAndPublishesRules(t *testing.T) {
	w, _, now := battleWorld(t, 1)
	s := snap(t, w, 1)
	if s.Phase != gamev1.BattlePhase_BATTLE_PHASE_ACTIVE {
		t.Fatalf("phase=%v", s.Phase)
	}
	if len(s.Players) != 2 || s.Players[0].X == s.Players[1].X && s.Players[0].Y == s.Players[1].Y {
		t.Fatalf("players lack distinct spawns: %+v", s.Players)
	}
	if s.Rules == nil || s.Rules.FuseMs != 3000 || s.Rules.MaxBombs != 4 || s.Rules.Damage != 10 || s.Rules.InitialHp != 100 || s.Rules.BlastRange != 3 {
		t.Fatalf("rules=%+v", s.Rules)
	}
	if now.IsZero() {
		t.Fatal("invalid fixture time")
	}
}

func TestBlastCellsStopsAtWallsAndHonorsConfiguredRange(t *testing.T) {
	// 中心在 (3,1)：左侧硬墙、右侧软墙、上下方向用于核对距离与边界。
	tiles := make([]Tile, 7*5)
	tiles[1*7+1] = 1
	tiles[1*7+5] = 2
	tests := []struct {
		name       string
		rangeCells int
		want       map[Cell]bool
		breaks     []Cell
	}{
		{name: "range one", rangeCells: 1, want: map[Cell]bool{{3, 1}: true, {2, 1}: true, {4, 1}: true, {3, 0}: true, {3, 2}: true}},
		{name: "range three wall truncation", rangeCells: 3, want: map[Cell]bool{{3, 1}: true, {2, 1}: true, {3, 0}: true, {3, 2}: true, {3, 3}: true, {3, 4}: true, {4, 1}: true, {5, 1}: true}, breaks: []Cell{{5, 1}}},
		{name: "range thirty two edge truncation", rangeCells: 32, want: map[Cell]bool{{3, 1}: true, {2, 1}: true, {3, 0}: true, {3, 2}: true, {3, 3}: true, {3, 4}: true, {4, 1}: true, {5, 1}: true}, breaks: []Cell{{5, 1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hit, destroyed := blastCells(tiles, 7, 5, 3, 1, tt.rangeCells)
			got := make(map[Cell]bool, len(hit))
			for _, cell := range hit {
				got[cell] = true
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("hit cells=%v, want %v", got, tt.want)
			}
			if !reflect.DeepEqual(destroyed, tt.breaks) {
				t.Fatalf("destroyed=%v, want %v", destroyed, tt.breaks)
			}
			if tiles[1*7+1] != 1 {
				t.Fatal("blast calculation mutated or destroyed hard wall")
			}
		})
	}
}

func TestBlastCellsSupportsMaximumConfiguredRange(t *testing.T) {
	tiles := make([]Tile, 65)
	hit, destroyed := blastCells(tiles, 65, 1, 32, 0, 32)
	if len(hit) != 65 || len(destroyed) != 0 {
		t.Fatalf("maximum range hit=%d destroyed=%v, want all 65 cells and no walls", len(hit), destroyed)
	}
	seen := make(map[int]bool, len(hit))
	for _, cell := range hit {
		seen[cell.X] = true
	}
	if len(seen) != 65 || !seen[0] || !seen[32] || !seen[64] {
		t.Fatalf("maximum range did not reach both map edges: %v", seen)
	}
}

func TestBattleSameTickBombsUseOneMapSnapshotRegardlessOfOrder(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		w, _, now := battleWorld(t, 1)
		s := w.scenes[1]
		// 两枚炸弹从软墙两侧同时爆炸；都只能命中墙本身，不能穿过另一枚爆炸造成的破坏。
		s.mapWidth, s.mapHeight = 7, 3
		s.tiles = make([]Tile, 21)
		s.tiles[1*7+3] = 2
		w.opts.Map = Map{Width: 7, Height: 3, Tiles: append([]Tile(nil), s.tiles...)}
		for player, x := range map[int64]float64{1: 2*gridSize + 32, 2: 4*gridSize + 32} {
			s.members[player].x, s.members[player].y = x, gridSize+32
		}
		bombs := []*bomb{
			{id: "a", owner: 1, x: 2*gridSize + 32, y: gridSize + 32, explodes: now},
			{id: "b", owner: 2, x: 4*gridSize + 32, y: gridSize + 32, explodes: now},
		}
		if reverse {
			bombs[0], bombs[1] = bombs[1], bombs[0]
		}
		for _, bo := range bombs {
			s.battle.bombs[bo.id] = bo
		}
		w.opts.Rules.BlastRange = 3
		w.tickBattle(1, s, now)
		if s.tiles[10] != 0 {
			t.Fatalf("reverse=%v soft wall was not destroyed: %d", reverse, s.tiles[10])
		}
		if len(s.battle.explosions) != 2 {
			t.Fatalf("reverse=%v explosions=%d", reverse, len(s.battle.explosions))
		}
		for id, p := range s.battle.participants {
			if p.hp != 90 {
				t.Fatalf("reverse=%v player %d hp=%d, want one hit", reverse, id, p.hp)
			}
		}
	}
}

func TestBattleDamagesPlayerOnceWhenCircleTouchesSeveralCellsOfOneBlast(t *testing.T) {
	w, credentials, now := battleWorld(t, 1)
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.scenes[1].members[1].x, w.scenes[1].members[1].y = 32, 32
	w.scenes[1].members[2].x, w.scenes[1].members[2].y = 64, 64
	w.unlock()
	if got := placeBomb(t, w, 1, 1, credentials[1][1], 1, now); got != scenev1.Status_STATUS_OK {
		t.Fatal(got)
	}
	w.Tick(now.Add(3 * time.Second))
	for _, p := range snap(t, w, 1).Players {
		if p.PlayerId == 2 && p.Hp != 90 {
			t.Fatalf("player touching multiple blast cells hp=%d, want one 10-point hit", p.Hp)
		}
	}
}

func battleWorldWithSoftWall(t *testing.T, damage int) (*World, map[int64]string, time.Time) {
	t.Helper()
	now := time.Unix(1_800_000_000, 0)
	tiles := make([]Tile, 8*8)
	tiles[1] = 2 // 开局出生格右侧的软墙，可由出生在 (0,0) 格的玩家炸开。
	w, err := NewWorld(Options{
		MaxPlayersPerRealm: 4,
		Rules:              Rules{Fuse: 3 * time.Second, MaxBombs: 4, Damage: damage, InitialHP: 100, BlastRange: 3, ConfigVersion: "test"},
		Map:                Map{Width: 8, Height: 8, Tiles: tiles},
	})
	if err != nil {
		t.Fatal(err)
	}
	credentials := make(map[int64]string)
	for player := int64(1); player <= 2; player++ {
		entered := enter(t, w, identity(1, player, 1, 1), 1, now)
		credentials[player] = entered.Membership
	}
	return w, credentials, now
}

func TestBattleCancelledByLeaveRestoresMapAndMovesWaitingPlayerOutOfWall(t *testing.T) {
	w, credentials, now := battleWorldWithSoftWall(t, 10)
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	s.members[2].x, s.members[2].y = 96, 32
	w.unlock()
	if got := placeBomb(t, w, 1, 1, credentials[1], 1, now); got != scenev1.Status_STATUS_OK {
		t.Fatalf("place status=%v", got)
	}
	w.Tick(now.Add(3 * time.Second))
	if got := w.scenes[1].tiles[1]; got != 0 {
		t.Fatalf("soft wall after explosion=%d, want destroyed", got)
	}
	if _, err := w.Leave(&scenev1.LeaveRequest{Identity: identity(1, 1, 1, 1), Membership: credentials[1]}, now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	snapshot := snap(t, w, 1)
	if snapshot.Phase != gamev1.BattlePhase_BATTLE_PHASE_WAITING || w.scenes[1].tiles[1] != 2 {
		t.Fatalf("after cancelled battle phase=%v wall=%d, want waiting and restored soft wall", snapshot.Phase, w.scenes[1].tiles[1])
	}
	member := w.scenes[1].members[2]
	if collidesCircle(w.scenes[1].tiles, w.scenes[1].mapWidth, w.scenes[1].mapHeight, member.x, member.y, 12) {
		t.Fatalf("waiting player remained in restored obstacle at (%v,%v)", member.x, member.y)
	}
}

func TestBattleDisplayExpiryWithoutRestartRestoresMapAndRelocatesSpectator(t *testing.T) {
	w, credentials, now := battleWorldWithSoftWall(t, 100)
	spectatorIdentity := identity(1, 3, 1, 1)
	spectator := enter(t, w, spectatorIdentity, 1, now)
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := w.scenes[1]
	s.members[2].x, s.members[2].y = 96, 32
	w.unlock()
	if got := placeBomb(t, w, 1, 1, credentials[1], 1, now); got != scenev1.Status_STATUS_OK {
		t.Fatalf("place status=%v", got)
	}
	explodedAt := now.Add(3 * time.Second)
	w.Tick(explodedAt)
	if phase := snap(t, w, 1).Phase; phase != gamev1.BattlePhase_BATTLE_PHASE_SETTLING {
		t.Fatalf("phase after explosion=%v, want settling", phase)
	}
	if got := w.scenes[1].tiles[1]; got != 0 {
		t.Fatalf("soft wall after explosion=%d, want destroyed", got)
	}
	pending, err := w.PendingResultsContext(t.Context(), 1)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending results=%v err=%v", pending, err)
	}
	if status, err := w.AckResultContext(t.Context(), 1, pending[0].BattleId, explodedAt); err != nil || status != scenev1.Status_STATUS_OK {
		t.Fatalf("ack status=%v err=%v", status, err)
	}
	if _, err := w.Heartbeat(&scenev1.HeartbeatRequest{Identity: spectatorIdentity, Membership: spectator.Membership}, explodedAt.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.scenes[1].members[3].x, w.scenes[1].members[3].y = 96, 32
	w.unlock()
	for player := int64(1); player <= 2; player++ {
		if _, err := w.Leave(&scenev1.LeaveRequest{Identity: identity(1, player, 1, 1), Membership: credentials[player]}, explodedAt.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	w.Tick(explodedAt.Add(3 * time.Second))
	snapshot := snap(t, w, 1)
	if snapshot.Phase != gamev1.BattlePhase_BATTLE_PHASE_WAITING || w.scenes[1].tiles[1] != 2 {
		t.Fatalf("after display expiry phase=%v wall=%d, want waiting and restored soft wall", snapshot.Phase, w.scenes[1].tiles[1])
	}
	member := w.scenes[1].members[spectatorIdentity.PlayerId]
	if collidesCircle(w.scenes[1].tiles, w.scenes[1].mapWidth, w.scenes[1].mapHeight, member.x, member.y, 12) {
		t.Fatalf("spectator remained in restored obstacle at (%v,%v), membership=%q", member.x, member.y, spectator.Membership)
	}
}

func TestBattleBombFuseAndReplayLimit(t *testing.T) {
	w, credentials, now := battleWorld(t, 1)
	for seq := uint64(1); seq <= 4; seq++ {
		if got := placeBomb(t, w, 1, 1, credentials[1][1], seq, now); got != scenev1.Status_STATUS_OK {
			t.Fatalf("place %d status=%v", seq, got)
		}
	}
	if got := placeBomb(t, w, 1, 1, credentials[1][1], 5, now); got != scenev1.Status_STATUS_CAPACITY {
		t.Fatalf("fifth bomb status=%v", got)
	}
	if got := placeBomb(t, w, 1, 1, credentials[1][1], 4, now); got != scenev1.Status_STATUS_OK {
		t.Fatalf("replay status=%v", got)
	}
	if got := len(snap(t, w, 1).Bombs); got != 4 {
		t.Fatalf("bomb count=%d", got)
	}
	w.Tick(now.Add(2999 * time.Millisecond))
	if got := len(snap(t, w, 1).Bombs); got != 4 {
		t.Fatalf("early bomb count=%d", got)
	}
	w.Tick(now.Add(3 * time.Second))
	if got := len(snap(t, w, 1).Bombs); got != 0 {
		t.Fatalf("expired bomb count=%d", got)
	}
}

func TestBattlePendingResultSurvivesEmptyRealmAndRotatesRealms(t *testing.T) {
	w, credentials, now := battleWorld(t, 1, 2, 3)
	for _, realm := range []uint32{1, 2, 3} {
		at := now.Add(time.Duration(realm-1) * 4 * time.Second)
		for otherRealm, players := range credentials {
			for player, credential := range players {
				_, _ = w.Heartbeat(&scenev1.HeartbeatRequest{Identity: identity(otherRealm, player, 1, 1), Membership: credential}, at)
			}
		}
		// 使玩家 2 在爆炸时死亡，玩家 1 获胜。出生点在测试中调整为炸弹十字范围内。
		if err := w.lockContext(t.Context()); err != nil {
			t.Fatal(err)
		}
		w.scenes[realm].members[2].x, w.scenes[realm].members[2].y = w.scenes[realm].members[1].x, w.scenes[realm].members[1].y
		w.scenes[realm].members[2].hp = 10
		w.scenes[realm].battle.participants[2].hp = 10
		w.unlock()
		if got := placeBomb(t, w, realm, 1, credentials[realm][1], 1, at); got != scenev1.Status_STATUS_OK {
			t.Fatalf("realm %d place=%v", realm, got)
		}
		w.Tick(at.Add(3 * time.Second))
		for player := int64(1); player <= 2; player++ {
			_, err := w.Leave(&scenev1.LeaveRequest{Identity: identity(realm, player, 1, 1), Membership: credentials[realm][player]}, at.Add(3*time.Second))
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	first, err := w.PendingResultsContext(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.PendingResultsContext(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	third, err := w.PendingResultsContext(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || len(second) != 1 || len(third) != 1 {
		t.Fatalf("batch sizes=%d,%d,%d", len(first), len(second), len(third))
	}
	seen := map[uint32]bool{first[0].RealmId: true, second[0].RealmId: true, third[0].RealmId: true}
	if len(seen) != 3 {
		t.Fatalf("pending realm batches did not rotate: %d,%d,%d", first[0].RealmId, second[0].RealmId, third[0].RealmId)
	}
}

func TestBattleAckPublishesResultAndRestartsAfterThreeSeconds(t *testing.T) {
	w, credentials, now := battleWorld(t, 1)
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.scenes[1].members[2].x, w.scenes[1].members[2].y = w.scenes[1].members[1].x, w.scenes[1].members[1].y
	w.scenes[1].members[2].hp = 10
	w.scenes[1].battle.participants[2].hp = 10
	w.unlock()
	if got := placeBomb(t, w, 1, 1, credentials[1][1], 1, now); got != scenev1.Status_STATUS_OK {
		t.Fatal(got)
	}
	w.Tick(now.Add(3 * time.Second))
	before := snap(t, w, 1)
	if before.Phase != gamev1.BattlePhase_BATTLE_PHASE_SETTLING || before.Result != nil {
		t.Fatalf("unconfirmed result published: %+v", before)
	}
	pending, err := w.PendingResultsContext(t.Context(), 1)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%v err=%v", pending, err)
	}
	if status, err := w.AckResultContext(t.Context(), 1, pending[0].BattleId, now.Add(3*time.Second)); err != nil || status != scenev1.Status_STATUS_OK {
		t.Fatalf("ack=%v err=%v", status, err)
	}
	for player := int64(1); player <= 2; player++ {
		_, _ = w.Heartbeat(&scenev1.HeartbeatRequest{Identity: identity(1, player, 1, 1), Membership: credentials[1][player]}, now.Add(5*time.Second))
	}
	w.Tick(now.Add(5999 * time.Millisecond))
	if got := snap(t, w, 1).Phase; got != gamev1.BattlePhase_BATTLE_PHASE_FINISHED {
		t.Fatalf("phase before 3 seconds=%v", got)
	}
	w.Tick(now.Add(6 * time.Second))
	after := snap(t, w, 1)
	if after.Phase != gamev1.BattlePhase_BATTLE_PHASE_ACTIVE || after.BattleId == before.BattleId {
		t.Fatalf("not restarted: %+v", after)
	}
	for _, player := range after.Players {
		if player.Hp != 100 {
			t.Fatalf("player %d hp=%d", player.PlayerId, player.Hp)
		}
	}
}

func TestBattleExplosionDamagesEachParticipantOncePerBombAndDrawsOnSimultaneousDeath(t *testing.T) {
	w, credentials, now := battleWorld(t, 1)
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	for player := int64(1); player <= 2; player++ {
		m := w.scenes[1].members[player]
		m.x, m.y, m.hp = 544, 416, 20
		w.scenes[1].battle.participants[player].hp = 20
	}
	w.unlock()
	for seq := uint64(1); seq <= 2; seq++ {
		if got := placeBomb(t, w, 1, 1, credentials[1][1], seq, now); got != scenev1.Status_STATUS_OK {
			t.Fatalf("place status=%v", got)
		}
	}
	w.Tick(now.Add(3*time.Second - time.Nanosecond))
	for _, p := range snap(t, w, 1).Players {
		if p.Hp != 20 {
			t.Fatalf("early damage: player %d hp=%d", p.PlayerId, p.Hp)
		}
	}
	w.Tick(now.Add(3 * time.Second))
	got := snap(t, w, 1)
	if got.Phase != gamev1.BattlePhase_BATTLE_PHASE_SETTLING {
		t.Fatalf("phase=%v", got.Phase)
	}
	if len(got.Explosions) != 2 {
		t.Fatalf("explosions=%d", len(got.Explosions))
	}
	for _, p := range got.Players {
		if p.Hp != 0 {
			t.Fatalf("player %d hp=%d, want zero", p.PlayerId, p.Hp)
		}
	}
	pending, err := w.PendingResultsContext(t.Context(), 5)
	if err != nil || len(pending) != 1 || pending[0].WinnerId != 0 {
		t.Fatalf("draw result=%v err=%v", pending, err)
	}
	if got := placeBomb(t, w, 1, 1, credentials[1][1], 3, now.Add(3*time.Second)); got != scenev1.Status_STATUS_UNAVAILABLE {
		t.Fatalf("dead placement status=%v", got)
	}
	w.Tick(now.Add(3500 * time.Millisecond))
	if got := len(snap(t, w, 1).Explosions); got != 0 {
		t.Fatalf("expired display effects=%d", got)
	}
}

func TestBattleLeavingCancelsWithoutResultAndClearsOwnedBomb(t *testing.T) {
	w, credentials, now := battleWorld(t, 1)
	if got := placeBomb(t, w, 1, 1, credentials[1][1], 1, now); got != scenev1.Status_STATUS_OK {
		t.Fatal(got)
	}
	if _, err := w.Leave(&scenev1.LeaveRequest{Identity: identity(1, 1, 1, 1), Membership: credentials[1][1]}, now); err != nil {
		t.Fatal(err)
	}
	pending, err := w.PendingResultsContext(t.Context(), 10)
	if err != nil || len(pending) != 0 {
		t.Fatalf("leave produced result: %v err=%v", pending, err)
	}
	if got := snap(t, w, 1); len(got.Bombs) != 0 || got.Phase != gamev1.BattlePhase_BATTLE_PHASE_WAITING {
		t.Fatalf("state after leave=%+v", got)
	}
}

func TestBombBlastUsesConfiguredRangeAndCircularPlayerBounds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		x, y   float64
		wantHP uint32
	}{
		{name: "inside range", x: 224, y: 32, wantHP: 90},
		{name: "map edge beyond range", x: 1024, y: 32, wantHP: 100},
		{name: "vertical distance beyond range", x: 32, y: 768, wantHP: 100},
		{name: "circle touches last affected tile", x: 268, y: 32, wantHP: 90},
		{name: "circle outside last affected tile", x: 268.01, y: 32, wantHP: 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, credentials, now := battleWorld(t, 1)
			if err := w.lockContext(t.Context()); err != nil {
				t.Fatal(err)
			}
			w.scenes[1].members[1].x, w.scenes[1].members[1].y = 32, 32
			w.scenes[1].members[2].x, w.scenes[1].members[2].y = tc.x, tc.y
			w.unlock()
			if got := placeBomb(t, w, 1, 1, credentials[1][1], 1, now); got != scenev1.Status_STATUS_OK {
				t.Fatal(got)
			}
			w.Tick(now.Add(3 * time.Second))
			for _, p := range snap(t, w, 1).Players {
				if p.PlayerId == 2 && p.Hp != tc.wantHP {
					t.Fatalf("target hp=%d, want %d", p.Hp, tc.wantHP)
				}
			}
		})
	}
}

func TestBattleReplacementLeavesOldIdentityAndNewMemberSpectates(t *testing.T) {
	w, err := NewWorld(Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_900_000_000, 0)
	old := enter(t, w, identity(1, 1, 1, 1), 1, now)
	enter(t, w, identity(1, 2, 1, 1), 1, now)
	enter(t, w, identity(1, 3, 1, 1), 1, now)
	id := identity(1, 1, 1, 2)
	got := enter(t, w, id, 2, now.Add(time.Second))
	if got.Snapshot.Phase != gamev1.BattlePhase_BATTLE_PHASE_WAITING {
		t.Fatalf("replacement did not cancel the two-player round: %v", got.Snapshot.Phase)
	}
	if got.Snapshot.Players[0].Participating {
		t.Fatal("replacement inherited old participation")
	}
	place, err := w.PlaceBombContext(t.Context(), &scenev1.PlaceBombRequest{Identity: id, Membership: got.Membership, InputSequence: 1}, now.Add(time.Second))
	if err != nil || place.Status != scenev1.Status_STATUS_UNAVAILABLE {
		t.Fatalf("replacement bomb status=%v err=%v", place.GetStatus(), err)
	}
	_ = old
}

func TestBattleTickFreezesDeadAndSettlingMovement(t *testing.T) {
	w, _, now := battleWorld(t, 1)
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	m := w.scenes[1].members[1]
	m.dx, m.dy, m.lastInputAt = 1, 0, now
	m.hp = 0
	w.scenes[1].battle.participants[1].hp = 0
	beforeX, beforeY := m.x, m.y
	w.unlock()
	w.Tick(now.Add(100 * time.Millisecond))
	if got := snap(t, w, 1).Players[0]; float64(got.X) != beforeX || float64(got.Y) != beforeY {
		t.Fatalf("dead player moved: %+v", got)
	}
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	m = w.scenes[1].members[2]
	m.dx, m.dy, m.lastInputAt = 1, 0, now.Add(100*time.Millisecond)
	w.scenes[1].battle.phase = gamev1.BattlePhase_BATTLE_PHASE_SETTLING
	beforeX, beforeY = m.x, m.y
	w.unlock()
	w.Tick(now.Add(200 * time.Millisecond))
	for _, p := range snap(t, w, 1).Players {
		if p.PlayerId == 2 && (float64(p.X) != beforeX || float64(p.Y) != beforeY) {
			t.Fatalf("settling player moved: %+v", p)
		}
	}
}

func TestBattleAckRetryIsIdempotent(t *testing.T) {
	w, credentials, now := battleWorld(t, 1)
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.scenes[1].members[2].x, w.scenes[1].members[2].y = w.scenes[1].members[1].x, w.scenes[1].members[1].y
	w.scenes[1].members[2].hp, w.scenes[1].battle.participants[2].hp = 10, 10
	w.unlock()
	placeBomb(t, w, 1, 1, credentials[1][1], 1, now)
	w.Tick(now.Add(3 * time.Second))
	pending, _ := w.PendingResultsContext(t.Context(), 1)
	ackAt := now.Add(3 * time.Second)
	if status, err := w.AckResultContext(t.Context(), 1, pending[0].BattleId, ackAt); err != nil || status != scenev1.Status_STATUS_OK {
		t.Fatalf("first ack=%v %v", status, err)
	}
	if status, err := w.AckResultContext(t.Context(), 1, pending[0].BattleId, ackAt.Add(2*time.Second)); err != nil || status != scenev1.Status_STATUS_OK {
		t.Fatalf("retry ack=%v %v", status, err)
	}
	for player := int64(1); player <= 2; player++ {
		_, _ = w.Heartbeat(&scenev1.HeartbeatRequest{Identity: identity(1, player, 1, 1), Membership: credentials[1][player]}, ackAt.Add(2*time.Second))
	}
	w.Tick(ackAt.Add(3 * time.Second))
	if got := snap(t, w, 1); got.Phase != gamev1.BattlePhase_BATTLE_PHASE_ACTIVE {
		t.Fatalf("retry reset display timer: phase=%v", got.Phase)
	}
}

func TestPendingResultsLimitTwoAdvancesPastLastSelectedRealm(t *testing.T) {
	w, credentials, now := battleWorld(t, 1, 2, 3, 4)
	for realm := uint32(1); realm <= 4; realm++ {
		if err := w.lockContext(t.Context()); err != nil {
			t.Fatal(err)
		}
		w.scenes[realm].members[2].x, w.scenes[realm].members[2].y = w.scenes[realm].members[1].x, w.scenes[realm].members[1].y
		w.scenes[realm].members[2].hp, w.scenes[realm].battle.participants[2].hp = 10, 10
		w.unlock()
		placeBomb(t, w, realm, 1, credentials[realm][1], 1, now)
	}
	w.Tick(now.Add(3 * time.Second))
	first, err := w.PendingResultsContext(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.PendingResultsContext(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 2 || len(second) != 2 || first[0].RealmId != 1 || first[1].RealmId != 2 || second[0].RealmId != 3 || second[1].RealmId != 4 {
		t.Fatalf("batches=%v then %v", realmIDs(first), realmIDs(second))
	}
}
func realmIDs(ps []*scenev1.PendingResult) []uint32 {
	ids := make([]uint32, len(ps))
	for i, p := range ps {
		ids[i] = p.RealmId
	}
	return ids
}

func TestWorldRejectsMoreSpawnSlotsThanGrid(t *testing.T) {
	if _, err := NewWorld(Options{MaxPlayersPerRealm: 193}); err == nil {
		t.Fatal("accepted capacity exceeding 16x12 spawn slots")
	}
}

func TestPlaceBombTokenFailureDoesNotIntegrateOrBumpVersion(t *testing.T) {
	w, credentials, now := battleWorld(t, 1)
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	m := w.scenes[1].members[1]
	m.dx, m.dy, m.lastInputAt = 1, 0, now
	beforeX, beforeY, beforeVersion := m.x, m.y, w.scenes[1].version
	w.tokenSource = func() (string, error) { return "", errors.New("token failure") }
	w.unlock()
	if _, err := w.PlaceBombContext(t.Context(), &scenev1.PlaceBombRequest{Identity: identity(1, 1, 1, 1), Membership: credentials[1][1], InputSequence: 1}, now.Add(100*time.Millisecond)); err == nil {
		t.Fatal("expected token failure")
	}
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer w.unlock()
	if m.x != beforeX || m.y != beforeY || w.scenes[1].version != beforeVersion {
		t.Fatalf("failure mutated member: pos=(%v,%v) version=%d", m.x, m.y, w.scenes[1].version)
	}
}

func TestPlaceBombCancellationDoesNotIntegrateOrBumpVersion(t *testing.T) {
	w, credentials, now := battleWorld(t, 1)
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	m := w.scenes[1].members[1]
	m.dx, m.dy, m.lastInputAt = 1, 0, now
	beforeX, beforeY, beforeVersion := m.x, m.y, w.scenes[1].version
	ctx, cancel := context.WithCancel(t.Context())
	w.tokenSource = func() (string, error) { cancel(); return "allocated", nil }
	w.unlock()
	_, err := w.PlaceBombContext(ctx, &scenev1.PlaceBombRequest{Identity: identity(1, 1, 1, 1), Membership: credentials[1][1], InputSequence: 1}, now.Add(100*time.Millisecond))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("PlaceBombContext error=%v", err)
	}
	if err := w.lockContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer w.unlock()
	if m.x != beforeX || m.y != beforeY || w.scenes[1].version != beforeVersion {
		t.Fatalf("cancellation mutated member: pos=(%v,%v) version=%d", m.x, m.y, w.scenes[1].version)
	}
}

func TestBattleRulesInitialHPFitsSignedSettlementField(t *testing.T) {
	valid := Rules{Fuse: time.Second, MaxBombs: 1, Damage: 1, InitialHP: math.MaxInt32, BlastRange: 1}
	if err := valid.validate(); err != nil {
		t.Fatalf("MaxInt32 HP should be representable: %v", err)
	}
	invalid := valid
	invalid.InitialHP = int64ToInt(int64(math.MaxInt32) + 1)
	if err := invalid.validate(); err == nil {
		t.Fatal("accepted InitialHP that cannot fit postgres final_hp int32")
	}
	for _, blastRange := range []int{0, 33} {
		invalid := valid
		invalid.BlastRange = blastRange
		if err := invalid.validate(); err == nil {
			t.Errorf("accepted BlastRange=%d outside 1–32", blastRange)
		}
	}
}
func int64ToInt(v int64) int { return int(v) }
