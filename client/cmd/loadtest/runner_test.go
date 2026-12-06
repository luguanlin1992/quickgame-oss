package main

import (
	"context"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire/clientwire"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"example.local/demo/internal/app"
	"example.local/demo/internal/platform/config"
)

func testOptions() options {
	return options{addr: "127.0.0.1:9000", key: strings.Repeat("k", 32), realm: 1, startPlayer: 1000000, clients: 4, ramp: 100, duration: 150 * time.Millisecond, interval: 10 * time.Millisecond, timeout: time.Second, reportEvery: time.Second, scenario: "ping"}
}

func startServer(t *testing.T, configure ...func(*config.Config)) string {
	t.Helper()
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("k", 32))
	t.Setenv("GAME_DATABASE_URL", "")
	t.Setenv("GAME_DATA_FILE", "")
	t.Setenv("GAME_TCP_ADDR", "127.0.0.1:0")
	t.Setenv("GAME_HTTP_ADDR", "127.0.0.1:0")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range configure {
		change(&cfg)
	}
	a, err := app.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := a.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return a.TCPAddr().String()
}

// 重用玩家身份会导致旧连接失效；两种场景都必须让全部独立玩家保压至结束。
func TestIndependentClients(t *testing.T) {
	for _, scenario := range []string{"ping", "counter"} {
		t.Run(scenario, func(t *testing.T) {
			o := testOptions()
			o.addr = startServer(t)
			o.scenario = scenario
			r, err := runLoad(context.Background(), o, nil)
			if err != nil {
				t.Fatal(err)
			}
			if r.Attempted != 4 || r.LoggedIn != 4 || r.OnlineAtStop != 4 || r.Online != 0 || r.PeakOnline != 4 || r.LoginFailed != 0 || r.Failed != 0 || r.Disconnected != 0 || r.Succeeded < 4 {
				t.Fatalf("unexpected report: %+v", r)
			}
			if r.HoldSeconds < o.duration.Seconds() || r.P95Millis <= 0 {
				t.Fatalf("missing measurement: %+v", r)
			}
		})
	}
}

func TestLoginFailuresAreNotOnline(t *testing.T) {
	o := testOptions()
	o.addr = startServer(t)
	o.key = strings.Repeat("x", 32)
	r, err := runLoad(context.Background(), o, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.LoginFailed != 4 || r.LoggedIn != 0 || r.PeakOnline != 0 || r.Errors["login:CODE_UNAUTHENTICATED"] != 4 {
		t.Fatalf("%+v", r)
	}
}

// 对端接受 TCP 后不响应登录；取消必须立即解除读取阻塞，不能等待请求超时。
func TestCancelBlockedLogin(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, e := ln.Accept()
		if e == nil {
			accepted <- c
		}
	}()
	o := testOptions()
	o.addr = ln.Addr().String()
	o.clients = 1
	o.timeout = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := runLoad(ctx, o, nil); done <- e }()
	select {
	case c := <-accepted:
		defer c.Close()
	case <-time.After(time.Second):
		t.Fatal("no connection")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not close connection")
	}
}

func TestOptionsRejectInvalidLoad(t *testing.T) {
	for _, mutate := range []func(*options){
		func(o *options) { o.clients = 0 }, func(o *options) { o.ramp = 0 }, func(o *options) { o.interval = 0 }, func(o *options) { o.duration = 0 }, func(o *options) { o.timeout = 0 }, func(o *options) { o.startPlayer = int64(^uint64(0) >> 1) }, func(o *options) { o.scenario = "buy" }, func(o *options) { o.addr = "192.0.2.1:9000" },
	} {
		o := testOptions()
		mutate(&o)
		if o.validate() == nil {
			t.Fatalf("accepted invalid options: %+v", o)
		}
	}
}

func TestLatencyHistogram(t *testing.T) {
	s := newMetrics()
	for i := 0; i < 95; i++ {
		s.request(time.Millisecond, nil, false)
	}
	for i := 0; i < 5; i++ {
		s.request(100*time.Millisecond, nil, false)
	}
	r := s.snapshot(time.Second)
	if r.P95Millis != 1 || r.P99Millis != 100 || r.Succeeded != 100 {
		t.Fatalf("%+v", r)
	}
}

// 空闲断线必须在下一个请求之前被发现，不能误报为保压成功。
func TestDetectIdleDisconnect(t *testing.T) {
	o := testOptions()
	o.clients = 1
	o.interval = time.Second
	o.duration = 200 * time.Millisecond
	o.addr = startServer(t, func(c *config.Config) { c.IdleTimeout = 30 * time.Millisecond })
	r, err := runLoad(context.Background(), o, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.LoggedIn != 1 || r.OnlineAtStop != 0 || r.Disconnected != 1 {
		t.Fatalf("idle disconnect missed: %+v", r)
	}
}

func TestRateLimitedResponsesCountAsFailures(t *testing.T) {
	o := testOptions()
	o.clients = 1
	o.addr = startServer(t, func(c *config.Config) { c.RequestsPerSecond = 1; c.RequestBurst = 1 })
	r, err := runLoad(context.Background(), o, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Failed == 0 || r.Errors["request:CODE_RATE_LIMITED"] != r.Failed || r.Disconnected != 0 || r.OnlineAtStop != 1 {
		t.Fatalf("incorrect rate-limit accounting: %+v", r)
	}
}

// 错误关联不能作为成功统计，否则乱序或串线会掩盖协议问题。
func TestExchangeRejectsWrongRequestID(t *testing.T) {
	c, s := net.Pipe()
	defer c.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer s.Close()
		req, err := wire.Read(s, 256*1024)
		if err != nil {
			return
		}
		_ = wire.Write(s, &frameworkv1.Envelope{ProtocolVersion: 1, Command: req.Command, RequestId: req.RequestId + 1, Kind: frameworkv1.Kind_KIND_RESPONSE}, 256*1024)
	}()
	stream := clientwire.New(c, nil)
	defer stream.Close()
	err := stream.Exchange(1, uint32(gamev1.CommandPing), &gamev1.PingRequest{}, new(gamev1.PingResponse), time.Second)
	if !errors.Is(err, errProtocol) {
		t.Fatalf("wrong request ID accepted: %v", err)
	}
	<-done
}

func TestIdleRejectsUnsolicitedResponse(t *testing.T) {
	c, s := net.Pipe()
	defer s.Close()
	stream := clientwire.New(c, nil)
	defer stream.Close()
	go func() {
		_ = wire.Write(s, &frameworkv1.Envelope{ProtocolVersion: 1, Kind: frameworkv1.Kind_KIND_RESPONSE, RequestId: 99}, 256<<10)
	}()
	if err := stream.Wait(time.Second); !errors.Is(err, errProtocol) {
		t.Fatal(err)
	}
}
