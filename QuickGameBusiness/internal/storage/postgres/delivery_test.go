package postgres

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"io"
	"testing"
	"time"
)

func TestLookupAndAdmitFence(t *testing.T) {
	_, pool := fixture(t)
	ctx := context.Background()
	a, _ := NewCoordinator(pool)
	b, _ := NewCoordinator(pool)
	key := ownership.Key{RealmID: 1, PlayerID: 808}
	old, err := a.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Lookup(ctx, key)
	if err != nil || got != old {
		t.Fatal(got, err)
	}
	next, err := b.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	accepted, err := a.Admit(ctx, key, old, func() error { called = true; return nil })
	if accepted || !errors.Is(err, ownership.ErrLost) || called {
		t.Fatal(accepted, err, called)
	}
	accepted, err = b.Admit(ctx, key, next, func() error { called = true; return nil })
	if !accepted || err != nil || !called {
		t.Fatal(accepted, err, called)
	}
	if _, err = pool.Exec(ctx, "UPDATE game_players SET lease_until=clock_timestamp()-interval '1 second' WHERE realm_id=1 AND player_id='808'"); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Lookup(ctx, key); !errors.Is(err, ownership.ErrLost) {
		t.Fatal(err)
	}
}
func TestAdmitSerializesTakeover(t *testing.T) {
	_, pool := fixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a, _ := NewCoordinator(pool)
	b, _ := NewCoordinator(pool)
	key := ownership.Key{RealmID: 1, PlayerID: 809}
	token, err := a.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_, err := a.Admit(ctx, key, token, func() error { close(entered); <-release; return nil })
		done <- err
	}()
	<-entered
	claimed := make(chan error, 1)
	go func() { _, err := b.Claim(ctx, key); claimed <- err }()
	// 锁持有期间接管不能完成；释放后必须能继续。
	select {
	case err := <-claimed:
		t.Fatalf("takeover passed held lock: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-claimed; err != nil {
		t.Fatal(err)
	}
}

// 清理连接失败不能抹掉入队事实，否则调用方可能错误重试。
type rollbackFailureDB struct{ Database }

func (d rollbackFailureDB) BeginTx(ctx context.Context, o pgx.TxOptions) (pgx.Tx, error) {
	tx, err := d.Database.BeginTx(ctx, o)
	if err != nil {
		return nil, err
	}
	return rollbackFailureTx{tx}, nil
}

type rollbackFailureTx struct{ pgx.Tx }

func (tx rollbackFailureTx) Rollback(ctx context.Context) error {
	_ = tx.Tx.Rollback(ctx)
	return io.ErrUnexpectedEOF
}
func TestAdmitPreservesAcceptedOnCleanupError(t *testing.T) {
	_, pool := fixture(t)
	ctx := context.Background()
	c, _ := NewCoordinator(rollbackFailureDB{pool})
	key := ownership.Key{RealmID: 1, PlayerID: 812}
	token, err := c.Claim(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := c.Admit(ctx, key, token, func() error { return nil })
	if !accepted || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(accepted, err)
	}
}
