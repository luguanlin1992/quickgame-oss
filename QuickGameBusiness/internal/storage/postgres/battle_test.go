package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"example.local/demo/internal/battle"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
)

func TestBattleResultIdempotencyAndLeaderboardOrdering(t *testing.T) {
	_, pool := fixture(t)
	store := NewBattleStore(pool)
	ctx := context.Background()
	started := time.Now().UTC().Truncate(time.Microsecond)
	result := battle.Result{RealmID: 71, BattleID: "battle-idempotency", ConfigVersion: "rules-v1", StartedAt: started, EndedAt: started.Add(time.Second), WinnerID: 20, Players: []battle.PlayerResult{{PlayerID: 20, HP: 10, Alive: true}, {PlayerID: 3, HP: 0}, {PlayerID: 7, HP: 40, Left: true}}}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := store.SaveBattleResult(ctx, result); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var finalHP int32
	var alive, left bool
	if err := pool.QueryRow(ctx, `SELECT final_hp,alive,"left" FROM battle_result_players WHERE realm_id=$1 AND battle_id=$2 AND player_id=$3`, int64(result.RealmID), result.BattleID, "7").Scan(&finalHP, &alive, &left); err != nil {
		t.Fatal(err)
	}
	if finalHP != 40 || alive || !left {
		t.Fatalf("departed participant = hp %d alive %v left %v", finalHP, alive, left)
	}
	first, rev, err := store.SaveBattleResult(ctx, result)
	if err != nil || first || rev != 1 {
		t.Fatalf("replay = (%v,%d,%v), want (false,1,nil)", first, rev, err)
	}
	_, rev, err = store.SaveBattleResult(ctx, battle.Result{RealmID: 71, BattleID: "battle-draw", ConfigVersion: "rules-v1", StartedAt: started, EndedAt: started.Add(2 * time.Second), Players: []battle.PlayerResult{{PlayerID: 20}, {PlayerID: 3}}})
	if err != nil || rev != 2 {
		t.Fatalf("draw = revision %d, err %v", rev, err)
	}
	_, rev, err = store.SaveBattleResult(ctx, battle.Result{RealmID: 71, BattleID: "battle-second-winner", ConfigVersion: "rules-v1", StartedAt: started, EndedAt: started.Add(3 * time.Second), WinnerID: 3, Players: []battle.PlayerResult{{PlayerID: 20}, {PlayerID: 3, HP: 5, Alive: true}}})
	if err != nil || rev != 3 {
		t.Fatalf("second win = revision %d, err %v", rev, err)
	}
	rev, rows, err := store.TopWins(ctx, 71, 10)
	if err != nil || rev != 3 || len(rows) != 2 || rows[0] != (battle.WinEntry{PlayerID: 3, Wins: 1}) || rows[1] != (battle.WinEntry{PlayerID: 20, Wins: 1}) {
		t.Fatalf("top wins = rev %d rows %#v err %v", rev, rows, err)
	}
	other, err := store.LeaderboardRevision(ctx, 72)
	if err != nil || other != 0 {
		t.Fatalf("isolated revision = %d, err %v", other, err)
	}
}

func TestBattleRejectsInvalidResultWithoutRevisionChange(t *testing.T) {
	_, pool := fixture(t)
	store := NewBattleStore(pool)
	ctx := context.Background()
	_, _, err := store.SaveBattleResult(ctx, battle.Result{RealmID: 1, BattleID: "invalid", StartedAt: time.Now(), EndedAt: time.Now()})
	if err == nil {
		t.Fatal("expected invalid result error")
	}
	rev, err := store.LeaderboardRevision(ctx, 1)
	if err != nil || rev != 0 {
		t.Fatalf("revision = %d, err %v", rev, err)
	}
}

func TestBattleParticipantCanLeaveWithRemainingHP(t *testing.T) {
	started := time.Now().UTC()
	err := validateBattleResult(battle.Result{RealmID: 1, BattleID: "left-player", ConfigVersion: "v1", StartedAt: started, EndedAt: started.Add(time.Second), WinnerID: 9, Players: []battle.PlayerResult{{PlayerID: 7, HP: 40, Left: true}, {PlayerID: 9, HP: 20, Alive: true}}})
	if err != nil {
		t.Fatalf("valid departed participant rejected: %v", err)
	}
}

