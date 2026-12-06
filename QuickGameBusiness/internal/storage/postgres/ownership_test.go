package postgres

import (
	"context"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"fmt"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"os"
	"testing"
	"time"
)

func TestOwnerTakeoverFencesOldWriterAndRelease(t *testing.T) {
	s, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 8}
	a, _ := NewCoordinator(pool)
	b, _ := NewCoordinator(pool)
	old, err := a.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	current, err := b.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if old.NodeID == current.NodeID || current.Epoch <= old.Epoch {
		t.Fatal("invalid epoch", old, current)
	}
	run := func(*state.Player) ([]byte, error) { t.Error("stale business ran"); return nil, nil }
	for _, token := range []ownership.Token{old, {}} {
		op := operation("old")
		op.Owner = token
		if _, err := s.Execute(ctx, key, op, run); !errors.Is(err, ownership.ErrLost) {
			t.Fatal("stale token accepted", err)
		}
	}
	if err := a.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Guard(ctx, key, current, func() ([]byte, error) { return []byte("ok"), nil }); err != nil {
		t.Fatal("old release cleared new owner", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE game_players SET lease_until=clock_timestamp()-interval '1 second' WHERE player_id='8'"); err != nil {
		t.Fatal(err)
	}
	if err := b.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Guard(ctx, key, current, func() ([]byte, error) { t.Error("expired owner ran"); return nil, nil }); !errors.Is(err, ownership.ErrLost) {
		t.Fatal("expired lease revived", err)
	}
	next, err := b.Claim(ctx, key)
	if err != nil || next.Epoch <= current.Epoch {
		t.Fatal(next, err)
	}
}

