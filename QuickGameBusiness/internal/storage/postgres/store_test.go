package postgres

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T) (*Store, *pgxpool.Pool) {
	t.Helper()
	pool := isolatedTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal("migration not idempotent", err)
	}
	return New(pool), pool
}

// legacyTestPool 从空 schema 应用历史迁移，确保实际表结构和版本记录一致。
func legacyTestPool(t *testing.T, version int) *pgxpool.Pool {
	t.Helper()
	pool := isolatedTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, "CREATE TABLE game_schema_version (version integer PRIMARY KEY, checksum text NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	for v := 1; v <= version; v++ {
		sql, checksum := migration(v)
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("历史迁移 %d 失败: %v", v, err)
		}
		if _, err := pool.Exec(ctx, "INSERT INTO game_schema_version(version, checksum) VALUES ($1, $2)", v, checksum); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

func isolatedTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	databaseURL := os.Getenv("GAME_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set GAME_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, strings.TrimSpace(databaseURL))
	if err != nil {
		t.Fatal("test pool configuration failed")
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("game_test_%x", random)
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{name}.Sanitize()); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(strings.TrimSpace(databaseURL))
	if err != nil {
		t.Fatal("test config failed")
	}
	config.ConnConfig.RuntimeParams["search_path"] = name
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{name}.Sanitize()+" CASCADE")
		if err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	return pool
}

type ambiguousDatabase struct {
	*pgxpool.Pool
	abort bool
}

func (d ambiguousDatabase) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	tx, err := d.Pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return ambiguousTransaction{tx, d.abort}, nil
}

type ambiguousTransaction struct {
	pgx.Tx
	abort bool
}

func (tx ambiguousTransaction) Commit(ctx context.Context) error {
	if tx.abort {
		if err := tx.Tx.Rollback(ctx); err != nil {
			return err
		}
		return io.ErrUnexpectedEOF
	}
	if err := tx.Tx.Commit(ctx); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func TestUnknownCommitResolvesByOperationRecord(t *testing.T) {
	s, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	if err := s.InitPlayer(ctx, key, 100); err != nil {
		t.Fatal(err)
	}
	op := operation("unknown")
	ambiguous := New(ambiguousDatabase{Pool: pool})
	_, err := ambiguous.Execute(ctx, key, op, func(p *state.Player) ([]byte, error) {
		if err := p.Assets.Spend(10); err != nil {
			return nil, err
		}
		return []byte("committed"), nil
	})
	if !errors.Is(err, persistence.ErrResultUnknown) {
		t.Fatal(err)
	}
	body, err := s.Execute(ctx, key, op, func(*state.Player) ([]byte, error) { t.Error("committed request executed twice"); return nil, nil })
	if err != nil || string(body) != "committed" {
		t.Fatalf("%s %v", body, err)
	}
	_, err = s.Execute(ctx, key, persistence.Operation{ReadOnly: true, Command: gamev1.CommandAssetsGet, MaxResponseBytes: 1024}, func(p *state.Player) ([]byte, error) {
		if p.Assets.Balance() != 90 {
			t.Fatal("duplicate debit")
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
func TestUnknownUncommittedTransactionCanRetry(t *testing.T) {
	s, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	if err := s.InitPlayer(ctx, key, 100); err != nil {
		t.Fatal(err)
	}
	var executions int
	run := func(p *state.Player) ([]byte, error) {
		executions++
		if err := p.Assets.Spend(10); err != nil {
			return nil, err
		}
		return []byte("bought"), nil
	}
	op := operation("retry-uncommitted")
	_, err := New(ambiguousDatabase{Pool: pool, abort: true}).Execute(ctx, key, op, run)
	if !errors.Is(err, persistence.ErrResultUnknown) {
		t.Fatal(err)
	}
	for range 2 {
		body, err := s.Execute(ctx, key, op, run)
		if err != nil || string(body) != "bought" {
			t.Fatalf("retry: %s %v", body, err)
		}
	}
	if executions != 2 {
		t.Fatalf("executions: %d", executions)
	}
	_, err = s.Execute(ctx, key, persistence.Operation{ReadOnly: true, Command: gamev1.CommandAssetsGet, MaxResponseBytes: 1024}, func(p *state.Player) ([]byte, error) {
		if p.Assets.Balance() != 90 {
			t.Fatal("unexpected debit")
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMigrationRejectsChangedChecksum(t *testing.T) {
	_, pool := fixture(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "UPDATE game_schema_version SET checksum='changed'"); err != nil {
		t.Fatal(err)
	}
	if CheckVersion(ctx, pool) == nil {
		t.Fatal("changed migration accepted")
	}
	if Migrate(ctx, pool) == nil {
		t.Fatal("changed migration overwritten")
	}
}
func operation(id string) persistence.Operation {
	return persistence.Operation{Command: gamev1.CommandShopBuy, ID: id, Digest: sha256.Sum256([]byte(id)), MaxResponseBytes: 1024, ConfigVersion: "test"}
}
func TestTransactionReplayRollbackAndConcurrentDuplicate(t *testing.T) {
	s, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 9223372036854775807}
	if err := s.InitPlayer(ctx, key, 1000); err != nil {
		t.Fatal(err)
	}
	var executed atomic.Int32
	buy := func(p *state.Player) ([]byte, error) {
		executed.Add(1)
		if err := p.Assets.Spend(10); err != nil {
			return nil, err
		}
		if err := p.Assets.Add(1, 1, 99); err != nil {
			return nil, err
		}
		return []byte("saved-result"), nil
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			body, err := s.Execute(ctx, key, operation("same"), buy)
			if err != nil || string(body) != "saved-result" {
				t.Errorf("%s %v", body, err)
			}
		})
	}
	wg.Wait()
	if executed.Load() != 1 {
		t.Fatalf("executed %d times", executed.Load())
	}
	conflict := operation("same")
	conflict.Digest = sha256.Sum256([]byte("other"))
	if _, err := s.Execute(ctx, key, conflict, buy); !errors.Is(err, persistence.ErrConflict) {
		t.Fatal(err)
	}
	wantErr := errors.New("after spending")
	if _, err := s.Execute(ctx, key, operation("failed"), func(p *state.Player) ([]byte, error) { _ = p.Assets.Spend(100); return nil, wantErr }); !errors.Is(err, wantErr) {
		t.Fatal(err)
	}
	if _, err := s.Execute(ctx, key, operation("large"), func(p *state.Player) ([]byte, error) { _ = p.Assets.Spend(100); return make([]byte, 1025), nil }); !errors.Is(err, persistence.ErrResponseTooLarge) {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic swallowed")
			}
		}()
		_, _ = s.Execute(ctx, key, operation("panic"), func(p *state.Player) ([]byte, error) { _ = p.Assets.Spend(100); panic("boom") })
	}()
	// 新 Store/连接池模拟进程无缓存重建；持久结果必须仍存在。
	other, err := pgxpool.NewWithConfig(ctx, pool.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	reopened := New(other)
	if _, err := reopened.Execute(ctx, key, operation("same"), buy); err != nil {
		t.Fatal(err)
	}
	if executed.Load() != 1 {
		t.Fatal("replay after reconnect executed business")
	}
	_, err = reopened.Execute(ctx, key, persistence.Operation{ReadOnly: true, Command: gamev1.CommandAssetsGet, MaxResponseBytes: 1024}, func(p *state.Player) ([]byte, error) {
		if p.Assets.Balance() != 990 || p.Assets.Count(1) != 1 {
			t.Errorf("partial writes survived: %d/%d", p.Assets.Balance(), p.Assets.Count(1))
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
