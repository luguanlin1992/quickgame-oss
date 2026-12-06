// server 是最小游戏入口，环境和系统信号由项目自行处理。
package main

import (
	"context"
	"example.local/minimal/internal/game"
	"fmt"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	signer, err := auth.New([]byte(os.Getenv("GAME_AUTH_KEY")), 1)
	if err != nil {
		return err
	}
	s, err := game.OpenApp(context.Background(), "127.0.0.1:9100", "127.0.0.1:9101", signer, slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err != nil {
		return err
	}
	if err = s.Start(); err != nil {
		_ = s.Shutdown(context.Background())
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-s.Errors():
	}
	closing, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err = s.Shutdown(closing); err != nil {
		return err
	}
	return serveErr
}
