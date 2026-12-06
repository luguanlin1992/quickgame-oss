package postgres

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"io/fs"
	"regexp"
	"strconv"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// 自动发现前向迁移，新增实体无需手工更新中央列表。
var migrationNames, migrationListErr = discoverMigrations(migrationFiles)

func discoverMigrations(files fs.FS) ([]string, error) {
	entries, err := fs.ReadDir(files, "migrations")
	if err != nil {
		return nil, err
	}
	var names []string
	pattern := regexp.MustCompile(`^([0-9]{3})_[a-z0-9_]+\.sql$`)
	for _, entry := range entries {
		match := pattern.FindStringSubmatch(entry.Name())
		if entry.IsDir() || match == nil {
			return nil, fmt.Errorf("invalid migration filename %s", entry.Name())
		}
		version, _ := strconv.Atoi(match[1])
		if version != len(names)+1 {
			return nil, fmt.Errorf("non-contiguous migration %s", entry.Name())
		}
		names = append(names, entry.Name())
	}
	return names, nil
}

func migration(version int) (string, string) {
	raw, err := migrationFiles.ReadFile("migrations/" + migrationNames[version-1])
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(raw)
	return string(raw), hex.EncodeToString(sum[:])
}

// Migrate 校验所有已应用版本的校验和，并在单个事务中执行剩余前向迁移。
// 服务启动不会调用此函数。
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if migrationListErr != nil {
		return migrationListErr
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer rollback(tx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7246021001)"); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS game_schema_version (version integer PRIMARY KEY, checksum text NOT NULL)"); err != nil {
		return err
	}
	count, err := applied(ctx, tx)
	if err != nil {
		return err
	}
	for v := count + 1; v <= len(migrationNames); v++ {
		sql, digest := migration(v)
		if _, err = tx.Exec(ctx, sql); err != nil {
			return fmt.Errorf("migration %d: %w", v, err)
		}
		if _, err = tx.Exec(ctx, "INSERT INTO game_schema_version(version,checksum) VALUES ($1,$2)", v, digest); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

type migrationQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func applied(ctx context.Context, q migrationQuerier) (int, error) {
	rows, err := q.Query(ctx, "SELECT version,checksum FROM game_schema_version ORDER BY version")
	if err != nil {
		return 0, errors.New("database migration missing; run bin/db migrate")
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var version int
		var checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			return 0, err
		}
		count++
		if version != count || version > len(migrationNames) {
			return 0, errors.New("incompatible database migration history")
		}
		_, want := migration(version)
		if want != checksum {
			return 0, fmt.Errorf("migration %d checksum mismatch", version)
		}
	}
	return count, rows.Err()
}

// CheckVersion 仅检查迁移版本，不会自动修改数据库结构。
func CheckVersion(ctx context.Context, pool *pgxpool.Pool) error {
	if migrationListErr != nil {
		return migrationListErr
	}
	n, err := applied(ctx, pool)
	if err != nil {
		return err
	}
	if n != len(migrationNames) {
		return errors.New("database migration missing; run bin/db migrate")
	}
	return nil
}
