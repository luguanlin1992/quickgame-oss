package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"example.local/demo/internal/game/state"
	demoplayer "example.local/demo/internal/player"
	coreplayer "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	commandredis "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd/redis"
	core "github.com/luguanlin1992/quickgame-oss/QuickGameCore/server"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
	redis "github.com/redis/go-redis/v9"
)

type lifecycleWorkerStub struct {
	startErr error
	started  atomic.Bool
	stopped  atomic.Bool
	draining chan struct{}
	release  chan struct{}
}

func (w *lifecycleWorkerStub) Start(context.Context) error {
	w.started.Store(true)
	return w.startErr
}
func (w *lifecycleWorkerStub) StopAdmission() { w.stopped.Store(true) }
func (w *lifecycleWorkerStub) Drain(context.Context) error {
	if w.draining != nil {
		close(w.draining)
		<-w.release
	}
	return nil
}

func TestCommandsPartialStartFailure(t *testing.T) {
	want := errors.New("worker start failed")
	w := &lifecycleWorkerStub{startErr: want}
	c := &commandRuntime{worker: w}
	if err := c.start(); !errors.Is(err, want) {
		t.Fatalf("start error = %v", err)
	}
	if c.ready.Load() {
		t.Fatal("部分启动失败后仍报告 ready")
	}
}

