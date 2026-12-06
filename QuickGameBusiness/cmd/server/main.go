// server 装配并运行游戏服务，处理配置热重载和优雅停机信号。
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"example.local/demo/internal/app"
	"example.local/demo/internal/platform/config"
	"example.local/demo/internal/platform/dotenv"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "服务退出:", err)
		os.Exit(1)
	}
}

func run() error {
	debug := flag.Bool("debug", false, "启用仅供当前登录玩家使用的 GM 调试协议")
	envFile := flag.String("env-file", "", "显式选择服务端环境文件；之后仍读取当前目录 .env 作为公共默认")
	flag.Parse()
	selectedEnvFile := *envFile
	explicitEnvFile := selectedEnvFile != ""
	if !explicitEnvFile {
		selectedEnvFile = ".env"
	}
	if err := loadServerEnv(selectedEnvFile, explicitEnvFile); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.Debug = *debug
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo, AddSource: true}))
	a, err := app.New(cfg, logger)
	if err != nil {
		return err
	}
	if err := a.Start(); err != nil {
		// 启动可能已部分打开资源，因此失败路径也执行有界清理。
		cleanup, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		_ = a.Shutdown(cleanup)
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	reload := make(chan os.Signal, 1)
	signal.Notify(reload, syscall.SIGHUP)
	defer signal.Stop(reload)
	var serveErr error
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case serveErr = <-a.Errors():
			break loop
		case <-reload:
			if err := a.ReloadGameData(); err != nil {
				logger.Error("策划配置重载失败，保留旧版本", "error", err)
			}
		}
	}
	shutdown, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := a.Shutdown(shutdown); err != nil {
		return err
	}
	return serveErr
}

// loadServerEnv 按进程环境、实例文件、公共 .env 的优先级加载配置。
// 显式选择的文件必须存在；默认 .env 缺失仍由 dotenv.Load 兼容处理。
func loadServerEnv(path string, required bool) error {
	if required {
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("显式环境文件不可用 %s: %w", path, err)
		}
	}
	if err := dotenv.Load(path); err != nil {
		return err
	}
	if filepath.Clean(path) == ".env" {
		return nil
	}
	return dotenv.Load(".env")
}
