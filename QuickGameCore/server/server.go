// Package server 提供显式应用装配、健康检查和安全排空；外部资源由调用方持有。
package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	kcp "github.com/xtaci/kcp-go/v5"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"sync"
	"sync/atomic"
	"time"

	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
)

type Server struct {
	lifecycleCancel context.CancelFunc // 停止单个离线维护循环，受 mu 保护。
	lifecycleDone   chan struct{}      // 维护循环实际退出后关闭；启动成功后创建。

	// owner 与以下三个字段共同管理本实例的玩家租约续期。
	owner        OwnershipMaintenance
	ownerCancel  context.CancelFunc // Shutdown 用它停止后台续租循环。
	ownerDone    chan struct{}      // 续租循环退出后关闭，停机流程据此等待。
	ownerHealthy atomic.Bool        // 续租失败后变为 false，健康检查据此拒绝就绪。

	cfg                                Options
	log                                *slog.Logger
	players                            Players
	tcp                                *transport.Server
	http                               *http.Server
	wsHTTP                             *http.Server
	mu                                 sync.Mutex     // 保护 started/stopped 和已绑定的监听地址。
	started, stopped                   bool           // 服务生命周期标志，只能在 mu 下读写。
	tcpAddr, httpAddr, wsAddr, kcpAddr net.Addr       // Start 成功后实际绑定的监听地址。
	ready                              atomic.Bool    // 供健康检查并发读取的服务就绪状态。
	errs                               chan error     // 接收后台监听循环报告的服务错误。
	httpWG                             sync.WaitGroup // mu 下接纳 HTTP handler；stopped 后禁止 Add，收尾等待实际退出。
	wg                                 sync.WaitGroup // 等待 TCP 和 HTTP 服务 goroutine 退出。

	// stopOnce/stopDone 让并发 Shutdown 调用共享同一次停机过程和结果。
	stopOnce sync.Once
	stopDone chan struct{}
	stopErr  error // 首次停机过程的合并结果，供后续 Shutdown 调用复用。
}

// New 校验显式依赖；不打开数据库、不读取环境、不注册进程信号。
func New(cfg Options) (*Server, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	var hooks transport.Hooks
	if p, ok := cfg.Players.(interface {
		ResponseQueued(*session.Session, *fw.Envelope)
		ConnectionClosed(*session.Session)
	}); ok {
		hooks = transport.Hooks{ResponseQueued: p.ResponseQueued, Closed: p.ConnectionClosed}
	}
	tcp, err := transport.New(cfg.Transport, cfg.Players.Handle, cfg.Logger, hooks)
	if err != nil {
		return nil, err
	}
	a := &Server{cfg: cfg, log: cfg.Logger, players: cfg.Players, tcp: tcp, owner: cfg.Ownership, errs: make(chan error, 4), stopDone: make(chan struct{})}
	a.ownerHealthy.Store(true)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !a.ready.Load() || !a.ownerHealthy.Load() || a.cfg.ExtraReady != nil && !a.cfg.ExtraReady() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ready\n"))
	})
	mux.HandleFunc("GET /debug/stats", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		node := ""
		if a.owner != nil {
			node = a.owner.NodeID()
		}
		stats := map[string]any{"lifecycle": a.players.LifecycleStats(), "admission": a.players.AdmissionStats(), "transport": a.tcp.Stats(), "players": a.players.Stats(), "owner_node": node, "owner_healthy": a.ownerHealthy.Load()}
		if cfg.ExtraStats != nil {
			stats["application"] = cfg.ExtraStats()
		}
		_ = json.NewEncoder(w).Encode(stats)
	})
	// 本服务使用自建 mux，net/http/pprof 的空导入只会注册到 DefaultServeMux，
	// 因此必须在此显式挂载；端点仅随 PProf 开关暴露。
	if cfg.PProf {
		registerPProf(mux)
	}
	wsMux := http.NewServeMux()
	wsMux.Handle("/ws", tcp.WebSocketHandler(cfg.WebSocketCheckOrigin))
	a.wsHTTP = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		if a.stopped {
			a.mu.Unlock()
			http.Error(w, "shutting down", 503)
			return
		}
		a.httpWG.Add(1)
		a.mu.Unlock()
		defer a.httpWG.Done()
		wsMux.ServeHTTP(w, r)
	}), ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 * 1024}
	a.http = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		if a.stopped {
			a.mu.Unlock()
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		}
		a.httpWG.Add(1)
		a.mu.Unlock()
		defer a.httpWG.Done()
		mux.ServeHTTP(w, r)
	}), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 * 1024}
	return a, nil
}