func TestBattleLeaderboardRevisionMatchesWinsDuringConcurrentCommits(t *testing.T) {
	_, pool := fixture(t)
	store := NewBattleStore(pool)
	ctx := context.Background()
	started := time.Now().UTC()
	const writes = 40
	var wg sync.WaitGroup
	failures := make(chan error, writes+1)
	for i := 0; i < writes; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := battle.Result{RealmID: 91, BattleID: fmt.Sprintf("concurrent-%d", i), ConfigVersion: "v1", StartedAt: started, EndedAt: started.Add(time.Second), WinnerID: 77, Players: []battle.PlayerResult{{PlayerID: 77, HP: 10, Alive: true}, {PlayerID: 88}}}
			if _, _, err := store.SaveBattleResult(ctx, r); err != nil {
				failures <- err
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < writes*3; i++ {
			rev, rows, err := store.TopWins(ctx, 91, 10)
			if err != nil {
				failures <- err
				return
			}
			if len(rows) > 0 && (len(rows) != 1 || rows[0].PlayerID != 77 || rows[0].Wins != rev) {
				failures <- fmt.Errorf("inconsistent leaderboard snapshot: revision=%d rows=%#v", rev, rows)
				return
			}
		}
	}()
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
}

func TestBattleUnknownCommitReplayDoesNotCountWinTwice(t *testing.T) {
	_, pool := fixture(t)
	store := NewBattleStore(ambiguousDatabase{Pool: pool})
	started := time.Now().UTC()
	result := battle.Result{RealmID: 101, BattleID: "commit-response-lost", ConfigVersion: "v1", StartedAt: started, EndedAt: started.Add(time.Second), WinnerID: 51, Players: []battle.PlayerResult{{PlayerID: 51, HP: 1, Alive: true}, {PlayerID: 52}}}
	_, _, err := store.SaveBattleResult(context.Background(), result)
	if !errors.Is(err, persistence.ErrResultUnknown) {
		t.Fatalf("first save error = %v, want unknown commit", err)
	}
	first, revision, err := NewBattleStore(pool).SaveBattleResult(context.Background(), result)
	if err != nil || first || revision != 1 {
		t.Fatalf("replay = first %v revision %d err %v", first, revision, err)
	}
	var wins int64
	if err := pool.QueryRow(context.Background(), `SELECT wins FROM battle_win_counts WHERE realm_id=101 AND player_id='51'`).Scan(&wins); err != nil {
		t.Fatal(err)
	}
	if wins != 1 {
		t.Fatalf("wins after replay = %d, want 1", wins)
	}
}

func TestBattleParticipantWriteFailureRollsBackWholeResult(t *testing.T) {
	_, pool := fixture(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `
CREATE FUNCTION fail_battle_participant_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'forced participant write failure'; END;
$$;
CREATE TRIGGER fail_battle_participant BEFORE INSERT ON battle_result_players
FOR EACH ROW EXECUTE FUNCTION fail_battle_participant_insert();`)
	if err != nil {
		t.Fatal(err)
	}
	store := NewBattleStore(pool)
	started := time.Now().UTC()
	result := battle.Result{RealmID: 102, BattleID: "rollback-whole-result", ConfigVersion: "v1", StartedAt: started, EndedAt: started.Add(time.Second), WinnerID: 61, Players: []battle.PlayerResult{{PlayerID: 61, HP: 5, Alive: true}, {PlayerID: 62}}}
	if _, _, err := store.SaveBattleResult(ctx, result); err == nil {
		t.Fatal("expected participant insertion failure")
	}
	var results, winners int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM battle_results WHERE realm_id=102 AND battle_id='rollback-whole-result'`).Scan(&results); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM battle_win_counts WHERE realm_id=102`).Scan(&winners); err != nil {
		t.Fatal(err)
	}
	revision, err := store.LeaderboardRevision(ctx, 102)
	if err != nil {
		t.Fatal(err)
	}
	if results != 0 || winners != 0 || revision != 0 {
		t.Fatalf("partial state after rollback: results=%d winners=%d revision=%d", results, winners, revision)
	}
}
