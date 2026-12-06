package postgres

import (
	"context"
	"errors"
	"example.local/demo/internal/game/state"
	"example.local/demo/models"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"testing"
)

func TestDeferredReadYourWrites(t *testing.T) {
	legacy, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	if err := legacy.InitPlayer(ctx, key, 100); err != nil {
		t.Fatal(err)
	}
	s, err := NewWriteback(pool, nil, CacheLimits{})
	if err != nil {
		t.Fatal(err)
	}
	var held *models.Profile
	_, err = s.ExecuteWithPolicy(ctx, key, operation("buy"), persistence.Deferred, func(p *state.Player) ([]byte, error) {
		if err := p.Assets.Spend(10); err != nil {
			return nil, err
		}
		held = mustProfile(t, p)
		held.Nickname = "new"
		return []byte("ok"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	held.Nickname = "leaked"
	var coins int64
	if err := pool.QueryRow(ctx, "SELECT coins FROM game_players WHERE player_id='42'").Scan(&coins); err != nil || coins != 100 {
		t.Fatal(coins, err)
	}
	read := operation("read")
	read.ReadOnly = true
	for range 2 {
		_, err = s.Execute(ctx, key, read, func(p *state.Player) ([]byte, error) {
			if p.Assets.Balance() != 90 || mustProfile(t, p).Nickname != "new" {
				t.Fatal("stale or leaked state")
			}
			mustProfile(t, p).Nickname = "readonly"
			return nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = s.ExecuteWithPolicy(ctx, key, operation("buy"), persistence.Deferred, func(*state.Player) ([]byte, error) { t.Error("duplicate ran"); return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Flush(ctx, key, ownership.Token{}); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(ctx, "SELECT coins FROM game_players WHERE player_id='42'").Scan(&coins); err != nil || coins != 90 {
		t.Fatal(coins, err)
	}
	if err = s.Evict(key, ownership.Token{}); err != nil {
		t.Fatal(err)
	}
	_, err = s.Execute(ctx, key, operation("buy"), func(*state.Player) ([]byte, error) { t.Error("persisted duplicate ran"); return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
}
func TestFailedWorkingCopyDoesNotLeak(t *testing.T) {
	legacy, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	legacy.InitPlayer(ctx, key, 100)
	s, _ := NewWriteback(pool, nil, CacheLimits{})
	_, err := s.ExecuteWithPolicy(ctx, key, operation("failed"), persistence.Deferred, func(p *state.Player) ([]byte, error) {
		p.Assets.Spend(20)
		mustProfile(t, p).Nickname = "bad"
		return nil, errors.New("abort")
	})
	if err == nil {
		t.Fatal("expected error")
	}
	read := operation("read")
	read.ReadOnly = true
	_, err = s.Execute(ctx, key, read, func(p *state.Player) ([]byte, error) {
		if p.Assets.Balance() != 100 || mustProfile(t, p).Nickname == "bad" {
			t.Fatal("failed changes survived")
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
func TestDurableIncludesPreviousDeferred(t *testing.T) {
	legacy, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	legacy.InitPlayer(ctx, key, 100)
	s, _ := NewWriteback(pool, nil, CacheLimits{})
	_, err := s.ExecuteWithPolicy(ctx, key, operation("deferred"), persistence.Deferred, func(p *state.Player) ([]byte, error) { return nil, p.Assets.Spend(10) })
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Execute(ctx, key, operation("durable"), func(p *state.Player) ([]byte, error) { return nil, p.Assets.AddCoins(50) })
	if err != nil {
		t.Fatal(err)
	}
	var coins int64
	var n int
	pool.QueryRow(ctx, "SELECT coins FROM game_players WHERE player_id='42'").Scan(&coins)
	pool.QueryRow(ctx, "SELECT count(*) FROM game_operations").Scan(&n)
	if coins != 140 || n != 2 {
		t.Fatal(coins, n)
	}
}
func TestWritebackCommitUnknownResolution(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(map[bool]string{false: "committed", true: "aborted"}[abort], func(t *testing.T) {
			legacy, pool := fixture(t)
			ctx := context.Background()
			key := persistence.Key{RealmID: 1, PlayerID: 42}
			legacy.InitPlayer(ctx, key, 100)
			s, _ := NewWriteback(ambiguousDatabase{Pool: pool, abort: abort}, nil, CacheLimits{})
			_, err := s.ExecuteWithPolicy(ctx, key, operation("before"), persistence.Deferred, func(p *state.Player) ([]byte, error) { return nil, p.Assets.Spend(10) })
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.Execute(ctx, key, operation("uncertain"), func(p *state.Player) ([]byte, error) { return nil, p.Assets.Spend(20) })
			if !errors.Is(err, persistence.ErrResultUnknown) {
				t.Fatal(err)
			}
			read := operation("read")
			read.ReadOnly = true
			_, err = s.Execute(ctx, key, read, func(p *state.Player) ([]byte, error) {
				want := int64(70)
				if abort {
					want = 90
				}
				if p.Assets.Balance() != want {
					t.Fatalf("got %d want %d", p.Assets.Balance(), want)
				}
				return nil, nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

var _ = entity.MaxBytes

func TestFlushOnlyChangedRecords(t *testing.T) {
	legacy, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	_, err := legacy.Execute(ctx, key, operation("seed"), func(p *state.Player) ([]byte, error) {
		mustProfile(t, p).Nickname = "initial"
		return nil, p.Assets.Add(1, 2, 100)
	})
	if err != nil {
		t.Fatal(err)
	}
	var before, after string
	pool.QueryRow(ctx, "SELECT xmin::text FROM player_profiles WHERE player_id='42'").Scan(&before)
	s, _ := NewWriteback(pool, nil, CacheLimits{})
	read := operation("read")
	read.ReadOnly = true
	_, err = s.Execute(ctx, key, read, func(p *state.Player) ([]byte, error) { _ = mustProfile(t, p); return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.ExecuteWithPolicy(ctx, key, operation("add"), persistence.Deferred, func(p *state.Player) ([]byte, error) { return nil, p.Assets.AddCoins(5) })
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Flush(ctx, key, ownership.Token{}); err != nil {
		t.Fatal(err)
	}
	pool.QueryRow(ctx, "SELECT xmin::text FROM player_profiles WHERE player_id='42'").Scan(&after)
	if before != after {
		t.Fatal("unchanged loaded entity rewritten", before, after)
	}
}

func TestWritebackPendingLimitsAndFailureRetry(t *testing.T) {
	legacy, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	if err := legacy.InitPlayer(ctx, key, 100); err != nil {
		t.Fatal(err)
	}
	s, _ := NewWriteback(pool, nil, CacheLimits{MaxPending: 1})
	run := func(p *state.Player) ([]byte, error) { return nil, p.Assets.Spend(10) }
	if _, err := s.ExecuteWithPolicy(ctx, key, operation("one"), persistence.Deferred, run); err != nil {
		t.Fatal(err)
	}
	// 拒绝保存幂等记录，确认部分 SQL 更新随事务一起回滚。
	if _, err := pool.Exec(ctx, `ALTER TABLE game_operations ADD CONSTRAINT reject_writeback CHECK (operation_id <> 'one')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExecuteWithPolicy(ctx, key, operation("two"), persistence.Deferred, run); err == nil {
		t.Fatal("capacity failure ignored")
	}
	var coins int64
	pool.QueryRow(ctx, "SELECT coins FROM game_players WHERE player_id='42'").Scan(&coins)
	if coins != 100 {
		t.Fatal("partial save", coins)
	}
	read := operation("read")
	read.ReadOnly = true
	if _, err := s.Execute(ctx, key, read, func(p *state.Player) ([]byte, error) {
		if p.Assets.Balance() != 90 {
			t.Fatal("lost pending state")
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE game_operations DROP CONSTRAINT reject_writeback`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExecuteWithPolicy(ctx, key, operation("two"), persistence.Deferred, run); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(ctx, key, ownership.Token{}); err != nil {
		t.Fatal(err)
	}
	pool.QueryRow(ctx, "SELECT coins FROM game_players WHERE player_id='42'").Scan(&coins)
	if coins != 80 {
		t.Fatal(coins)
	}
}
func TestWritebackTakeoverAndCrash(t *testing.T) {
	legacy, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	legacy.InitPlayer(ctx, key, 100)
	coord, _ := NewCoordinator(pool)
	old, err := coord.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := NewWriteback(pool, nil, CacheLimits{})
	op := operation("lost-on-takeover")
	op.Owner = old
	if _, err = s.ExecuteWithPolicy(ctx, key, op, persistence.Deferred, func(p *state.Player) ([]byte, error) { return nil, p.Assets.Spend(10) }); err != nil {
		t.Fatal(err)
	}
	next, err := coord.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Flush(ctx, key, old); !errors.Is(err, ownership.ErrLost) {
		t.Fatal(err)
	}
	fresh, _ := NewWriteback(pool, nil, CacheLimits{})
	read := operation("read")
	read.Owner = next
	read.ReadOnly = true
	if _, err = fresh.Execute(ctx, key, read, func(p *state.Player) ([]byte, error) {
		if p.Assets.Balance() != 100 {
			t.Fatal("old cache overwrote new owner")
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
}
func TestWritebackPanicAndResponseLimit(t *testing.T) {
	legacy, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	legacy.InitPlayer(ctx, key, 100)
	s, _ := NewWriteback(pool, nil, CacheLimits{})
	if _, err := s.ExecuteWithPolicy(ctx, key, operation("before"), persistence.Deferred, func(p *state.Player) ([]byte, error) { return nil, p.Assets.Spend(10) }); err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("expected panic")
			}
		}()
		_, _ = s.ExecuteWithPolicy(ctx, key, operation("panic"), persistence.Deferred, func(p *state.Player) ([]byte, error) { p.Assets.Spend(20); panic("fail") })
	}()
	op := operation("large")
	op.MaxResponseBytes = 1
	if _, err := s.ExecuteWithPolicy(ctx, key, op, persistence.Deferred, func(p *state.Player) ([]byte, error) { p.Assets.Spend(20); return []byte("large"), nil }); !errors.Is(err, persistence.ErrResponseTooLarge) {
		t.Fatal(err)
	}
	if err := s.Flush(ctx, key, ownership.Token{}); err != nil {
		t.Fatal(err)
	}
	var coins int64
	pool.QueryRow(ctx, "SELECT coins FROM game_players WHERE player_id='42'").Scan(&coins)
	if coins != 90 {
		t.Fatal(coins)
	}
}

func TestWritebackByteBudgetRejectsPublication(t *testing.T) {
	legacy, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	if err := legacy.InitPlayer(ctx, key, 100); err != nil {
		t.Fatal(err)
	}
	s, err := NewWriteback(pool, nil, CacheLimits{MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	op := operation("oversized-cache")
	op.MaxResponseBytes = 4096
	_, err = s.ExecuteWithPolicy(ctx, key, op, persistence.Deferred, func(p *state.Player) ([]byte, error) {
		if err := p.Assets.Spend(10); err != nil {
			return nil, err
		}
		return make([]byte, 2048), nil
	})
	if !errors.Is(err, persistence.ErrCapacity) {
		t.Fatal("expected cache limit", err)
	}
	read := operation("read")
	read.ReadOnly = true
	_, err = s.Execute(ctx, key, read, func(p *state.Player) ([]byte, error) {
		if p.Assets.Balance() != 100 {
			t.Fatal("rejected write published")
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(ctx, key, ownership.Token{}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM game_operations").Scan(&count); err != nil || count != 0 {
		t.Fatal("rejected result saved", count, err)
	}
}
