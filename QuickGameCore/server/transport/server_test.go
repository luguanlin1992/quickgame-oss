package transport

import (
	"context"
	"errors"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"
)

func testOptions() Options {
	return Options{MaxFrameBytes: 1024, MaxConnections: 4, OutboundMessages: 2, OutboundBytes: 2048, RequestsPerSecond: 100, RequestBurst: 100, HandshakeTimeout: time.Second, IdleTimeout: time.Second, WriteTimeout: time.Second, RequestTimeout: time.Second}
}
func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func ping(id uint64) *frameworkv1.Envelope {
	return &frameworkv1.Envelope{ProtocolVersion: 1, Command: uint32(2), RequestId: id, Kind: frameworkv1.Kind_KIND_REQUEST}
}
func echo(_ context.Context, _ *session.Session, req *frameworkv1.Envelope) *frameworkv1.Envelope {
	return &frameworkv1.Envelope{ProtocolVersion: 1, Command: req.Command, RequestId: req.RequestId, Kind: frameworkv1.Kind_KIND_RESPONSE}
}

func start(t *testing.T, opts Options, h Handler) (*Server, net.Conn, <-chan error) {
	t.Helper()
	s, err := New(opts, h, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ln) }()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	t.Cleanup(func() {
		conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.Drain(ctx)
	})
	return s, conn, done
}

func TestFramesAndDuplicateRequestID(t *testing.T) {
	_, conn, _ := start(t, testOptions(), echo)
	for _, tt := range []struct {
		id   uint64
		code uint32
	}{{1, uint32(frameworkv1.Code_CODE_OK)}, {1, uint32(frameworkv1.Code_CODE_BAD_REQUEST)}, {2, uint32(frameworkv1.Code_CODE_OK)}} {
		if err := wire.Write(conn, ping(tt.id), 1024); err != nil {
			t.Fatal(err)
		}
		res, err := wire.Read(conn, 1024)
		if err != nil || res.Code != tt.code || res.RequestId != tt.id {
			t.Fatalf("%v %v", res, err)
		}
	}
}

func TestDrainDeliversInFlightResponse(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	s, conn, serveDone := start(t, testOptions(), func(ctx context.Context, sess *session.Session, req *frameworkv1.Envelope) *frameworkv1.Envelope {
		close(entered)
		<-release
		return echo(ctx, sess, req)
	})
	if err := wire.Write(conn, ping(1), 1024); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("handler not entered")
	}
	drained := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		drained <- s.Drain(ctx)
	}()
	// listener 关闭是停止接收新工作的可观测屏障。
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("listener not closed")
	}
	close(release)
	res, err := wire.Read(conn, 1024)
	if err != nil || res.RequestId != 1 {
		t.Fatalf("%v %v", res, err)
	}
	if err := <-drained; err != nil {
		t.Fatal(err)
	}
	if _, err := wire.Read(conn, 1024); !errors.Is(err, io.EOF) {
		t.Fatalf("got %v", err)
	}
}

func TestHandshakeTimeoutClosesIdleConnection(t *testing.T) {
	opts := testOptions()
	opts.HandshakeTimeout = 20 * time.Millisecond
	_, conn, _ := start(t, opts, echo)
	if _, err := wire.Read(conn, 1024); err == nil {
		t.Fatal("idle connection survived")
	}
}

func TestOutboundByteBudget(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	opts := testOptions()
	opts.OutboundBytes = 40 // 单帧 34 字节，可容纳一条但不能容纳两条。
	p := newPeer(left, 1, opts)
	msg := echo(context.Background(), p.session, ping(1))
	msg.Body = make([]byte, 20)
	if err := p.enqueue(msg); err != nil {
		t.Fatal(err)
	}
	if err := p.enqueue(msg); !errors.Is(err, ErrBackpressure) {
		t.Fatalf("got %v", err)
	}
}

func TestRequestRateLimit(t *testing.T) {
	opts := testOptions()
	opts.RequestBurst = 1
	opts.RequestsPerSecond = 1
	_, conn, _ := start(t, opts, echo)
	for id := uint64(1); id <= 2; id++ {
		if err := wire.Write(conn, ping(id), 1024); err != nil {
			t.Fatal(err)
		}
		res, err := wire.Read(conn, 1024)
		if err != nil {
			t.Fatal(err)
		}
		if id == 2 && res.Code != uint32(frameworkv1.Code_CODE_RATE_LIMITED) {
			t.Fatalf("%v", res)
		}
	}
}

func TestConnectionLimit(t *testing.T) {
	opts := testOptions()
	opts.MaxConnections = 1
	s, conn, _ := start(t, opts, echo)
	if err := wire.Write(conn, ping(1), 1024); err != nil {
		t.Fatal(err)
	}
	if _, err := wire.Read(conn, 1024); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	addr := s.listener.Addr().String()
	s.mu.Unlock()
	second, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	second.SetReadDeadline(time.Now().Add(time.Second))
	var one [1]byte
	if _, err := second.Read(one[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("extra connection was not rejected: %v", err)
	}
	if stats := s.Stats(); stats.Connections != 1 || stats.Rejected != 1 {
		t.Fatalf("%+v", stats)
	}
}

func TestDrainDeadlineCancelsHandler(t *testing.T) {
	entered := make(chan struct{})
	s, conn, _ := start(t, testOptions(), func(ctx context.Context, sess *session.Session, req *frameworkv1.Envelope) *frameworkv1.Envelope {
		close(entered)
		<-ctx.Done()
		return echo(ctx, sess, req)
	})
	if err := wire.Write(conn, ping(1), 1024); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("handler not entered")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Drain(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	final, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if err := s.Drain(final); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidRequestsStillConsumeRateBudget(t *testing.T) {
	opts := testOptions()
	opts.RequestBurst = 1
	opts.RequestsPerSecond = 1
	_, conn, _ := start(t, opts, echo)
	invalid := ping(1)
	invalid.ProtocolVersion = 99
	if err := wire.Write(conn, invalid, 1024); err != nil {
		t.Fatal(err)
	}
	if res, err := wire.Read(conn, 1024); err != nil || res.Code != uint32(frameworkv1.Code_CODE_BAD_REQUEST) {
		t.Fatalf("%v %v", res, err)
	}
	if err := wire.Write(conn, ping(2), 1024); err != nil {
		t.Fatal(err)
	}
	if res, err := wire.Read(conn, 1024); err != nil || res.Code != uint32(frameworkv1.Code_CODE_RATE_LIMITED) {
		t.Fatalf("rate limit bypass: %v %v", res, err)
	}
}

func TestConnectionExitClosesSession(t *testing.T) {
	for _, drain := range []bool{false, true} {
		observed := make(chan *session.Session, 1)
		s, c, _ := start(t, testOptions(), func(ctx context.Context, sess *session.Session, req *frameworkv1.Envelope) *frameworkv1.Envelope {
			observed <- sess
			return echo(ctx, sess, req)
		})
		if err := wire.Write(c, ping(1), 1024); err != nil {
			t.Fatal(err)
		}
		if _, err := wire.Read(c, 1024); err != nil {
			t.Fatal(err)
		}
		sess := <-observed
		if !drain {
			c.Close()
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		if err := s.Drain(ctx); err != nil {
			t.Fatal(err)
		}
		cancel()
		if _, closed := sess.ClosedAt(); !closed {
			t.Fatal("exit not published")
		}
	}
}