func TestTakeoverWaitsForAuthoritativeTransaction(t *testing.T) {
	s, pool := fixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	key := persistence.Key{RealmID: 1, PlayerID: 9}
	a, _ := NewCoordinator(pool)
	b, _ := NewCoordinator(pool)
	token, err := a.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	unblock := make(chan struct{})
	done := make(chan error, 1)
	op := operation("locked")
	op.Owner = token
	go func() {
		_, err := s.Execute(ctx, key, op, func(p *state.Player) ([]byte, error) {
			close(entered)
			select {
			case <-unblock:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			mustProfile(t, p).Nickname = "before takeover"
			return []byte("saved"), nil
		})
		done <- err
	}()
	<-entered
	claimed := make(chan ownership.Token, 1)
	claimErr := make(chan error, 1)
	go func() { v, err := b.Claim(ctx, key); claimed <- v; claimErr <- err }()
	select {
	case <-claimed:
		t.Fatal("takeover bypassed row lock")
	case <-time.After(80 * time.Millisecond):
	}
	close(unblock)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	next := <-claimed
	if err := <-claimErr; err != nil {
		t.Fatal(err)
	}
	read := persistence.Operation{Command: gamev1.CommandProfileGet, ReadOnly: true, MaxResponseBytes: 1024, Owner: next}
	_, err = s.Execute(ctx, key, read, func(p *state.Player) ([]byte, error) {
		if mustProfile(t, p).Nickname != "before takeover" {
			t.Fatal("lost committed model")
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLeaseExpiryDuringHandlerRollsBack(t *testing.T) {
	s, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 10}
	if err := s.InitPlayer(ctx, key, 100); err != nil {
		t.Fatal(err)
	}
	a, _ := NewCoordinator(pool)
	token, err := a.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, "UPDATE game_players SET lease_until=clock_timestamp()+interval '200 milliseconds' WHERE player_id='10'")
	if err != nil {
		t.Fatal(err)
	}
	op := operation("expire")
	op.Owner = token
	_, err = s.Execute(ctx, key, op, func(p *state.Player) ([]byte, error) {
		_ = p.Assets.Spend(10)
		time.Sleep(250 * time.Millisecond)
		return nil, nil
	})
	if !errors.Is(err, ownership.ErrLost) {
		t.Fatal("expired transaction committed", err)
	}
	var balance int64
	if err := pool.QueryRow(ctx, "SELECT coins FROM game_players WHERE player_id='10'").Scan(&balance); err != nil || balance != 100 {
		t.Fatal(balance, err)
	}
}

func TestActiveRequestsRenewEvenWhenBackgroundSkipsBusyPlayer(t *testing.T) {
	_, pool := fixture(t)
	ctx := context.Background()
	key := ownership.Key{RealmID: 1, PlayerID: 11}
	c, _ := NewCoordinator(pool)
	token, err := c.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		// 用数据库时间缩短租约，模拟下一个心跳到来前的租期尾部。
		if _, err := pool.Exec(ctx, "UPDATE game_players SET lease_until=clock_timestamp()+interval '1 second' WHERE player_id='11'"); err != nil {
			t.Fatal(err)
		}
		if err := c.Touch(ctx, key, token); err != nil {
			t.Fatal(err)
		}
		_, err := c.Guard(ctx, key, token, func() ([]byte, error) {
			// Guard 持锁时后台心跳跳过该行，仍应由请求级续租维持租期。
			if err := c.Renew(ctx); err != nil {
				return nil, err
			}
			return nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var seconds float64
		if err := pool.QueryRow(ctx, "SELECT extract(epoch FROM lease_until-clock_timestamp())::float8 FROM game_players WHERE player_id='11'").Scan(&seconds); err != nil {
			t.Fatal(err)
		}
		if seconds < 20 {
			t.Fatalf("busy player not renewed: %.1f", seconds)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE game_players SET lease_until=clock_timestamp()-interval '1 second' WHERE player_id='11'"); err != nil {
		t.Fatal(err)
	}
	if err := c.Touch(ctx, key, token); !errors.Is(err, ownership.ErrLost) {
		t.Fatal("touch revived expired lease", err)
	}
}

func TestReleasePlayerFencesOldEpoch(t *testing.T) {
	_, db := fixture(t)
	ctx := context.Background()
	key := ownership.Key{RealmID: 1, PlayerID: 802}
	a, _ := NewCoordinator(db)
	b, _ := NewCoordinator(db)
	old, err := a.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	next, err := a.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.ReleasePlayer(ctx, key, old); err != nil {
		t.Fatal(err)
	}
	if err = a.Touch(ctx, key, next); err != nil {
		t.Fatal("old release affected new epoch", err)
	}
	if err = b.ReleasePlayer(ctx, key, next); !errors.Is(err, ownership.ErrLost) {
		t.Fatal("foreign token", err)
	}
	for range 2 {
		if err = a.ReleasePlayer(ctx, key, next); err != nil {
			t.Fatal(err)
		}
	}
	if err = a.Renew(ctx); err != nil {
		t.Fatal(err)
	}
	if err = a.Touch(ctx, key, next); !errors.Is(err, ownership.ErrLost) {
		t.Fatal("released lease revived", err)
	}
}

func TestPoolMaxConnsValidation(t *testing.T) {
	if _, err := OpenWithMaxConns(context.Background(), "", 0); err == nil {
		t.Fatal("zero capacity accepted")
	}
}

func TestClaimUnknownReturnsCleanupToken(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(fmt.Sprint(abort), func(t *testing.T) {
			_, db := fixture(t)
			ctx := context.Background()
			key := ownership.Key{RealmID: 1, PlayerID: 803}
			c, _ := NewCoordinator(db)
			old, err := c.Claim(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			c.db = ambiguousDatabase{Pool: db, abort: abort}
			candidate, err := c.Claim(ctx, key)
			if !errors.Is(err, persistence.ErrResultUnknown) || candidate.Epoch != old.Epoch+1 {
				t.Fatal(candidate, err)
			}
			var actual int64
			if err = db.QueryRow(ctx, "SELECT owner_epoch FROM game_players WHERE realm_id=1 AND player_id='803'").Scan(&actual); err != nil {
				t.Fatal(err)
			}
			if (actual == old.Epoch) != abort {
				t.Fatal("incorrect injected commit", actual)
			}
			for _, token := range []ownership.Token{old, candidate} {
				if err = c.ReleasePlayer(ctx, key, token); err != nil {
					t.Fatal(err)
				}
			}
			if err = c.Renew(ctx); err != nil {
				t.Fatal(err)
			}
			var owner string
			if err = db.QueryRow(ctx, "SELECT owner_node FROM game_players WHERE realm_id=1 AND player_id='803'").Scan(&owner); err != nil || owner != "" {
				t.Fatal("orphan owner", err)
			}
		})
	}
}

func TestPoolMaxConnsConfigured(t *testing.T) {
	dsn := os.Getenv("GAME_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires GAME_TEST_DATABASE_URL")
	}
	p, err := OpenWithMaxConns(context.Background(), dsn, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.Config().MaxConns != 7 {
		t.Fatal("connection limit overwritten")
	}
}
