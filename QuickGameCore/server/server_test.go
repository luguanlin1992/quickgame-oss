package server

import (
	"bytes"
	"context"
	"errors"
	"github.com/gorilla/websocket"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
	kcp "github.com/xtaci/kcp-go/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testCommand uint32 = 9001001

type sessionTracker struct {
	Players
	mu  sync.Mutex
	ids []uint64
}

func (s *sessionTracker) ConnectionClosed(sess *session.Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids = append(s.ids, sess.ID())
}
func (s *sessionTracker) ResponseQueued(*session.Session, *fw.Envelope) {}
func (s *sessionTracker) count() int                                    { s.mu.Lock(); defer s.mu.Unlock(); return len(s.ids) }
func (s *sessionTracker) unique() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := map[uint64]bool{}
	for _, id := range s.ids {
		if seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func fixture(t *testing.T, handler func(context.Context, *int, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error)) (Options, *player.Service[int], *auth.Signer) {
	t.Helper()
	a, _ := auth.New([]byte("01234567890123456789012345678901"), 1)
	r := new(dispatch.Router[int])
	if handler == nil {
		handler = func(context.Context, *int, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
			return wrapperspb.Int64(1), nil
		}
	}
	if err := dispatch.Register(r, testCommand, handler); err != nil {
		t.Fatal(err)
	}
	l := slog.New(slog.NewTextHandler(io.Discard, nil))
	p, err := player.New(player.Options[int]{Authenticator: a, Router: r, NewState: func(player.Key) *int { return new(int) }, Runtime: actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 4}, Logger: l})
	if err != nil {
		t.Fatal(err)
	}
	return Options{Players: p, Logger: l, TCPAddr: "127.0.0.1:0", HTTPAddr: "127.0.0.1:0", SweepInterval: time.Second, Transport: transport.Options{MaxFrameBytes: 1024, MaxConnections: 4, OutboundMessages: 4, OutboundBytes: 2048, RequestsPerSecond: 50, RequestBurst: 100, HandshakeTimeout: time.Second, IdleTimeout: time.Second, WriteTimeout: time.Second, RequestTimeout: time.Second}}, p, a
}
func TestShutdownTimeoutKeepsDoneOpen(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	o, p, a := fixture(t, func(context.Context, *int, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
		close(entered)
		<-release
		return wrapperspb.Int64(1), nil
	})
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	ticket, _ := a.Sign(1, time.Now(), time.Minute)
	b, _ := proto.Marshal(&fw.LoginRequest{Ticket: ticket})
	sess := session.New(1)
	if res := p.Handle(context.Background(), sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: 1, RequestId: 1, Body: b}); res.Code != 0 {
		t.Fatal(res)
	}
	go p.Handle(context.Background(), sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: testCommand, RequestId: 2})
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err = s.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown=%v", err)
	}
	select {
	case <-s.Done():
		t.Fatal("Done closed while actor running")
	default:
	}
	close(release)
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("shutdown stuck")
	}
}
func TestStartRollback(t *testing.T) {
	o, _, _ := fixture(t, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	o.HTTPAddr = ln.Addr().String()
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err == nil {
		t.Fatal("occupied address accepted")
	}
	if s.lifecycleDone != nil {
		t.Fatal("maintenance started")
	}
	if err = s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWebSocketOnlyListenerStartsWithoutTCP(t *testing.T) {
	o, _, _ := fixture(t, nil)
	o.TCPAddr = ""
	o.WebSocketAddr = "127.0.0.1:0"
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	if s.TCPAddr() != nil || s.WebSocketAddr() == nil {
		t.Fatalf("TCP=%v WebSocket=%v", s.TCPAddr(), s.WebSocketAddr())
	}
}

func TestWebSocketCarriesOneFramedRequest(t *testing.T) {
	o, _, _ := fixture(t, nil)
	o.TCPAddr = ""
	o.WebSocketAddr = "127.0.0.1:0"
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	c, _, err := websocket.DefaultDialer.Dial("ws://"+s.WebSocketAddr().String()+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var frame bytes.Buffer
	if err = wire.Write(&frame, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, RequestId: 1, Command: testCommand}, 1024); err != nil {
		t.Fatal(err)
	}
	if err = c.WriteMessage(websocket.BinaryMessage, frame.Bytes()); err != nil {
		t.Fatal(err)
	}
	_, reply, err := c.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	got, err := wire.Read(bytes.NewReader(reply), 1024)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != fw.Kind_KIND_RESPONSE || got.RequestId != 1 {
		t.Fatalf("response=%v", got)
	}
}

func TestWebSocketRejectsCrossOriginAndTrailingBytes(t *testing.T) {
	o, _, _ := fixture(t, nil)
	o.TCPAddr = ""
	o.WebSocketAddr = "127.0.0.1:0"
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	url := "ws://" + s.WebSocketAddr().String() + "/ws"
	d := *websocket.DefaultDialer
	d.Subprotocols = nil
	header := http.Header{"Origin": []string{"http://untrusted.example"}}
	if c, _, e := d.Dial(url, header); e == nil {
		c.Close()
		t.Fatal("cross-origin handshake was accepted")
	}
	c, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var frame bytes.Buffer
	if err = wire.Write(&frame, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, RequestId: 1, Command: testCommand}, 1024); err != nil {
		t.Fatal(err)
	}
	frame.WriteByte(0xff)
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if err = c.WriteMessage(websocket.BinaryMessage, frame.Bytes()); err != nil {
		t.Fatal(err)
	}
	if _, _, err = c.ReadMessage(); err == nil {
		t.Fatal("accepted trailing bytes after the wire frame")
	}
}

func TestThreeGameTransportsShareAdmissionAndSessionIDs(t *testing.T) {
	o, _, _ := fixture(t, nil)
	tracker := &sessionTracker{Players: o.Players}
	o.Players = tracker
	o.WebSocketAddr = "127.0.0.1:0"
	o.KCPAddr = "127.0.0.1:0"
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	tcpConn, err := net.Dial("tcp", s.TCPAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer tcpConn.Close()
	wsConn, _, err := websocket.DefaultDialer.Dial("ws://"+s.WebSocketAddr().String()+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer wsConn.Close()
	kcpConn, err := kcp.DialWithOptions(s.KCPAddr().String(), nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer kcpConn.Close()
	request := &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, RequestId: 1, Command: testCommand}
	_ = tcpConn.SetDeadline(time.Now().Add(time.Second))
	_ = kcpConn.SetDeadline(time.Now().Add(time.Second))
	for _, rw := range []io.ReadWriter{tcpConn, kcpConn} {
		if err = wire.Write(rw, request, 1024); err != nil {
			t.Fatal(err)
		}
		got, e := wire.Read(rw, 1024)
		if e != nil || got.Kind != fw.Kind_KIND_RESPONSE {
			t.Fatalf("stream response=%v err=%v", got, e)
		}
	}
	var wsFrame bytes.Buffer
	if err = wire.Write(&wsFrame, request, 1024); err != nil {
		t.Fatal(err)
	}
	_ = wsConn.SetReadDeadline(time.Now().Add(time.Second))
	_ = wsConn.SetWriteDeadline(time.Now().Add(time.Second))
	if err = wsConn.WriteMessage(websocket.BinaryMessage, wsFrame.Bytes()); err != nil {
		t.Fatal(err)
	}
	_, wsReply, err := wsConn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if got, e := wire.Read(bytes.NewReader(wsReply), 1024); e != nil || got.Kind != fw.Kind_KIND_RESPONSE {
		t.Fatalf("WebSocket response=%v err=%v", got, e)
	}
	deadline := time.Now().Add(time.Second)
	for s.tcp.Stats().Connections < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.tcp.Stats().Connections != 3 {
		t.Fatalf("connections=%+v", s.tcp.Stats())
	}
	_ = tcpConn.Close()
	_ = wsConn.Close()
	_ = kcpConn.Close()
	if err = s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(time.Second)
	for tracker.count() < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if tracker.count() != 3 {
		t.Fatalf("closed sessions=%d", tracker.count())
	}
	if !tracker.unique() {
		t.Fatal("session IDs collided across transports")
	}
}

func TestKCPDrainsQueuedResponseBeforeShutdown(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	o, _, signer := fixture(t, func(context.Context, *int, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
		close(entered)
		<-release
		return wrapperspb.Int64(7), nil
	})
	o.TCPAddr = ""
	o.KCPAddr = "127.0.0.1:0"
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	c, err := kcp.DialWithOptions(s.KCPAddr().String(), nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ticket, err := signer.Sign(1, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = wire.Write(c, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, RequestId: 1, Command: transport.LoginCommand, Body: mustMarshal(t, &fw.LoginRequest{Ticket: ticket})}, 1024); err != nil {
		t.Fatal(err)
	}
	if _, err = wire.Read(c, 1024); err != nil {
		t.Fatal(err)
	}
	if err = wire.Write(c, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, RequestId: 2, Command: testCommand, Body: mustMarshal(t, wrapperspb.Int64(3))}, 1024); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("request was not invoked")
	}
	shutdown := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go func() { shutdown <- s.Shutdown(ctx) }()
	deadline := time.Now().Add(time.Second)
	for !s.tcp.Stats().Draining && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(release)
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	res, err := wire.Read(c, 1024)
	if err != nil {
		t.Fatalf("response lost during drain: %v", err)
	}
	if res.Kind != fw.Kind_KIND_RESPONSE {
		t.Fatalf("response=%v", res)
	}
	select {
	case err = <-shutdown:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("shutdown stuck")
	}
}

func mustMarshal(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func TestPublicBindRequiresTLS(t *testing.T) {
	o, p, _ := fixture(t, nil)
	defer p.Drain(context.Background())
	o.TCPAddr = "0.0.0.0:9000"
	if _, err := New(o); err == nil {
		t.Fatal("public cleartext accepted")
	}
	o.TCPAddr = "127.0.0.1:0"
	o.HTTPAddr = "0.0.0.0:9001"
	if _, err := New(o); err == nil {
		t.Fatal("public admin accepted")
	}
}

// 外部协调器由调用方拥有；server 只能释放租约，不能关闭该资源。
type maintainer struct {
	fail     atomic.Bool
	released atomic.Bool
	closed   atomic.Bool
}

func (m *maintainer) Renew(context.Context) error {
	if m.fail.Load() {
		return errors.New("unavailable")
	}
	return nil
}
func (m *maintainer) Release(context.Context) error { m.released.Store(true); return nil }
func (m *maintainer) NodeID() string                { return "node" }
func (m *maintainer) Close()                        { m.closed.Store(true) }
func TestRenewFailureReadiness(t *testing.T) {
	o, _, _ := fixture(t, nil)
	m := new(maintainer)
	m.fail.Store(true)
	o.Ownership = m
	o.RenewInterval = time.Millisecond
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		r, err := http.Get("http://" + s.HTTPAddr().String() + "/readyz")
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode == 503 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("renew failure remained ready")
}
func TestExternalResourcesRemainCallerOwned(t *testing.T) {
	o, _, _ := fixture(t, nil)
	m := new(maintainer)
	o.Ownership = m
	o.RenewInterval = time.Second
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	if err = s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.closed.Load() || !m.released.Load() {
		t.Fatal("wrong resource ownership")
	}
	m.Close()
}

func TestShutdownWaitsForStatsCallback(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	o, _, _ := fixture(t, nil)
	o.ExtraStats = func() map[string]any { close(entered); <-release; return nil }
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	clientDone := make(chan struct{})
	go func() {
		defer close(clientDone)
		r, e := http.Get("http://" + s.HTTPAddr().String() + "/debug/stats")
		if e == nil {
			r.Body.Close()
		}
	}()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err = s.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		close(release)
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case <-s.Done():
		close(release)
		t.Fatal("Done closed while stats callback owns resources")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("shutdown stuck after stats completed")
	}
	<-clientDone
}

// pprof 端点暴露堆内容与进程命令行，默认关闭，仅随 PProf 开关出现。
func TestPProfEndpointsFollowOption(t *testing.T) {
	o, _, _ := fixture(t, nil)
	o.PProf = true
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	for _, path := range []string{"/debug/pprof/", "/debug/pprof/cmdline", "/debug/pprof/heap"} {
		r, err := http.Get("http://" + s.HTTPAddr().String() + path)
		if err != nil {
			t.Fatalf("get %s: %v", path, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("path=%s status=%d, want 200", path, r.StatusCode)
		}
	}
}

// profile 与 trace 必须真实采集一次才算验证：只看端点列表无法发现 handler 挂错
// （例如把 pprof.Trace 挂到 /debug/pprof/profile）。这里用最短采集时长控制耗时。
func TestPProfProfileAndTraceEndpoints(t *testing.T) {
	o, _, _ := fixture(t, nil)
	o.PProf = true
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	// 除状态码外再校验载荷特征：CPU profile 是 gzip 流（0x1f8b 魔数），trace 是
	// 自定义二进制格式。只看状态码时两者都是 200，无法发现两个 handler 挂反。
	for _, tc := range []struct {
		path     string
		wantGzip bool
	}{
		{"/debug/pprof/profile?seconds=1", true},
		{"/debug/pprof/trace?seconds=1", false},
	} {
		r, err := http.Get("http://" + s.HTTPAddr().String() + tc.path)
		if err != nil {
			t.Fatalf("get %s: %v", tc.path, err)
		}
		body, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", tc.path, err)
		}
		if r.StatusCode != http.StatusOK || len(body) == 0 {
			t.Fatalf("path=%s status=%d len=%d, want 200 with body", tc.path, r.StatusCode, len(body))
		}
		isGzip := len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b
		if isGzip != tc.wantGzip {
			t.Fatalf("path=%s gzip payload=%v, want %v", tc.path, isGzip, tc.wantGzip)
		}
	}
}

func TestPProfDisabledByDefault(t *testing.T) {
	o, _, _ := fixture(t, nil)
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	r, err := http.Get("http://" + s.HTTPAddr().String() + "/debug/pprof/heap")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", r.StatusCode)
	}
}
