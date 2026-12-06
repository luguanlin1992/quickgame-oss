package postgres

import (
	"context"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"sync"
	"testing"
	"time"
)

func TestTryAcquireIdleConcurrent(t *testing.T) {
	s, db := fixture(t)
	ctx := context.Background()
	key := ownership.Key{RealmID: 1, PlayerID: 1201}
	if err := s.InitPlayer(ctx, persistence.Key{RealmID: key.RealmID, PlayerID: key.PlayerID}, 0); err != nil {
		t.Fatal(err)
	}
	a, _ := NewCoordinator(db)
	b, _ := NewCoordinator(db)
	start := make(chan struct{})
	type result struct {
		token ownership.Token
		err   error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, c := range []*Coordinator{a, b} {
		wg.Add(1)
		go func(c *Coordinator) {
			defer wg.Done()
			<-start
			token, err := c.TryAcquireIdle(ctx, key)
			results <- result{token, err}
		}(c)
	}
	close(start)
	wg.Wait()
	close(results)
	var acquired, occupied *result
	for got := range results {
		if got.err == nil {
			if acquired != nil {
				t.Fatal("multiple nodes acquired the same idle player")
			}
			copy := got
			acquired = &copy
			continue
		}
		var conflict *ownership.OccupiedError
		if !errors.Is(got.err, ownership.ErrOccupied) || !errors.As(got.err, &conflict) {
			t.Fatalf("loser error = %v, want occupied with current token", got.err)
		}
		copy := got
		occupied = &copy
	}
	if acquired == nil || occupied == nil {
		t.Fatalf("results missing winner or loser: winner=%v loser=%v", acquired, occupied)
	}
	var conflict *ownership.OccupiedError
	if !errors.As(occupied.err, &conflict) || conflict.Token != acquired.token {
		t.Fatalf("loser token = %+v, winner = %+v", conflict.Token, acquired.token)
	}
	var node string
	var epoch int64
	if err := db.QueryRow(ctx, "SELECT owner_node,owner_epoch FROM game_players WHERE realm_id=1 AND player_id='1201'").Scan(&node, &epoch); err != nil {
		t.Fatal(err)
	}
	if node != acquired.token.NodeID || epoch != acquired.token.Epoch {
		t.Fatalf("stored owner = %s/%d, winner = %+v", node, epoch, acquired.token)
	}
	// 本节点重复激活应复用已确认 token，不产生新代次。
	var winner *Coordinator
	if acquired.token.NodeID == a.NodeID() {
		winner = a
	} else {
		winner = b
	}
	if again, err := winner.TryAcquireIdle(ctx, key); err != nil || again != acquired.token {
		t.Fatalf("same-node activation = %+v, %v; want %+v", again, err, acquired.token)
	}
}

func TestTryAcquireIdleMissing(t *testing.T) {
	_, db := fixture(t)
	ctx := context.Background()
	key := ownership.Key{RealmID: 1, PlayerID: 1202}
	c, _ := NewCoordinator(db)
	var before, after int64
	if err := db.QueryRow(ctx, "SELECT count(*) FROM game_players WHERE realm_id=$1 AND player_id=$2", key.RealmID, fmt.Sprint(key.PlayerID)).Scan(&before); err != nil {
		t.Fatal(err)
	}
	token, err := c.TryAcquireIdle(ctx, key)
	if !errors.Is(err, ownership.ErrPlayerNotFound) {
		t.Fatalf("TryAcquireIdle = %+v, %v; want player not found", token, err)
	}
	if err := db.QueryRow(ctx, "SELECT count(*) FROM game_players WHERE realm_id=$1 AND player_id=$2", key.RealmID, fmt.Sprint(key.PlayerID)).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("missing-player acquisition changed row count: %d -> %d", before, after)
	}
}

