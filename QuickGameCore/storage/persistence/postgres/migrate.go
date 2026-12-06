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
	"sort"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var frameworkMigrations embed.FS

var migrationName = regexp.MustCompile(`^([0-9]{3})_[a-z0-9_]+\.sql$`)

type migration struct {
	version  int
	name     string
	sql      string
	checksum string
}

func migrationSet(files fs.FS, dir string) ([]migration, error) {
	if files == nil {
		return nil, nil
	}
	entries, err := fs.ReadDir(files, dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("project migration directory %q is required: %w", dir, err)
		}
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := migrationName.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("invalid migration filename %s", e.Name())
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	out := make([]migration, 0, len(names))
	for i, n := range names {
		match := migrationName.FindStringSubmatch(n)
		v, _ := strconv.Atoi(match[1])
		if v != i+1 {
			return nil, fmt.Errorf("non-contiguous migration %s", n)
		}
		raw, err := fs.ReadFile(files, dir+"/"+n)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(raw)
		out = append(out, migration{version: v, name: n, sql: string(raw), checksum: hex.EncodeToString(sum[:])})
	}
	return out, nil
}
func frameworkSet() ([]migration, error) { return migrationSet(frameworkMigrations, "migrations") }

// MigrateOptions 描述跨版本升级时项目迁移与框架迁移的排序边界。
type MigrateOptions struct {
	// LegacyProjectVersion 指定必须先于框架 bigint 迁移完成的最后一个旧项目版本；0 表示不分阶段。
	LegacyProjectVersion int
}

// Migrate 按框架基础表、项目实体表顺序运行迁移，并分别记录校验和。
// project 必须包含 migrations/ 目录；传 nil 才表示项目没有迁移。
func Migrate(ctx context.Context, pool *pgxpool.Pool, project fs.FS) error {
	return MigrateWithOptions(ctx, pool, project, MigrateOptions{})
}

// MigrateWithOptions 按配置顺序执行框架和项目迁移，适用于旧项目列仍为 text 的类型升级。
// legacy cutoff 模式先应用框架历史前缀和指定项目版本，再执行完整框架迁移，最后应用新项目迁移。
func MigrateWithOptions(ctx context.Context, pool *pgxpool.Pool, project fs.FS, options MigrateOptions) error {
	fw, err := frameworkSet()
	if err != nil {
		return err
	}
	pr, err := migrationSet(project, "migrations")
	if err != nil {
		return err
	}
	if options.LegacyProjectVersion < 0 || options.LegacyProjectVersion > len(pr) {
		return fmt.Errorf("legacy project version %d is outside migration history", options.LegacyProjectVersion)
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return storageError(ctx, err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(7246021001)"); err != nil {
		return storageError(ctx, err)
	}
	for _, table := range []string{"game_framework_schema_version", "game_project_schema_version"} {
		if _, err = tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+table+` (version integer PRIMARY KEY, checksum text NOT NULL)`); err != nil {
			return storageError(ctx, err)
		}
	}
	// 先按完整文件集验证历史，避免 cutoff 掩盖校验和漂移。
	fwCount, err := checkHistory(ctx, tx, "game_framework_schema_version", fw, false)
	if err != nil {
		return err
	}
	prCount, err := checkHistory(ctx, tx, "game_project_schema_version", pr, false)
	if err != nil {
		return err
	}
	fwPrefix, prPrefix := 0, 0
	if options.LegacyProjectVersion > 0 && len(fw) >= 2 {
		fwPrefix, prPrefix = 1, options.LegacyProjectVersion
		if err = applyRange(ctx, tx, "game_framework_schema_version", fw, fwCount, fwPrefix); err != nil {
			return err
		}
		if err = applyRange(ctx, tx, "game_project_schema_version", pr, prCount, prPrefix); err != nil {
			return err
		}
	}
	if err = applyRange(ctx, tx, "game_framework_schema_version", fw, max(fwCount, fwPrefix), len(fw)); err != nil {
		return err
	}
	if err = applyRange(ctx, tx, "game_project_schema_version", pr, max(prCount, prPrefix), len(pr)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func applyRange(ctx context.Context, tx pgx.Tx, table string, all []migration, start, end int) error {
	if start >= end {
		return nil
	}
	for _, m := range all[start:end] {
		if _, err := tx.Exec(ctx, m.sql); err != nil {
			return fmt.Errorf("migration %d: %w", m.version, err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO "+table+"(version,checksum) VALUES($1,$2)", m.version, m.checksum); err != nil {
			return err
		}
	}
	return nil
}
func checkHistory(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, table string, items []migration, requireComplete bool) (int, error) {
	rows, err := q.Query(ctx, "SELECT version,checksum FROM "+table+" ORDER BY version")
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
			return 0, errors.New("database migration missing; run persistence/postgres.Migrate")
		}
		return 0, storageError(ctx, err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var v int
		var checksum string
		if err = rows.Scan(&v, &checksum); err != nil {
			return 0, storageError(ctx, err)
		}
		if v != count+1 || v > len(items) || items[v-1].checksum != checksum {
			return 0, fmt.Errorf("incompatible migration history %s version %d", table, v)
		}
		count++
	}
	if err = rows.Err(); err != nil {
		return 0, storageError(ctx, err)
	}
	if requireComplete && count != len(items) {
		return 0, errors.New("database migration missing; run persistence/postgres.Migrate")
	}
	return count, nil
}

// CheckVersion 检查框架与项目迁移，不会修改数据库结构；project 必须包含 migrations/，传 nil 表示没有项目迁移。
func CheckVersion(ctx context.Context, pool *pgxpool.Pool, project fs.FS) error {
	fw, err := frameworkSet()
	if err != nil {
		return err
	}
	pr, err := migrationSet(project, "migrations")
	if err != nil {
		return err
	}
	if _, err = checkHistory(ctx, pool, "game_framework_schema_version", fw, true); err != nil {
		return err
	}
	_, err = checkHistory(ctx, pool, "game_project_schema_version", pr, true)
	return err
}
