package postgres

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

func openPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, errors.New("GAME_DATABASE_URL 格式无效")
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("创建 PostgreSQL 连接池: %w", err)
	}
	return pool, nil
}

type migration struct {
	sql      string
	checksum string
}

func migrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFiles, "migrations")
	if err != nil {
		return nil, err
	}
	pattern := regexp.MustCompile(`^([0-9]{3})_[a-z0-9_]+\.sql$`)
	all := make([]migration, 0, len(entries))
	for _, entry := range entries {
		match := pattern.FindStringSubmatch(entry.Name())
		if entry.IsDir() || match == nil {
			return nil, fmt.Errorf("无效的迁移文件 %s", entry.Name())
		}
		version, _ := strconv.Atoi(match[1])
		if version != len(all)+1 {
			return nil, fmt.Errorf("迁移版本不连续 %s", entry.Name())
		}
		raw, err := migrationFiles.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(raw)
		all = append(all, migration{sql: string(raw), checksum: hex.EncodeToString(sum[:])})
	}
	return all, nil
}

// Migrate 在单个事务中验证已应用版本并执行剩余前向迁移。
func Migrate(ctx context.Context, databaseURL string) error {
	all, err := migrations()
	if err != nil {
		return err
	}
	pool, err := openPool(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// 沿用旧版本建表使用的锁，避免并发初始化。
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(734120511)"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS pj0_schema_version (version integer PRIMARY KEY, checksum text NOT NULL)"); err != nil {
			return err
		}
		applied, err := appliedMigrations(ctx, tx, all)
		if err != nil {
			return err
		}
		for i, migration := range all[applied:] {
			version := applied + i + 1
			if _, err := tx.Exec(ctx, migration.sql); err != nil {
				return fmt.Errorf("执行迁移 %d: %w", version, err)
			}
			if _, err := tx.Exec(ctx, "INSERT INTO pj0_schema_version (version, checksum) VALUES ($1, $2)", version, migration.checksum); err != nil {
				return err
			}
		}
		return nil
	})
}

type migrationQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func appliedMigrations(ctx context.Context, q migrationQuerier, all []migration) (int, error) {
	rows, err := q.Query(ctx, "SELECT version, checksum FROM pj0_schema_version ORDER BY version")
	if err != nil {
		return 0, err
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
		if version != count || version > len(all) {
			return 0, fmt.Errorf("数据库迁移历史不兼容，版本 %d", version)
		}
		if checksum != all[version-1].checksum {
			return 0, fmt.Errorf("数据库迁移 %d 校验和不匹配", version)
		}
	}
	return count, rows.Err()
}
