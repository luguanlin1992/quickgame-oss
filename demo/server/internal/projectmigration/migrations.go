// Package projectmigration 管理 pj0 的玩家实体和历史数据迁移。
package projectmigration

import (
	"context"
	"embed"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence/postgres"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Files 包含项目迁移，供框架执行迁移和校验版本。
//
//go:embed migrations/*.sql
var Files embed.FS

// Migrate 执行框架和项目迁移。历史迁移 001 至 004 使用 text 玩家 ID，
// 必须在框架将玩家 ID 转为 bigint 前完成建表及数据回填。
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	return postgres.MigrateWithOptions(ctx, pool, Files, postgres.MigrateOptions{LegacyProjectVersion: 4})
}