func TestCommandsShutdownPending(t *testing.T) {
	w := &lifecycleWorkerStub{draining: make(chan struct{}), release: make(chan struct{})}
	c := &commandRuntime{worker: w}
	done := make(chan error, 1)
	go func() { done <- c.drain(context.Background()) }()
	select {
	case <-w.draining:
	case <-time.After(time.Second):
		t.Fatal("未开始等待 worker 退出")
	}
	if !w.stopped.Load() {
		t.Fatal("停机未关闭领取准入")
	}
	select {
	case err := <-done:
		t.Fatalf("已领取任务仍在运行时提前返回: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(w.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCommandsRedisOutage(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	client := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1, DialTimeout: 20 * time.Millisecond, ReadTimeout: 20 * time.Millisecond, WriteTimeout: 20 * time.Millisecond})
	defer client.Close()
	queue, err := commandredis.NewQueue(client, commandredis.Options{Namespace: "test-outage", Group: "game", MaxEntries: 2, MaxFailedEntries: 2, MaxBodyBytes: 1024, ReadBlock: time.Millisecond, ClaimIdle: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	message := playercmd.Message{Version: playercmd.Version, Source: ownership.Key{RealmID: 1, PlayerID: 1}, Target: ownership.Key{RealmID: 1, PlayerID: 2}, Command: playercmd.InternalCommandMin, OperationID: "stable-id", CreatedAt: time.Now().UTC(), Body: []byte{1}}
	if _, err := queue.Submit(context.Background(), message); !errors.Is(err, playercmd.ErrResultUnknown) {
		t.Fatalf("Redis outage Submit = %v, want ResultUnknown", err)
	}
}

func TestCommandsShutdownBeforeStartRejectsLateStart(t *testing.T) {
	cfg := settings(t)
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = a.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err = a.Start(); err == nil {
		t.Fatal("Shutdown-before-Start 后仍允许启动")
	}
}

type activationHealthProbe struct{ healthy atomic.Bool }

func (d *activationHealthProbe) Healthy() bool { return d != nil && d.healthy.Load() }

type commandIdleOwnerProbe struct{}

func (commandIdleOwnerProbe) NodeID() string { return "activation-test" }
func (commandIdleOwnerProbe) TryAcquireIdle(context.Context, ownership.Key) (ownership.Token, error) {
	return ownership.Token{}, nil
}

func TestCommandActivationAdmissionTracksDirectoryAndStopsOneWay(t *testing.T) {
	worker := &lifecycleWorkerStub{}
	c := &commandRuntime{worker: worker, registry: playercmd.NewRegistry[state.Player](64)}
	directory := &activationHealthProbe{}
	directory.healthy.Store(true)
	opts := &coreplayer.Options[state.Player]{}
	c.playerOption(commandIdleOwnerProbe{}, directory)(opts)
	if opts.IdleActivationAllowed == nil || opts.IdleActivationAllowed() {
		t.Fatal("attach/start 前的离线激活没有默认关闭")
	}
	if err := c.start(); err != nil {
		t.Fatalf("healthy startup failed: %v", err)
	}
	if !opts.IdleActivationAllowed() {
		t.Fatal("目录健康且 runtime ready 后仍禁止激活")
	}
	directory.healthy.Store(false)
	if opts.IdleActivationAllowed() {
		t.Fatal("目录不健康时仍允许离线激活")
	}
	directory.healthy.Store(true)
	c.stopAdmission()
	if opts.IdleActivationAllowed() {
		t.Fatal("停止接纳后仍允许离线激活")
	}
	if err := c.start(); !errors.Is(err, playercmd.ErrDraining) {
		t.Fatalf("stop 后迟到 Start() = %v, want ErrDraining", err)
	}
	if c.activationAllowed(nil) {
		t.Fatal("目录引用未知时允许离线激活")
	}
}

func TestCommandsStartStopActivationGateIsOneWayUnderRace(t *testing.T) {
	for i := 0; i < 32; i++ {
		worker := &lifecycleWorkerStub{}
		c := &commandRuntime{worker: worker}
		started := make(chan struct{})
		stopped := make(chan struct{})
		go func() {
			_ = c.start()
			close(started)
		}()
		go func() {
			c.stopAdmission()
			close(stopped)
		}()
		<-started
		<-stopped
		if !c.stopped.Load() || c.ready.Load() || !worker.stopped.Load() {
			t.Fatalf("iteration %d reopened activation after stop: stopped=%v ready=%v workerStopped=%v", i, c.stopped.Load(), c.ready.Load(), worker.stopped.Load())
		}
	}
}

type renewalProbe struct {
	renewed  atomic.Int64
	released atomic.Bool
}

func (o *renewalProbe) Renew(context.Context) error   { o.renewed.Add(1); return nil }
func (o *renewalProbe) Release(context.Context) error { o.released.Store(true); return nil }
func (o *renewalProbe) NodeID() string                { return "command-lifecycle-test" }

type flushProbePlayers struct {
	*demoplayer.Service
	entered         chan struct{}
	release         chan struct{}
	flushContextErr chan error
}

func (p *flushProbePlayers) FlushAll(ctx context.Context) error {
	p.flushContextErr <- ctx.Err()
	close(p.entered)
	<-p.release
	return nil
}

type timeoutWorkerStub struct {
	firstDrain chan struct{}
	release    chan struct{}
	calls      atomic.Int32
	started    atomic.Bool
}

func (w *timeoutWorkerStub) Start(context.Context) error { w.started.Store(true); return nil }
func (w *timeoutWorkerStub) StopAdmission()              {}
func (w *timeoutWorkerStub) Drain(ctx context.Context) error {
	if !w.started.Load() {
		return nil
	}
	if w.calls.Add(1) == 1 {
		close(w.firstDrain)
		select {
		case <-w.release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	<-w.release
	return nil
}

func TestTimeoutWorkerStubDrainBeforeStartReturns(t *testing.T) {
	w := &timeoutWorkerStub{firstDrain: make(chan struct{}), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- w.Drain(context.Background()) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("pre-start Drain() = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("未启动 worker 的 Drain 不应等待 release")
	}
}

func TestCommandsShutdownKeepsLeaseUntilFlush(t *testing.T) {
	cfg := settings(t)
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	probe := &renewalProbe{}
	players := &flushProbePlayers{Service: a.players, entered: make(chan struct{}), release: make(chan struct{}), flushContextErr: make(chan error, 1)}
	releaseSave := sync.OnceFunc(func() { close(players.release) })
	defer releaseSave()
	a.Server, err = core.New(core.Options{
		Players: players, Logger: a.log, TCPAddr: cfg.TCPAddr, HTTPAddr: cfg.HTTPAddr,
		SweepInterval: time.Second, Ownership: probe, RenewInterval: 5 * time.Millisecond,
		Transport: transport.Options{MaxFrameBytes: cfg.MaxFrameBytes, MaxConnections: cfg.MaxConnections,
			OutboundMessages: cfg.OutboundMessages, OutboundBytes: cfg.OutboundBytes, RequestsPerSecond: cfg.RequestsPerSecond,
			RequestBurst: cfg.RequestBurst, HandshakeTimeout: cfg.HandshakeTimeout, IdleTimeout: cfg.IdleTimeout,
			WriteTimeout: cfg.WriteTimeout, RequestTimeout: cfg.RequestTimeout},
	})
	if err != nil {
		t.Fatal(err)
	}
	worker := &timeoutWorkerStub{firstDrain: make(chan struct{}), release: make(chan struct{})}
	a.commands = &commandRuntime{worker: worker}
	if err = a.Start(); err != nil {
		t.Fatal(err)
	}
	shutdown := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	go func() { shutdown <- a.Shutdown(ctx) }()
	select {
	case <-worker.firstDrain:
	case <-time.After(time.Second):
		t.Fatal("停机未排空命令 worker")
	}
	if err = <-shutdown; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("短预算 Shutdown() = %v", err)
	}
	select {
	case <-players.entered:
		t.Fatal("worker 仍在运行时已推进到核心保存")
	default:
	}
	close(worker.release)
	select {
	case <-players.entered:
	case <-time.After(time.Second):
		t.Fatal("停机未进入保存阶段")
	}
	if flushErr := <-players.flushContextErr; flushErr != nil {
		t.Fatalf("最终保存收到已过期 context: %v", flushErr)
	}
	before := probe.renewed.Load()
	time.Sleep(20 * time.Millisecond)
	if probe.released.Load() || probe.renewed.Load() <= before {
		releaseSave()
		t.Fatal("玩家保存期间已释放归属或停止续租")
	}
	releaseSave()
	select {
	case <-a.closed:
	case <-time.After(time.Second):
		t.Fatal("保存完成后停机未结束")
	}
	if !probe.released.Load() {
		t.Fatal("保存完成后没有释放归属")
	}
}
