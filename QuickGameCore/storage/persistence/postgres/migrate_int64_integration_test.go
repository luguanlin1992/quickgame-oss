package postgres

import (
	"context"
	"fmt"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMigrateLegacyPlayerIDPreservesRowsAndForeignKeys(t *testing.T) {
	dsn := os.Getenv("GAME_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("GAME_POSTGRES_TEST_DSN is not configured")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("int64_%x", time.Now().UnixNano())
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

	fw, err := frameworkSet()
	if err != nil {
		t.Fatal(err)
	}
	project := fstest.MapFS{"migrations/001_legacy.sql": &fstest.MapFile{Data: []byte(`CREATE TABLE legacy_records (
    realm_id bigint NOT NULL,
    player_id text NOT NULL,
    label text NOT NULL,
    PRIMARY KEY (realm_id, player_id),
    FOREIGN KEY (realm_id, player_id) REFERENCES game_players(realm_id, player_id)
)`)}}
	pr, err := migrationSet(project, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `CREATE TABLE game_framework_schema_version (version integer PRIMARY KEY, checksum text NOT NULL);
CREATE TABLE game_project_schema_version (version integer PRIMARY KEY, checksum text NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, fw[0].sql); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO game_framework_schema_version VALUES (1, $1)`, fw[0].checksum); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, pr[0].sql); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO game_project_schema_version VALUES (1, $1)`, pr[0].checksum); err != nil {
		t.Fatal(err)
	}
	maxID := fmt.Sprint(int64(^uint64(0) >> 1))
	for _, id := range []string{maxID, "42"} {
		if _, err = pool.Exec(ctx, `INSERT INTO game_players(realm_id, player_id) VALUES(1, $1)`, id); err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(ctx, `INSERT INTO legacy_records VALUES(1, $1, 'preserved')`, id); err != nil {
			t.Fatal(err)
		}
	}

	if err = MigrateWithOptions(ctx, pool, project, MigrateOptions{LegacyProjectVersion: 1}); err != nil {
		t.Fatal(err)
	}
	var maxStored int64
	if err = pool.QueryRow(ctx, `SELECT player_id FROM legacy_records WHERE label='preserved' ORDER BY player_id DESC LIMIT 1`).Scan(&maxStored); err != nil || maxStored != int64(^uint64(0)>>1) {
		t.Fatalf("legacy max signed ID = %d, %v", maxStored, err)
	}
	var idType, childType string
	if err = pool.QueryRow(ctx, `SELECT pg_typeof(p.player_id)::text, pg_typeof(l.player_id)::text FROM game_players p JOIN legacy_records l USING (realm_id, player_id) LIMIT 1`).Scan(&idType, &childType); err != nil || idType != "bigint" || childType != "bigint" {
		t.Fatalf("converted types = %s/%s, %v", idType, childType, err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO game_players(realm_id, player_id) VALUES(1, -9);
INSERT INTO legacy_records VALUES(1, -9, 'negative')`); err != nil {
		t.Fatalf("negative signed ID was rejected or FK was lost: %v", err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO legacy_records VALUES(1, -10, 'orphan')`); err == nil {
		t.Fatal("legacy player foreign key was not restored")
	}
	if err = CheckVersion(ctx, pool, project); err != nil {
		t.Fatal(err)
	}
	if err = MigrateWithOptions(ctx, pool, project, MigrateOptions{LegacyProjectVersion: 1}); err != nil {
		t.Fatalf("repeated staged migration: %v", err)
	}
}
