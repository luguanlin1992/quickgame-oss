package postgres

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
)

type record struct {
	Name string `json:"name"`
}
type gameState struct{ Session *entity.Session }

func TestPostgresWriteback(t *testing.T) {
	dsn := os.Getenv("GAME_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("GAME_POSTGRES_TEST_DSN is not configured")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := strings.ToLower("test_writeback_" + t.Name())
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	adminCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := pgxpool.NewWithConfig(ctx, adminCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if _, err = admin.Exec(ctx, `CREATE SCHEMA "`+schema+`"`); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, `DROP SCHEMA "`+schema+`" CASCADE`)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	registry := new(entity.Registry)
	if err = entity.Register[record](registry, entity.Schema{Table: "player_records", Fields: []entity.Field{{GoName: "Name", Column: "name", GoType: "string", Type: "text"}}}); err != nil {
		t.Fatal(err)
	}
	store, err := New[gameState](pool, registry, func(_ persistence.Key, session *entity.Session) *gameState { return &gameState{Session: session} }, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	projectMigrations := fstest.MapFS{"migrations/001_records.sql": &fstest.MapFile{Data: []byte(`CREATE TABLE player_records (
    realm_id bigint NOT NULL,
    player_id bigint NOT NULL,
    name text NOT NULL,
    PRIMARY KEY(realm_id,player_id),
    FOREIGN KEY(realm_id,player_id) REFERENCES game_players(realm_id,player_id)
)`)}}
	if _, err = pool.Exec(ctx, `CREATE TABLE game_players(realm_id bigint); CREATE TABLE game_operations(operation_id text)`); err != nil {
		t.Fatal(err)
	}
	if err = Migrate(ctx, pool, nil); err == nil {
		t.Fatal("migration accepted incompatible pre-created core tables")
	}
	var tracked bool
	if err = pool.QueryRow(ctx, `SELECT to_regclass('game_framework_schema_version') IS NOT NULL`).Scan(&tracked); err != nil || tracked {
		t.Fatalf("failed migration retained tracking table: %v tracked=%v", err, tracked)
	}
	if _, err = pool.Exec(ctx, `DROP TABLE game_operations; DROP TABLE game_players`); err != nil {
		t.Fatal(err)
	}
	if err = Migrate(ctx, pool, projectMigrations); err != nil {
		t.Fatal(err)
	}
	if err = CheckVersion(ctx, pool, projectMigrations); err != nil {
		t.Fatal(err)
	}
	if err = store.EnsurePlayer(ctx, persistence.Key{RealmID: 1, PlayerID: 8}); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO player_records VALUES(1,'8','old')`); err != nil {
		t.Fatal(err)
	}
	key := persistence.Key{RealmID: 1, PlayerID: 8}
	token := ownership.Token{}
	// 空 protobuf 响应必须以 PostgreSQL empty bytea 持久化，而不是 SQL NULL。
	if _, err = store.ExecuteWithPolicy(ctx, key, persistence.Operation{Owner: token, Command: 20, ID: "empty_deferred", Digest: [32]byte{20}, MaxResponseBytes: 1}, persistence.Deferred, func(*gameState) ([]byte, error) {
		return nil, nil
	}); err != nil {
		t.Fatalf("deferred empty response: %v", err)
	}
	if err = store.Flush(ctx, key, token); err != nil {
		t.Fatalf("flush empty deferred response: %v", err)
	}
	var response []byte
	if err = pool.QueryRow(ctx, `SELECT response FROM game_operations WHERE realm_id=1 AND player_id='8' AND operation_id='empty_deferred'`).Scan(&response); err != nil || response == nil || len(response) != 0 {
		t.Fatalf("deferred response should be empty bytea: %#v %v", response, err)
	}
	if _, err = store.ExecuteWithPolicy(ctx, key, persistence.Operation{Owner: token, Command: 21, ID: "empty_durable", Digest: [32]byte{21}, MaxResponseBytes: 1}, persistence.Durable, func(*gameState) ([]byte, error) {
		return nil, nil
	}); err != nil {
		t.Fatalf("durable empty response: %v", err)
	}
	response = nil
	if err = pool.QueryRow(ctx, `SELECT response FROM game_operations WHERE realm_id=1 AND player_id='8' AND operation_id='empty_durable'`).Scan(&response); err != nil || response == nil || len(response) != 0 {
		t.Fatalf("durable response should be empty bytea: %#v %v", response, err)
	}
	write := func(id string, cmd uint32, digest byte, policy persistence.Durability, name string, fail bool) error {
		_, e := store.ExecuteWithPolicy(ctx, key, persistence.Operation{Owner: token, Command: cmd, ID: id, Digest: [32]byte{digest}, MaxResponseBytes: 64}, policy, func(s *gameState) ([]byte, error) {
			p, e := entity.Get[record](s.Session)
			if e != nil {
				return nil, e
			}
			p.Name = name
			if fail {
				return nil, errors.New("handler rejected")
			}
			return []byte(name), nil
		})
		return e
	}
	flushKey := persistence.Key{RealmID: 1, PlayerID: 9}
	var stored string
	if err = store.EnsurePlayer(ctx, flushKey); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO player_records VALUES(1,'9','before flush')`); err != nil {
		t.Fatal(err)
	}
	_, err = store.ExecuteWithPolicy(ctx, flushKey, persistence.Operation{Owner: token, Command: 6, ID: "flush_retry", Digest: [32]byte{6}, MaxResponseBytes: 32}, persistence.Deferred, func(s *gameState) ([]byte, error) {
		p, e := entity.Get[record](s.Session)
		if e != nil {
			return nil, e
		}
		p.Name = "after retry"
		return []byte("ok"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `ALTER TABLE game_operations ADD CONSTRAINT reject_flush CHECK(operation_id <> 'flush_retry')`); err != nil {
		t.Fatal(err)
	}
	if err = store.Flush(ctx, flushKey, token); !errors.Is(err, persistence.ErrUnavailable) {
		t.Fatalf("failed flush: %v", err)
	}
	if _, err = pool.Exec(ctx, `ALTER TABLE game_operations DROP CONSTRAINT reject_flush`); err != nil {
		t.Fatal(err)
	}
	if err = store.Flush(ctx, flushKey, token); err != nil {
		t.Fatalf("flush retry: %v", err)
	}
	if err = pool.QueryRow(ctx, `SELECT name FROM player_records WHERE player_id='9'`).Scan(&stored); err != nil || stored != "after retry" {
		t.Fatalf("flush retry lost entity: %q %v", stored, err)
	}
	if err = write("deferred", 1, 1, persistence.Deferred, "first", false); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(ctx, `SELECT name FROM player_records WHERE realm_id=1 AND player_id='8'`).Scan(&stored); err != nil || stored != "old" {
		t.Fatalf("deferred write reached database: %q %v", stored, err)
	}
	if err = write("failed", 2, 2, persistence.Deferred, "rejected", true); err == nil {
		t.Fatal("failed handler succeeded")
	}
	read := func(mutate bool) (string, error) {
		body, e := store.Execute(ctx, key, persistence.Operation{Owner: token, Command: 9, ReadOnly: true, MaxResponseBytes: 64}, func(s *gameState) ([]byte, error) {
			p, e := entity.Get[record](s.Session)
			if e != nil {
				return nil, e
			}
			name := p.Name
			if mutate {
				p.Name = "read-only mutation"
			}
			return []byte(name), nil
		})
		return string(body), e
	}
	if got, e := read(true); e != nil || got != "first" {
		t.Fatalf("read-only overlay: %q %v", got, e)
	}
	if got, e := read(false); e != nil || got != "first" {
		t.Fatalf("read-only mutation published: %q %v", got, e)
	}
	if _, err = pool.Exec(ctx, `ALTER TABLE game_operations ADD CONSTRAINT reject_config CHECK(config_version <> 'reject')`); err != nil {
		t.Fatal(err)
	}
	_, err = store.ExecuteWithPolicy(ctx, key, persistence.Operation{Owner: token, Command: 8, ID: "db-reject", Digest: [32]byte{8}, ConfigVersion: "reject", MaxResponseBytes: 64}, persistence.Durable, func(s *gameState) ([]byte, error) {
		p, e := entity.Get[record](s.Session)
		if e != nil {
			return nil, e
		}
		p.Name = "not published"
		return []byte("ok"), nil
	})
	if err == nil {
		t.Fatal("expected database constraint error")
	}
	if _, err = pool.Exec(ctx, `ALTER TABLE game_operations DROP CONSTRAINT reject_config`); err != nil {
		t.Fatal(err)
	}
	if got, e := read(false); e != nil || got != "first" {
		t.Fatalf("failed commit published candidate: %q %v", got, e)
	}
	if err = write("sync", 3, 3, persistence.Durable, "second", false); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(ctx, `SELECT name FROM player_records WHERE realm_id=1 AND player_id='8'`).Scan(&stored); err != nil || stored != "second" {
		t.Fatalf("co-committed entity: %q %v", stored, err)
	}
	var count int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM game_operations WHERE realm_id=1 AND player_id='8'`).Scan(&count); err != nil || count != 4 {
		t.Fatalf("operation rows: %d %v", count, err)
	}
	if err = write("sync", 3, 3, persistence.Durable, "ignored", false); err != nil {
		t.Fatalf("same id replay: %v", err)
	}
	if err = write("sync", 3, 4, persistence.Durable, "conflict", false); !errors.Is(err, persistence.ErrConflict) {
		t.Fatalf("different digest: %v", err)
	}
	store.commitAck = func() error { return errors.New("commit acknowledgement lost") }
	if err = write("uncertain", 4, 4, persistence.Durable, "third", false); !errors.Is(err, persistence.ErrResultUnknown) {
		t.Fatalf("unknown commit result: %v", err)
	}
	store.commitAck = nil
	if err = write("uncertain", 4, 4, persistence.Durable, "ignored", false); err != nil {
		t.Fatalf("confirm and replay unknown commit: %v", err)
	}
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM game_operations WHERE realm_id=1 AND player_id='8'`).Scan(&count); err != nil || count != 5 {
		t.Fatalf("unknown commit duplicated operation: %d %v", count, err)
	}
	evictKey := persistence.Key{RealmID: 1, PlayerID: 10}
	if err = store.EnsurePlayer(ctx, evictKey); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO player_records VALUES(1,'10','before')`); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	resume := make(chan struct{})
	executed := make(chan error, 1)
	go func() {
		_, e := store.ExecuteWithPolicy(ctx, evictKey, persistence.Operation{Owner: token, Command: 7, ID: "active", Digest: [32]byte{7}, MaxResponseBytes: 8}, persistence.Deferred, func(s *gameState) ([]byte, error) {
			close(started)
			<-resume
			p, e := entity.Get[record](s.Session)
			if e != nil {
				return nil, e
			}
			p.Name = "after"
			return []byte("ok"), nil
		})
		executed <- e
	}()
	<-started
	if err = store.Evict(evictKey, token); err == nil {
		t.Fatal("active PostgreSQL cache was evicted")
	}
	close(resume)
	if err = <-executed; err != nil {
		t.Fatal(err)
	}
	if err = store.Flush(ctx, evictKey, token); err != nil {
		t.Fatal(err)
	}
	if err = store.Evict(evictKey, token); err != nil {
		t.Fatal(err)
	}
	got, err := store.Execute(ctx, evictKey, persistence.Operation{Owner: token, Command: 9, ReadOnly: true, MaxResponseBytes: 16}, func(s *gameState) ([]byte, error) {
		p, e := entity.Get[record](s.Session)
		if e != nil {
			return nil, e
		}
		return []byte(p.Name), nil
	})
	if err != nil || string(got) != "after" {
		t.Fatalf("active PostgreSQL write lost after eviction: %q %v", got, err)
	}
	pool.Close()
	if err = write("unavailable", 5, 5, persistence.Durable, "fourth", false); !errors.Is(err, persistence.ErrUnavailable) {
		t.Fatalf("replay query storage failure: %v", err)
	}
}