func TestTryAcquireIdleChecksLeaseAfterRowLock(t *testing.T) {
	s, db := fixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key := ownership.Key{RealmID: 1, PlayerID: 1205}
	if err := s.InitPlayer(ctx, persistence.Key{RealmID: key.RealmID, PlayerID: key.PlayerID}, 0); err != nil {
		t.Fatal(err)
	}
	owner, _ := NewCoordinator(db)
	acquirer, _ := NewCoordinator(db)
	old, err := owner.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	if _, err := lock.Exec(ctx, `UPDATE game_players SET lease_until=clock_timestamp()+interval '100 milliseconds'
		WHERE realm_id=1 AND player_id='1205'`); err != nil {
		t.Fatal(err)
	}
	result := make(chan struct {
		token ownership.Token
		err   error
	}, 1)
	go func() {
		token, err := acquirer.TryAcquireIdle(ctx, key)
		result <- struct {
			token ownership.Token
			err   error
		}{token, err}
	}()
	time.Sleep(150 * time.Millisecond)
	if err := lock.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	got := <-result
	if got.err != nil || got.token.Epoch != old.Epoch+1 || got.token.NodeID != acquirer.NodeID() {
		t.Fatalf("expired lease after lock wait = %+v, %v; old = %+v", got.token, got.err, old)
	}
}

func TestTryAcquireIdleRejectsEpochOverflow(t *testing.T) {
	s, db := fixture(t)
	ctx := context.Background()
	key := ownership.Key{RealmID: 1, PlayerID: 1206}
	if err := s.InitPlayer(ctx, persistence.Key{RealmID: key.RealmID, PlayerID: key.PlayerID}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE game_players SET owner_epoch=9223372036854775807,lease_until='-infinity'
		WHERE realm_id=1 AND player_id='1206'`); err != nil {
		t.Fatal(err)
	}
	c, _ := NewCoordinator(db)
	if token, err := c.TryAcquireIdle(ctx, key); err == nil || token != (ownership.Token{}) {
		t.Fatalf("overflow acquisition = %+v, %v", token, err)
	}
}

func TestTryAcquireIdleVsLogin(t *testing.T) {
	for _, idleFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("idle_first_%t", idleFirst), func(t *testing.T) {
			s, db := fixture(t)
			ctx := context.Background()
			key := ownership.Key{RealmID: 1, PlayerID: 1203}
			if err := s.InitPlayer(ctx, persistence.Key{RealmID: key.RealmID, PlayerID: key.PlayerID}, 0); err != nil {
				t.Fatal(err)
			}
			idle, _ := NewCoordinator(db)
			login, _ := NewCoordinator(db)
			if idleFirst {
				old, err := idle.TryAcquireIdle(ctx, key)
				if err != nil {
					t.Fatal(err)
				}
				current, err := login.Claim(ctx, key)
				if err != nil || current.Epoch <= old.Epoch {
					t.Fatalf("login did not take over idle owner: old=%+v current=%+v err=%v", old, current, err)
				}
				if err := idle.Touch(ctx, key, old); !errors.Is(err, ownership.ErrLost) {
					t.Fatalf("old idle token remains usable: %v", err)
				}
				return
			}
			current, err := login.Claim(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			candidate, err := idle.TryAcquireIdle(ctx, key)
			var conflict *ownership.OccupiedError
			if !errors.Is(err, ownership.ErrOccupied) || !errors.As(err, &conflict) || conflict.Token != current || candidate != current {
				t.Fatalf("idle activation bypassed login owner: token=%+v conflict=%+v err=%v", candidate, conflict, err)
			}
		})
	}
}

func TestTryAcquireIdleCommitUnknown(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(fmt.Sprint(abort), func(t *testing.T) {
			store, db := fixture(t)
			ctx := context.Background()
			key := ownership.Key{RealmID: 1, PlayerID: 1204}
			if err := store.InitPlayer(ctx, persistence.Key{RealmID: key.RealmID, PlayerID: key.PlayerID}, 0); err != nil {
				t.Fatal(err)
			}
			c, _ := NewCoordinator(db)
			c.db = ambiguousDatabase{Pool: db, abort: abort}
			candidate, err := c.TryAcquireIdle(ctx, key)
			if !errors.Is(err, persistence.ErrResultUnknown) || candidate.NodeID != c.NodeID() || candidate.Epoch <= 0 {
				t.Fatalf("unknown commit = %+v, %v", candidate, err)
			}
			// 不确定结果由另一节点接管后，迟到的候选清理不能影响新 owner。
			nextOwner, _ := NewCoordinator(db)
			next, err := nextOwner.Claim(ctx, key)
			if err != nil || next.NodeID == candidate.NodeID {
				t.Fatalf("later owner not protected from candidate cleanup: %+v %v", next, err)
			}
			if err := c.ReleasePlayer(ctx, key, candidate); err != nil {
				t.Fatal(err)
			}
			if err := nextOwner.Touch(ctx, key, next); err != nil {
				t.Fatalf("candidate cleanup affected later owner: %v", err)
			}
		})
	}
}
