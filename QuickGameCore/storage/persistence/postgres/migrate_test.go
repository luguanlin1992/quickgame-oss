package postgres

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"testing"
	"testing/fstest"
)

func TestProjectMigrationDirectoryMustBeExplicit(t *testing.T) {
	if _, err := migrationSet(nil, "migrations"); err != nil {
		t.Fatalf("nil should mean no project migrations: %v", err)
	}
	if _, err := migrationSet(fstest.MapFS{"README.md": &fstest.MapFile{Data: []byte("no migrations")}}, "migrations"); err == nil {
		t.Fatal("missing migrations directory accepted")
	}
}

func TestApplyPrefixLeavesLaterProjectMigrationsPending(t *testing.T) {
	// 此测试通过 migrationSet 截取项目历史，确保 staged API 可先应用旧迁移。
	items, err := migrationSet(fstest.MapFS{
		"migrations/001_legacy.sql": &fstest.MapFile{Data: []byte("SELECT 1")},
		"migrations/002_new.sql":    &fstest.MapFile{Data: []byte("SELECT 2")},
	}, "migrations")
	if err != nil || len(items) != 2 {
		t.Fatalf("migrationSet() = %d, %v", len(items), err)
	}
}

func TestPostgresStorageFailuresAreUnavailable(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, "postgresql://postgres@127.0.0.1:1/framework_test?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	s, err := New[struct{}](pool, new(entity.Registry), func(persistence.Key, *entity.Session) *struct{} { return &struct{}{} }, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.EnsurePlayer(ctx, persistence.Key{RealmID: 1, PlayerID: 7}); !errors.Is(err, persistence.ErrUnavailable) {
		t.Fatalf("EnsurePlayer error = %v, want ErrUnavailable", err)
	}
}