// registerPProf 把 net/http/pprof 的端点挂到 admin mux。
// profile 与 trace 由客户端 seconds 参数决定采集时长（默认 30 秒），远超管理员 HTTP
// 的 5 秒 WriteTimeout，但这些端点边采集边向响应写数据，不会被该超时掐断，
// 故无需为它们放宽超时；代价是采集期间连接保持活跃，会推迟 Shutdown 完成。
func registerPProf(mux *http.ServeMux) {
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
}

// Start 同步绑定所有端口，失败时关闭已绑定端口，成功后才宣告就绪。
func (a *Server) Start() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.started || a.stopped {
		return errors.New("application already started or stopped")
	}
	var tlsConfig *tls.Config
	var err error
	if a.cfg.TLSCert != "" {
		cert, err := tls.LoadX509KeyPair(a.cfg.TLSCert, a.cfg.TLSKey)
		if err != nil {
			return fmt.Errorf("load TLS certificate: %w", err)
		}
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	}
	var tcpListener net.Listener
	if a.cfg.TCPAddr != "" {
		tcpListener, err = net.Listen("tcp", a.cfg.TCPAddr)
		if err != nil {
			return fmt.Errorf("listen TCP: %w", err)
		}
	}
	httpListener, err := net.Listen("tcp", a.cfg.HTTPAddr)
	if err != nil {
		if tcpListener != nil {
			_ = tcpListener.Close()
		}
		return fmt.Errorf("listen admin HTTP: %w", err)
	}
	var wsListener net.Listener
	if a.cfg.WebSocketAddr != "" {
		wsListener, err = net.Listen("tcp", a.cfg.WebSocketAddr)
		if err != nil {
			if tcpListener != nil {
				_ = tcpListener.Close()
			}
			_ = httpListener.Close()
			return fmt.Errorf("listen WebSocket: %w", err)
		}
	}
	var kcpListener *kcp.Listener
	if a.cfg.KCPAddr != "" {
		kcpListener, err = kcp.ListenWithOptions(a.cfg.KCPAddr, nil, 0, 0)
		if err != nil {
			if tcpListener != nil {
				_ = tcpListener.Close()
			}
			_ = httpListener.Close()
			if wsListener != nil {
				_ = wsListener.Close()
			}
			return fmt.Errorf("listen KCP: %w", err)
		}
	}
	if tlsConfig != nil {
		if tcpListener != nil {
			tcpListener = tls.NewListener(tcpListener, tlsConfig)
		}
	}
	if tcpListener != nil {
		a.tcpAddr = tcpListener.Addr()
	}
	a.httpAddr = httpListener.Addr()
	if wsListener != nil {
		a.wsAddr = wsListener.Addr()
	}
	if kcpListener != nil {
		a.kcpAddr = kcpListener.Addr()
	}
	a.started = true
	a.ready.Store(true)
	lifecycleCtx, lifecycleCancel := context.WithCancel(context.Background())
	a.lifecycleCancel = lifecycleCancel
	a.lifecycleDone = make(chan struct{})
	go a.maintainPlayers(lifecycleCtx)
	if a.owner != nil {
		ctx, cancel := context.WithCancel(context.Background())
		a.ownerCancel = cancel
		a.ownerDone = make(chan struct{})
		go a.renewOwnership(ctx)
	}
	if tcpListener != nil {
		a.wg.Go(func() {
			if err := a.tcp.Serve(tcpListener); err != nil {
				a.report(err)
			}
		})
	}
	if wsListener != nil {
		if tlsConfig != nil {
			wsListener = tls.NewListener(wsListener, tlsConfig)
		}
		a.wg.Go(func() {
			if err := a.wsHTTP.Serve(wsListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				a.report(err)
			}
		})
	}
	if kcpListener != nil {
		var listener net.Listener = kcpListener
		if tlsConfig != nil {
			listener = tls.NewListener(listener, tlsConfig)
		}
		a.wg.Go(func() {
			if err := a.tcp.ServeManaged(listener, nil, kcpListener.Close, 500*time.Millisecond); err != nil {
				a.report(err)
			}
			if a.tcp.Stats().Draining {
				drainKCPBacklog(kcpListener)
			}
		})
	}
	a.wg.Go(func() {
		if err := a.http.Serve(httpListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.report(err)
		}
	})
	a.log.Info("游戏服务已启动", "tcp", addrString(a.tcpAddr), "websocket", addrString(a.wsAddr), "kcp", addrString(a.kcpAddr), "admin_http", a.httpAddr.String(), "tls", tlsConfig != nil)
	return nil
}

