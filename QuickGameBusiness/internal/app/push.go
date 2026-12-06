package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/notify"
	"example.local/demo/internal/platform/config"
	"example.local/demo/internal/storage/postgres"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	etcddir "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery/etcd"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification/rpc"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	coreplayer "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	commandrpc "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd/rpc"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"net"
	"os"
	"sync"
	"time"
)

// pushRuntime 拥有目录、内部 gRPC 与发送器。所有依赖在接收流量前完成连接。
type pushRuntime struct {
	cfg              config.PushConfig
	owner            *postgres.Coordinator
	registry         *notification.Registry
	client           *clientv3.Client
	directory        *etcddir.Directory
	rpcClient        *rpc.Client
	handler          *rpc.Handler
	commandHandler   *commandrpc.Handler
	grpc             *grpc.Server
	grpcStopOnce     sync.Once // 只启动一次 GracefulStop，重复排空共享完成信号。
	grpcStopped      chan struct{}
	grpcForceOnce    sync.Once     // Stop 可能与 GracefulStop 争锁，只允许一个后台强停任务。
	grpcForceStopped chan struct{} // 强停实际结束后关闭，资源收尾必须等待。
	sender           *notification.Service
	life             context.Context
	cancel           context.CancelFunc
	mu               sync.Mutex // 保护启动标志和维护资源初始化。
	started          bool
	wg               sync.WaitGroup // 包含内部 gRPC 和唯一目录维护循环。
}

func clientTLS(ca, cert, key string) (*tls.Config, error) {
	if ca == "" && cert == "" {
		return nil, nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if ca != "" {
		data, err := os.ReadFile(ca)
		if err != nil {
			return nil, err
		}
		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM(data) {
			return nil, errors.New("invalid CA")
		}
	}
	if cert != "" {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return nil, err
		}
		cfg.Certificates = []tls.Certificate{pair}
	}
	return cfg, nil
}

// newPushRegistry 按启动配置注册并冻结所有客户端推送类型，确保生产编码路径只接受已声明的协议消息。
func newPushRegistry(maxBytes int, sceneEnabled bool) (*notification.Registry, error) {
	r := notification.NewRegistry(maxBytes)
	if err := notify.RegisterPush(r); err != nil {
		return nil, err
	}
	if sceneEnabled {
		if err := r.Register(uint32(gamev1.PushCommand_PUSH_SCENE_SNAPSHOT), &gamev1.SceneSnapshotPush{}); err != nil {
			return nil, err
		}
		if err := r.Register(uint32(gamev1.PushCommand_PUSH_SCENE_PATCH), &gamev1.ScenePatchPush{}); err != nil {
			return nil, err
		}
	}
	r.Freeze()
	return r, nil
}

func newPushRuntime(cfg config.Config, owner *postgres.Coordinator) (*pushRuntime, error) {
	if !cfg.Push.Enabled() {
		return nil, nil
	}
	etcdTLS, err := clientTLS(cfg.Push.EtcdCA, cfg.Push.EtcdCert, cfg.Push.EtcdKey)
	if err != nil {
		return nil, err
	}
	c, err := clientv3.New(clientv3.Config{Endpoints: cfg.Push.Endpoints, TLS: etcdTLS, Username: cfg.Push.EtcdUser, Password: cfg.Push.EtcdPassword, DialTimeout: cfg.Push.Timeout})
	if err != nil {
		return nil, err
	}
	d, err := etcddir.New(c, cfg.Push.Namespace, cfg.Push.LeaseTTL)
	if err != nil {
		c.Close()
		return nil, err
	}
	rpcTLS, err := clientTLS(cfg.Push.RPCCA, "", "")
	if err != nil {
		c.Close()
		return nil, err
	}
	maxBytes := commandMaxBytes(int(cfg.MaxFrameBytes)+256, cfg.Commands)
	rc, err := rpc.NewClient(rpc.ClientOptions{Key: cfg.Push.RPCKey, MaxBytes: maxBytes, Timeout: commandTimeout(cfg.Push.Timeout, cfg.Commands), TLS: rpcTLS})
	if err != nil {
		c.Close()
		return nil, err
	}
	r, err := newPushRegistry(int(cfg.MaxFrameBytes)-64, cfg.Scene.Addr != "" || cfg.Scene.Discovery)
	if err != nil {
		rc.Close()
		c.Close()
		return nil, err
	}
	life, cancel := context.WithCancel(context.Background())
	return &pushRuntime{cfg: cfg.Push, owner: owner, registry: r, client: c, directory: d, rpcClient: rc, life: life, cancel: cancel}, nil
}
func (p *pushRuntime) playerOptions(send func(uint64, *fw.Envelope) error) *coreplayer.PushOptions {
	return &coreplayer.PushOptions{Registry: p.registry, Directory: p.directory, Guard: p.owner, NodeID: p.owner.NodeID(), Send: send, Healthy: p.directory.Healthy}
}
func (p *pushRuntime) notifications() *coreplayer.NotificationOptions {
	return &coreplayer.NotificationOptions{Registry: p.registry, Context: p.life, Timeout: p.cfg.Timeout, MaxMessages: p.cfg.MaxMessages, MaxBytes: p.cfg.MaxBytes, Send: func(ctx context.Context, key ownership.Key, m notification.Message) error {
		if p.sender == nil {
			return notification.ErrDisabled
		}
		return p.sender.SendEncoded(ctx, key, m)
	}}
}
func (p *pushRuntime) attach(receiver notification.Receiver, max uint32, commandHandler *commandrpc.Handler, command config.CommandOptions) error {
	sender, err := notification.New(notification.Options{Registry: p.registry, Directory: p.directory, Locator: p.owner, Local: receiver, Forwarder: p.rpcClient, NodeID: p.owner.NodeID(), Timeout: p.cfg.Timeout, MaxInFlight: p.cfg.MaxInFlight})
	if err != nil {
		return err
	}
	p.sender = sender
	handler, err := rpc.NewHandler(receiver, rpc.ServerOptions{Key: p.cfg.RPCKey, MaxBytes: commandMaxBytes(int(max)+256, command), MaxInFlight: p.cfg.MaxInFlight, Timeout: commandTimeout(p.cfg.Timeout, command)})
	if err != nil {
		return err
	}
	p.handler = handler
	p.commandHandler = commandHandler
	p.grpcStopped = make(chan struct{})
	p.grpcForceStopped = make(chan struct{})
	return nil
}
func (p *pushRuntime) start(reconcile func(context.Context, int) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started {
		return errors.New("push already started")
	}
	p.started = true
	ln, err := net.Listen("tcp", p.cfg.RPCAddr)
	if err != nil {
		return err
	}
	var tlsConfig *tls.Config
	if p.cfg.RPCCert != "" {
		pair, err := tls.LoadX509KeyPair(p.cfg.RPCCert, p.cfg.RPCPrivateKey)
		if err != nil {
			ln.Close()
			return err
		}
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
	}
	methods := []string(nil)
	if p.commandHandler != nil {
		methods = append(methods, fw.PlayerCommandService_Execute_FullMethodName)
	}
	p.grpc, err = p.handler.NewServerWithMethods(tlsConfig, methods...)
	if err != nil {
		_ = ln.Close()
		return err
	}
	if p.commandHandler != nil {
		if err = p.commandHandler.Register(p.grpc); err != nil {
			p.grpc.Stop()
			_ = ln.Close()
			return err
		}
	}
	p.wg.Go(func() {
		if err := p.grpc.Serve(ln); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			p.cancel()
		}
	})
	if err = p.directory.Start(p.life, discovery.Node{ID: p.owner.NodeID(), Address: p.cfg.RPCAdvertise, Protocol: discovery.ProtocolGRPC}); err != nil {
		return err
	}
	p.wg.Go(func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-p.life.Done():
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(p.life, p.cfg.Timeout)
				_ = reconcile(ctx, 32)
				cancel()
			}
		}
	})
	return nil
}

