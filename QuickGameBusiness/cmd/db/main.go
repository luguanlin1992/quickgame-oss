// db 提供数据库迁移和开发玩家初始化命令。
package main

import (
	"context"
	"example.local/demo/internal/platform/config"
	"example.local/demo/internal/platform/dotenv"
	"example.local/demo/internal/storage/postgres"
	"flag"
	"fmt"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"os"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run 校验子命令和数据库配置后执行对应的维护操作。
func run() error {
	if err := dotenv.Load(".env"); err != nil {
		return err
	}
	if len(os.Args) < 2 {
		return fmt.Errorf("usage: db migrate | db init-player -realm 1 -player 42 -coins 1000")
	}
	cmd := os.Args[1]
	if cmd != "migrate" && cmd != "init-player" {
		return fmt.Errorf("unknown database command")
	}
	flags := flag.NewFlagSet(cmd, flag.ContinueOnError)
	realm := flags.Uint64("realm", 1, "区服 ID")
	player := flags.Int64("player", 0, "仅初始化不存在的玩家 ID")
	coins := flags.Int64("coins", 0, "初始演示货币")
	if err := flags.Parse(os.Args[2:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	url, err := config.LoadDatabaseURL()
	if err != nil {
		return err
	}
	if url == "" {
		return fmt.Errorf("GAME_DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := postgres.Open(ctx, url)
	if err != nil {
		return err
	}
	defer pool.Close()
	if cmd == "migrate" {
		if err := postgres.Migrate(ctx, pool); err != nil {
			return err
		}
		fmt.Println("数据库迁移已完成")
		return nil
	}
	if *realm == 0 || *realm > 4294967295 || *player <= 0 || *coins < 0 {
		return fmt.Errorf("invalid realm/player/coins")
	}
	if err := postgres.CheckVersion(ctx, pool); err != nil {
		return err
	}
	if err := postgres.New(pool).InitPlayer(ctx, persistence.Key{RealmID: uint32(*realm), PlayerID: *player}, *coins); err != nil {
		return err
	}
	fmt.Println("玩家已初始化（既有玩家不会覆盖）")
	return nil
}
