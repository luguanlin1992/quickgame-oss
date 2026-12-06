package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"example.local/demo/internal/game/social"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/platform/config"
	"example.local/demo/internal/player"
	"example.local/demo/internal/storage/postgres"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	coreplayer "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	commandredis "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd/redis"
	commandrpc "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd/rpc"
	redis "github.com/redis/go-redis/v9"
)

const commandGroup = "game"

// commandRuntime 持有 Redis 与命令消费生命周期；Directory 和 PostgreSQL owner 由 push/App 借用。
type commandRuntime struct {
	cfg         config.CommandOptions
	client      *redis.Client
	queue       *commandredis.Queue
	registry    *playercmd.Registry[state.Player]
	sender      playercmd.Sender
	router      *playercmd.Router
	worker      commandWorkerLifecycle
	activation  *activationObserver
	handler     *commandrpc.Handler
	rpcClient   *commandrpc.Client
	life        context.Context
	cancel      context.CancelFunc
	ready       atomic.Bool
	stopped     atomic.Bool
	startStopMu sync.Mutex // 将 Start 与单向停止准入线性化。
	once        sync.Once
}

// commandWorkerLifecycle 仅抽出命令 worker 的单向启停接口，便于验证部分启动失败与停机等待。
type commandWorkerLifecycle interface {
	Start(context.Context) error
	StopAdmission()
	Drain(context.Context) error
}

// activationObserver 只统计路由发起的离线激活尝试与成功次数，不把活动玩家投递算作激活。
type activationObserver struct {
	inner     playercmd.Activator
	attempts  atomic.Uint64
	succeeded atomic.Uint64
}

func (a *activationObserver) ActivateIdle(ctx context.Context, key ownership.Key) (ownership.Token, error) {
	a.attempts.Add(1)
	token, err := a.inner.ActivateIdle(ctx, key)
	if err == nil {
		a.succeeded.Add(1)
	}
	return token, err
}

// newCommandRuntime 在禁用时不接触 Redis；启用时完成真实连通性和消费组校验后才返回。
func newCommandRuntime(cfg config.Config, owner *postgres.Coordinator) (*commandRuntime, error) {
	if !cfg.Commands.Enabled {
		return nil, nil
	}
	if owner == nil || !cfg.Push.Enabled() {
		return nil, errors.New("player commands require database ownership and internal RPC")
	}
	parsed, err := redis.ParseURL(cfg.Commands.RedisURL)
	if err != nil {
		return nil, errors.New("invalid player command Redis URL")
	}
	// Queue 依赖禁用 go-redis 自动重试，避免已执行的写脚本被透明重放。
	parsed.MaxRetries = -1
	parsed.ContextTimeoutEnabled = true
	networkTimeout := maxDuration(cfg.Commands.EnqueueTimeout, cfg.Commands.DeliveryTimeout, cfg.Commands.ReadBlock) + time.Second
	parsed.DialTimeout = networkTimeout
	parsed.ReadTimeout = networkTimeout
	parsed.WriteTimeout = networkTimeout
	client := redis.NewClient(parsed)
	rollback := true
	defer func() {
		if rollback {
			_ = client.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), cfg.Commands.EnqueueTimeout)
	defer cancel()
	if err = client.Ping(ctx).Err(); err != nil {
		return nil, errors.New("player command Redis is unavailable")
	}
	queue, err := commandredis.NewQueue(client, commandredis.Options{
		Namespace: cfg.Commands.Namespace, Group: commandGroup, MaxEntries: int64(cfg.Commands.MaxMessages),
		MaxFailedEntries: int64(cfg.Commands.MaxFailedMessages), MaxBodyBytes: cfg.Commands.MaxBodyBytes,
		ReadBlock: cfg.Commands.ReadBlock, ClaimIdle: cfg.Commands.ClaimIdle,
	})
	if err != nil {
		return nil, fmt.Errorf("configure player command queue: %w", err)
	}
	if err = queue.Initialize(ctx); err != nil {
		return nil, errors.New("initialize player command queue")
	}
	life, stop := context.WithCancel(context.Background())
	runtime := &commandRuntime{cfg: cfg.Commands, client: client, queue: queue, registry: playercmd.NewRegistry[state.Player](cfg.Commands.MaxBodyBytes), sender: queue, life: life, cancel: stop}
	if err = social.RegisterCommands(runtime.registry); err != nil {
		return nil, fmt.Errorf("register social player command: %w", err)
	}
	rollback = false
	return runtime, nil
}

// playerOption 将内部命令依赖注入客户端复用的同一玩家 actor 与工作副本。
func (c *commandRuntime) playerOption(owner interface {
	ownership.IdleAcquirer
	NodeID() string
}, directory interface{ Healthy() bool }) player.Option {
	return func(o *coreplayer.Options[state.Player]) {
		o.Internal = c.registry
		o.IdleOwnership = owner
		o.NodeID = owner.NodeID()
		o.IdleActivationAllowed = func() bool { return c.activationAllowed(directory) }
		o.Submissions = &coreplayer.SubmissionOptions{Sender: c.sender, Context: c.life, Timeout: c.cfg.EnqueueTimeout, MaxBodyBytes: c.cfg.MaxBodyBytes}
	}
}

// activationAllowed 在 attach、worker 启动、目录健康且未停止接纳前始终拒绝离线归属获取。
func (c *commandRuntime) activationAllowed(directory interface{ Healthy() bool }) bool {
	return c != nil && directory != nil && c.ready.Load() && !c.stopped.Load() && directory.Healthy()
}