// stopAdmission 在数据库/归属清理前停止新的内部投递。
func (p *pushRuntime) stopAdmission() {
	if p.sender != nil {
		p.sender.StopAdmission()
	}
	if p.handler != nil {
		p.handler.StopAdmission()
	}
}
func (p *pushRuntime) drain(ctx context.Context) error {
	p.stopAdmission()
	var errs []error
	if p.sender != nil {
		errs = append(errs, p.sender.Drain(ctx))
	}
	if p.grpc != nil {
		p.grpcStopOnce.Do(func() { go func() { p.grpc.GracefulStop(); close(p.grpcStopped) }() })
		select {
		case <-p.grpcStopped:
		case <-ctx.Done():
			p.forceStop()
			errs = append(errs, ctx.Err())
		}
	}
	if p.handler != nil {
		errs = append(errs, p.handler.Drain(ctx))
	}
	if p.commandHandler != nil {
		errs = append(errs, p.commandHandler.Drain(ctx))
	}
	return errors.Join(errs...)
}

// forceStop 不在调用方执行 Stop：grpc-go 的 GracefulStop 可能持锁等待业务回调，
// 同步 Stop 会让有截止时间的 drain 也被阻塞。真正完成由 close 等待。
func (p *pushRuntime) forceStop() {
	p.grpcForceOnce.Do(func() { go func() { p.grpc.Stop(); close(p.grpcForceStopped) }() })
}

func (p *pushRuntime) close() {
	p.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if p.grpc != nil {
		p.forceStop()
		<-p.grpcForceStopped
	}
	_ = p.directory.Close(ctx)
	p.wg.Wait()
	p.rpcClient.Close()
	_ = p.client.Close()
}

// Start 先启动内部通信与目录，再开放游戏 TCP；失败统一关闭本次构造的资源。
func (a *App) Start() error {
	a.startMu.Lock()
	if a.startAttempted {
		a.startMu.Unlock()
		return errors.New("application already started")
	}
	if a.shutdownAsked {
		a.startMu.Unlock()
		return errors.New("application already shutting down")
	}
	a.startAttempted = true
	done := make(chan struct{})
	a.startDone = done
	a.startMu.Unlock()
	var startErr error
	if a.push != nil {
		startErr = a.push.start(a.players.ReconcileRoutes)
	}
	if startErr == nil && a.scene != nil {
		startErr = a.scene.start()
	}
	if startErr == nil {
		startErr = a.Server.Start()
	}
	if startErr == nil && a.commands != nil {
		startErr = a.commands.start()
	}
	close(done)
	if startErr != nil {
		_ = a.Shutdown(context.Background())
		return startErr
	}
	return nil
}

// Send 给指定在线玩家发送消息；成功只表示目标连接队列接纳。
func (a *App) Send(ctx context.Context, key ownership.Key, command uint32, msg proto.Message) error {
	if a.push == nil {
		return notification.ErrDisabled
	}
	return a.push.sender.Send(ctx, key, command, msg)
}
