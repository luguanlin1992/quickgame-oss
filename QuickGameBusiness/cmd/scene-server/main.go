// scene-server 独立运行纯内存共享场景；动态房间仅连接 etcd，不连接 demo 数据库。
package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"example.local/demo/gen/tables"
	"example.local/demo/internal/platform/config"
	"example.local/demo/internal/platform/dotenv"
	"example.local/demo/internal/scene"
	"example.local/demo/internal/sceneregistry"
	"example.local/demo/internal/scenerpc"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "场景服务退出:", err)
		os.Exit(1)
	}
}

func run() error {
	instanceConfig := os.Getenv("GAME_SCENE_INSTANCE_CONFIG")
	var dotenvErr error
	if instanceConfig == "" {
		dotenvErr = dotenv.Load(".env")
	} else {
		dotenvErr = dotenv.LoadScene(".env", instanceConfig)
	}
	if dotenvErr != nil {
		return dotenvErr
	}
	cfg, err := config.LoadSceneConfig()
	if err != nil {
		return err
	}
	rules, err := loadBattleRules()
	if err != nil {
		return err
	}
	mapData, err := loadSceneMap(cfg.MapFile, cfg.MaxPlayersPerRealm)
	if err != nil {
		return err
	}
	world, err := scene.NewWorld(scene.Options{MaxPlayersPerRealm: cfg.MaxPlayersPerRealm, MaxScenes: cfg.MaxScenes, MaxReplayRecords: cfg.MaxReplayRecords, Rules: rules, Map: mapData})
	if err != nil {
		return err
	}
	srv, err := scenerpc.NewServer(world, scenerpc.ServerOptions{Key: cfg.Key, Timeout: cfg.Timeout, MaxInFlight: cfg.MaxInFlight, MaxBytes: cfg.MaxBytes, RealmID: cfg.RealmID})
	if err != nil {
		return err
	}
	signalCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	pprofServer, pprofListener, err := startScenePProf(cfg.PProfAddr != "", cfg.PProfAddr)
	if err != nil {
		_ = listener.Close()
		return err
	}
	var etcdClient *clientv3.Client
	var registration *sceneregistry.Registration
	if cfg.RoomID != "" {
		etcdClient, err = sceneregistry.NewClient(cfg.Etcd)
		if err != nil {
			_ = listener.Close()
			_ = stopScenePProf(pprofServer)
			return err
		}
		defer etcdClient.Close()
		startupCtx, cancelStartup := context.WithTimeout(signalCtx, cfg.Timeout)
		registration, err = sceneregistry.Start(startupCtx, etcdClient, cfg, listener.Addr().String(), func() {
			fmt.Fprintln(os.Stderr, "场景房间登记租约失效，停止服务")
			srv.Stop()
		})
		cancelStartup()
		if err != nil {
			_ = listener.Close()
			_ = stopScenePProf(pprofServer)
			return err
		}
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(listener) }()
	pprofDone := make(chan error, 1)
	if pprofServer != nil {
		go func() {
			if err := serveScenePProf(pprofServer, pprofListener); err != nil {
				pprofDone <- err
			}
		}()
	}
	fmt.Println(sceneServerStartMessage(listener.Addr()))
	tickStop, tickDone := make(chan struct{}), make(chan struct{})
	go runWorldTicker(world, tickStop, tickDone)
	var serveErr error
	select {
	case <-signalCtx.Done():
	case serveErr = <-serveDone:
	case pprofErr := <-pprofDone:
		serveErr = fmt.Errorf("scene pprof server exited unexpectedly: %w", pprofErr)
		srv.Stop()
	}
	close(tickStop)
	<-tickDone
	shutdownErr := stopGRPC(srv, cfg.Timeout)
	shutdownErr = errors.Join(shutdownErr, stopScenePProf(pprofServer))
	if registration != nil {
		ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
		if err := registration.Close(ctx); err != nil {
			shutdownErr = errors.Join(shutdownErr, err)
		}
		cancel()
	}
	if serveErr != nil && !errors.Is(serveErr, grpc.ErrServerStopped) {
		return errors.Join(serveErr, shutdownErr)
	}
	return shutdownErr
}

