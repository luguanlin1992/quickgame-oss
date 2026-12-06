// framesync 启动独立的战斗输入广播进程。
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	kcp "github.com/xtaci/kcp-go/v5"

	"pj0.local/server/internal/framesync"
	"pj0.local/server/internal/framesync/registry"
	"pj0.local/server/internal/platform/config"
)

func main() {
	addr := os.Getenv("GAME_FRAME_SYNC_ADDR")
	if addr == "" {
		addr = "127.0.0.1:9697"
	}
	flag.StringVar(&addr, "addr", addr, "帧同步 WebSocket 监听地址")
	kcpAddr := flag.String("kcp-addr", os.Getenv("GAME_FRAME_SYNC_KCP_ADDR"), "帧同步 KCP/UDP 监听地址（默认使用同一地址）")
	flag.Parse()
	if *kcpAddr == "" {
		*kcpAddr = addr
	}
	if err := run(addr, *kcpAddr); err != nil {
		slog.Error("帧同步服务退出", "error", err)
		os.Exit(1)
	}
}

func run(addr, kcpAddr string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer listener.Close()
	kcpListener, err := kcp.ListenWithOptions(kcpAddr, nil, 0, 0)
	if err != nil {
		return err
	}
	defer kcpListener.Close()
	endpoints, err := config.ParseEtcdEndpoints(os.Getenv("GAME_ETCD_ENDPOINTS"))
	if err != nil {
		return err
	}
	if len(endpoints) > 0 {
		address, err := config.ParseFrameSyncEndpoints(os.Getenv("GAME_FRAME_SYNC_WEBSOCKET_URL"), os.Getenv("GAME_FRAME_SYNC_KCP_URL"))
		if err != nil {
			return err
		}
		directory, err := registry.New(endpoints, os.Getenv("GAME_ETCD_NAMESPACE"))
		if err != nil {
			return err
		}
		life, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			directory.Run(life, address)
		}()
		defer func() {
			cancel()
			<-done
			_ = directory.Close()
		}()
	}
	service := framesync.New()
	defer service.Close()
	mux := http.NewServeMux()
	mux.Handle("GET /ws", service)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	errs := make(chan error, 2)
	go func() { errs <- server.Serve(listener) }()
	go func() { errs <- service.ServeKCP(kcpListener) }()
	slog.Info("帧同步服务已启动", "websocket", listener.Addr(), "kcp", kcpListener.Addr())
	select {
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		_ = kcpListener.Close()
		service.Close()
		closing, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(closing)
	}
}