// drainKCPBacklog 在 KCP Listener 关闭后尽力清理已排队但未被 Accept 的会话。
// upstream 的 Accept 可能在 die 与缓冲队列同时就绪时先返回关闭错误，因此有界重试连续错误。
func drainKCPBacklog(listener *kcp.Listener) {
	consecutiveErrors := 0
	for attempts := 0; attempts < 2048 && consecutiveErrors < 128; attempts++ {
		sess, err := listener.AcceptKCP()
		if err != nil {
			consecutiveErrors++
			continue
		}
		consecutiveErrors = 0
		_ = sess.Close()
	}
}

func (a *Server) report(err error) {
	a.ready.Store(false)
	a.log.Error("监听服务异常退出", "error", err)
	a.errs <- err
}

// Errors 返回后台服务退出错误通道；通道在 Server 生命周期内不会关闭。
func (a *Server) Errors() <-chan error { return a.errs }

// TCPAddr 返回 Start 成功后绑定的 TCP 地址，启动前返回 nil。
func (a *Server) TCPAddr() net.Addr { a.mu.Lock(); defer a.mu.Unlock(); return a.tcpAddr }

// HTTPAddr 返回 Start 成功后绑定的 HTTP 地址，启动前返回 nil。
func (a *Server) HTTPAddr() net.Addr { a.mu.Lock(); defer a.mu.Unlock(); return a.httpAddr }

// WebSocketAddr 返回 Start 成功后绑定的 WebSocket 地址，启动前返回 nil。
func (a *Server) WebSocketAddr() net.Addr { a.mu.Lock(); defer a.mu.Unlock(); return a.wsAddr }

// KCPAddr 返回 Start 成功后绑定的 KCP 地址，启动前返回 nil。
func (a *Server) KCPAddr() net.Addr { a.mu.Lock(); defer a.mu.Unlock(); return a.kcpAddr }

func addrString(a net.Addr) string {
	if a == nil {
		return ""
	}
	return a.String()
}

// Shutdown 按依赖顺序停止服务；ctx 到期时返回未能完成的停机错误。
func (a *Server) Shutdown(ctx context.Context) error {
	a.stopOnce.Do(func() {
		a.mu.Lock()
		a.stopped = true
		a.ready.Store(false)
		a.mu.Unlock()
		go func() {
			defer close(a.stopDone)
			// 保留玩家运行时直到连接层所有已受理 handler 返回。
			tcpErr := a.tcp.Drain(ctx)
			if a.lifecycleCancel != nil {
				a.lifecycleCancel()
				<-a.lifecycleDone
			}
			actorErr := a.players.Drain(ctx)
			httpErr := a.http.Shutdown(ctx)
			if httpErr != nil {
				_ = a.http.Close()
			}
			wsErr := a.wsHTTP.Shutdown(ctx)
			if wsErr != nil {
				_ = a.wsHTTP.Close()
			}
			// 调用方超时可先返回；后台收尾等待实际执行退出，不能提前关闭存储。
			if tcpErr != nil {
				_ = a.tcp.Drain(context.Background())
			}
			if actorErr != nil {
				_ = a.players.Drain(context.Background())
			}
			var flushErr error
			if p, ok := a.players.(interface{ FlushAll(context.Context) error }); ok {
				// 使用调用方预算；超时后不冒充已持久化，错误纳入 Shutdown 结果。
				flushErr = p.FlushAll(ctx)
				if flushErr != nil {
					a.log.Error("停服保存未完成，可能存在未入库普通操作", "error", flushErr)
				}
			}
			if a.ownerCancel != nil {
				a.ownerCancel()
				<-a.ownerDone
			}
			a.wg.Wait()
			a.httpWG.Wait()
			var releaseErr error
			if a.owner != nil {
				releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				releaseErr = a.owner.Release(releaseCtx)
				cancel()
			}
			a.stopErr = errors.Join(tcpErr, actorErr, httpErr, wsErr, flushErr, releaseErr)
			a.log.Info("游戏服务已关闭", "error", a.stopErr)
		}()
	})
	select {
	case <-a.stopDone:
		return a.stopErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Done 在所有实际执行和归属清理结束后关闭；Shutdown 超时不代表此信号已关闭。
// 调用方只能在此信号后关闭 handler 仍可能访问的数据库等依赖。
func (a *Server) Done() <-chan struct{} { return a.stopDone }

// TransportStats 返回连接接入和排空统计。
func (a *Server) TransportStats() transport.Stats { return a.tcp.Stats() }