// attach 在玩家服务创建后，把路由与认证 RPC 绑定到共享目录和归属协调器。
func (c *commandRuntime) attach(local playercmd.Receiver, directory discovery.Directory, owner *postgres.Coordinator, push config.PushConfig, tlsConfig *tls.Config) error {
	if c == nil {
		return nil
	}
	activator, ok := local.(playercmd.Activator)
	if !ok {
		return errors.New("player service does not support idle activation")
	}
	var err error
	c.registry.Freeze()
	c.rpcClient, err = commandrpc.NewClient(commandrpc.ClientOptions{Key: push.RPCKey, MaxBytes: commandRPCBudget(c.cfg), Timeout: c.cfg.DeliveryTimeout, TLS: tlsConfig})
	if err != nil {
		return err
	}
	c.activation = &activationObserver{inner: activator}
	c.router, err = playercmd.NewRouter(playercmd.RouterOptions{Directory: directory, Locator: owner, Local: local, Activator: c.activation, Forwarder: c.rpcClient, NodeID: owner.NodeID(), Timeout: c.cfg.DeliveryTimeout})
	if err != nil {
		return err
	}
	c.worker, err = playercmd.NewWorker(c.queue, c.router, playercmd.WorkerOptions{
		ConsumerPrefix: owner.NodeID(), Concurrency: c.cfg.Workers, BatchSize: c.cfg.BatchSize,
		AttemptTimeout: c.cfg.DeliveryTimeout, RetryMin: c.cfg.RetryMin, RetryMax: c.cfg.RetryMax,
		MaxAttempts: c.cfg.MaxAttempts, MaxAge: c.cfg.MaxAge,
	})
	if err != nil {
		return err
	}
	c.handler, err = commandrpc.NewHandler(commandrpc.ServerOptions{Key: push.RPCKey, Receiver: local, MaxBytes: commandRPCBudget(c.cfg), MaxInFlight: push.MaxInFlight, Timeout: c.cfg.DeliveryTimeout})
	return err
}

// start 仅在内部 listener、节点目录和玩家 owner 续租均启动后运行消费者。
func (c *commandRuntime) start() error {
	if c == nil {
		return nil
	}
	c.startStopMu.Lock()
	defer c.startStopMu.Unlock()
	if c.stopped.Load() {
		return playercmd.ErrDraining
	}
	if c.worker == nil {
		return errors.New("player command runtime is not attached")
	}
	if err := c.worker.Start(c.life); err != nil {
		return err
	}
	c.ready.Store(true)
	return nil
}

func (c *commandRuntime) healthy() bool {
	if c == nil {
		return true
	}
	if !c.ready.Load() || c.stopped.Load() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	return c.client.Ping(ctx).Err() == nil
}

func (c *commandRuntime) stats() map[string]any {
	if c == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	queueStats, err := c.queue.Stats(ctx)
	if err != nil {
		return map[string]any{"ready": false, "queue_error": "unavailable"}
	}
	return map[string]any{
		"ready": c.healthy(), "queued": queueStats.Queued, "failed": queueStats.Failed,
		"pending": queueStats.Pending, "oldest_pending_ms": queueStats.OldestPendingAge.Milliseconds(),
		"accepted": queueStats.Accepted, "result_unknown": queueStats.ResultUnknown, "busy": queueStats.Busy,
		"max_messages": c.cfg.MaxMessages, "max_failed_messages": c.cfg.MaxFailedMessages,
		"activation_attempts": c.activation.attempts.Load(), "activation_succeeded": c.activation.succeeded.Load(),
		"deduplication_metric_available": false,
	}
}

func (c *commandRuntime) stopAdmission() {
	if c == nil {
		return
	}
	c.startStopMu.Lock()
	defer c.startStopMu.Unlock()
	c.stopped.Store(true)
	c.ready.Store(false)
	if c.worker != nil {
		c.worker.StopAdmission()
	}
}

func (c *commandRuntime) drain(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.stopAdmission()
	if c.worker == nil {
		return nil
	}
	return c.worker.Drain(ctx)
}

// close 仅在 worker 退出、player flush 与 ownership release 完成后关闭借出的客户端资源。
func (c *commandRuntime) close() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		c.stopAdmission()
		if c.cancel != nil {
			c.cancel()
		}
		if c.worker != nil {
			_ = c.worker.Drain(context.Background())
		}
		if c.handler != nil {
			_ = c.handler.Drain(context.Background())
		}
		if c.rpcClient != nil {
			_ = c.rpcClient.Close()
		}
		if c.client != nil {
			_ = c.client.Close()
		}
	})
}

func commandRPCBudget(c config.CommandOptions) int {
	return c.MaxBodyBytes + 512 // request envelope、protobuf tags 与内部身份字段的固定预算。
}

func commandTimeout(push time.Duration, command config.CommandOptions) time.Duration {
	if command.Enabled && command.DeliveryTimeout > push {
		return command.DeliveryTimeout
	}
	return push
}

func maxDuration(values ...time.Duration) time.Duration {
	var result time.Duration
	for _, value := range values {
		if value > result {
			result = value
		}
	}
	return result
}

func commandMaxBytes(push int, command config.CommandOptions) int {
	if command.Enabled && commandRPCBudget(command) > push {
		return commandRPCBudget(command)
	}
	return push
}

var _ playercmd.Executor = (*playercmd.Router)(nil)
var _ playercmd.Activator = (*player.Service)(nil)
var _ playercmd.Sender = (*commandredis.Queue)(nil)
