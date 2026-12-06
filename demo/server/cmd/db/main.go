// db 显式执行 pj0 数据库迁移。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"

	"pj0.local/server/internal/platform/config"
	"pj0.local/server/internal/projectmigration"
	"pj0.local/server/internal/storage/postgres"
)

func main() {
	envFile := flag.String("env-file", "", "指定实例环境文件")
	flag.Parse()
	if flag.NArg() != 1 || flag.Arg(0) != "migrate" {
		fmt.Fprintln(os.Stderr, "用法: go run ./cmd/db [-env-file 文件] migrate")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := migrate(ctx, *envFile); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("数据库迁移完成")
}

func migrate(ctx context.Context, envFile string) error {
	cfg, err := config.Load("", envFile)
	if err != nil {
		return err
	}
	if cfg.DatabaseURL == "" {
		return errors.New("请设置 GAME_DATABASE_URL")
	}
	// 先执行历史账号迁移，再由共享事务创建框架表、项目实体并回填旧数据。
	if err := postgres.Migrate(ctx, cfg.DatabaseURL); err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	return projectmigration.Migrate(ctx, pool)
}