// loadSceneMap 在创建 World 和监听端口前读取显式地图；空路径返回零值，由 NewWorld 选择兼容默认地图。
func loadSceneMap(path string, minOpen int) (scene.Map, error) {
	if path == "" {
		return scene.Map{}, nil
	}
	if !filepath.IsAbs(path) {
		path = filepath.Clean(path)
	}
	m, err := scene.LoadMap(path)
	if err != nil {
		return scene.Map{}, err
	}
	if err := m.Validate(minOpen); err != nil {
		return scene.Map{}, fmt.Errorf("invalid scene map %q: %w", path, err)
	}
	return m, nil
}

// startScenePProf 使用独立 mux 暴露标准 pprof 端点，避免触碰 DefaultServeMux。
func startScenePProf(enabled bool, addr string) (*http.Server, net.Listener, error) {
	if !enabled {
		return nil, nil, nil
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("listen scene pprof: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	for _, name := range []string{"allocs", "block", "goroutine", "heap", "mutex", "threadcreate"} {
		mux.Handle("/debug/pprof/"+name, pprof.Handler(name))
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return server, listener, nil
}

// serveScenePProf 将异常 Serve 退出交给主生命周期处理；主动关闭返回的 ErrServerClosed 被视为正常停机。
func serveScenePProf(server *http.Server, listener net.Listener) error {
	err := server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// stopScenePProf 立即中断正在进行的采样并关闭监听连接，以释放 scene-server 资源。
func stopScenePProf(server *http.Server) error {
	if server == nil {
		return nil
	}
	// pprof 采样可能长时间占用请求；Close 立即中断采样并确保退出时释放 listener。
	return server.Close()
}

// sceneServerStartMessage 只报告实际绑定的监听地址，不暴露内部 RPC 密钥等配置。
func sceneServerStartMessage(addr net.Addr) string {
	return fmt.Sprintf("场景服务已启动，监听地址：%s", addr)
}

// loadBattleRules 在 scene-server 启动时读取并校验策划规则；战局期间规则随场景状态固定。
func loadBattleRules() (scene.Rules, error) {
	pkg, err := tables.Load(tables.Default())
	if err != nil {
		return scene.Rules{}, err
	}
	row, ok := pkg.BattleRules(1)
	if !ok {
		return scene.Rules{}, errors.New("BattleRules ID=1 is missing")
	}
	return rulesFromBattleRules(row, pkg.Version())
}

// rulesFromBattleRules 在转换前验证策划表字段能表示于 World 与结算协议中。
func rulesFromBattleRules(row tables.BattleRulesRow, version string) (scene.Rules, error) {
	if row.InitialHP > math.MaxInt32 {
		return scene.Rules{}, errors.New("BattleRules InitialHP exceeds signed final_hp range")
	}
	rules := scene.Rules{Fuse: time.Duration(row.FuseMs) * time.Millisecond, MaxBombs: int(row.MaxBombs), Damage: int(row.Damage), InitialHP: int(row.InitialHP), BlastRange: int(row.BlastRange), ConfigVersion: version}
	if rules.Fuse <= 0 || rules.MaxBombs <= 0 || rules.Damage <= 0 || rules.InitialHP <= 0 || rules.BlastRange < 1 || rules.BlastRange > 32 {
		return scene.Rules{}, errors.New("BattleRules ID=1 contains invalid values")
	}
	return rules, nil
}

// runWorldTicker 持有模拟时钟 ticker；stop 关闭后停止 ticker 并通知调用方可安全回收 World。
func runWorldTicker(world *scene.World, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case now := <-ticker.C:
			world.Tick(now)
		case <-stop:
			return
		}
	}
}

// stopGRPC 先排空请求；超时后在独立 goroutine 强停，并等待 GracefulStop 确实返回。
func stopGRPC(srv *grpc.Server, timeout time.Duration) error {
	gracefulDone := make(chan struct{})
	go func() { srv.GracefulStop(); close(gracefulDone) }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-gracefulDone:
		return nil
	case <-timer.C:
		forceDone := make(chan struct{})
		go func() { srv.Stop(); close(forceDone) }()
		<-forceDone
		<-gracefulDone
		return errors.New("graceful scene RPC shutdown timed out")
	}
}
