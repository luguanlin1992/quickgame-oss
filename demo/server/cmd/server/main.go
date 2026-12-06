// server 启动 WebSocket 游戏服务并处理退出信号。
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"pj0.local/server/internal/app"
	"pj0.local/server/internal/platform/config"
)

func main() {
	addr := flag.String("addr", "", "覆盖 WebSocket 监听地址（默认 127.0.0.1:8080）")
	envFile := flag.String("env-file", "", "实例环境文件，未设置的参数继续从当前目录 .env 读取")
	enableGM := flag.Bool("gm", false, "启用当前登录角色的本地调试 GM")
	flag.Parse()
	cfg, err := config.Load(*addr, *envFile)
	if err == nil {
		cfg.GMEnabled = *enableGM
		err = run(cfg)
	}
	if err != nil {
		slog.Error("服务退出", "error", err)
		os.Exit(1)
	}
}

func run(cfg config.Config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startup, cancelStartup := context.WithTimeout(ctx, 10*time.Second)
	application, err := app.Open(startup, cfg)
	cancelStartup()
	if err != nil {
		return err
	}
	defer func() { _ = application.Shutdown(context.Background()) }()
	if err := application.Start(); err != nil {
		return err
	}
	slog.Info("游戏服务已启动", "addr", application.WebSocketAddr())
	var webErrors <-chan error
	if addr := os.Getenv("GAME_WEB_ADDR"); addr != "" {
		handler, err := webHandler(os.DirFS("/app/web"))
		if err != nil {
			return fmt.Errorf("读取网页发布包: %w", err)
		}
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("监听网页发布包: %w", err)
		}
		web := &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 30 * time.Second}
		defer web.Close()
		serveErrors := make(chan error, 1)
		webErrors = serveErrors
		go func() { serveErrors <- web.Serve(listener) }()
		slog.Info("网页资源已启动", "addr", listener.Addr())
	}
	select {
	case err := <-application.Errors():
		return err
	case err := <-webErrors:
		return fmt.Errorf("网页资源服务退出: %w", err)
	case <-ctx.Done():
	}
	closing, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return application.Shutdown(closing)
}
