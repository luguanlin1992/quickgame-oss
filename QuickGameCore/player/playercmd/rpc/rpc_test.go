package rpc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const commandTestKey = "01234567890123456789012345678901"

type receiverFunc func(context.Context, playercmd.Delivery) error

func (f receiverFunc) ExecuteInternal(ctx context.Context, d playercmd.Delivery) error {
	return f(ctx, d)
}

func serveCommand(t *testing.T, receiver playercmd.Receiver, options ...grpc.ServerOption) (*grpc.Server, string) {
	t.Helper()
	srv := grpc.NewServer(options...)
	if err := Register(srv, ServerOptions{Key: commandTestKey, Receiver: receiver, MaxBytes: 128, MaxInFlight: 2, Timeout: time.Second}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Stop() })
	return srv, "http://" + ln.Addr().String()
}

func commandDelivery() playercmd.Delivery {
	return playercmd.Delivery{Message: playercmd.Message{
		Version: playercmd.Version, Source: ownership.Key{RealmID: 1, PlayerID: 11},
		Target: ownership.Key{RealmID: 2, PlayerID: 22}, Command: playercmd.InternalCommandMin,
		OperationID: "operation-1", CreatedAt: time.Unix(1700000000, 0), Body: []byte("ok"),
	}, Owner: ownership.Token{NodeID: "node-b", Epoch: 7}}
}

func commandNode(address string) discovery.Node {
	return discovery.Node{ID: "node-b", Address: address, Protocol: discovery.ProtocolGRPC}
}

func TestCommandRPCUnknownResponse(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply *fw.PlayerCommandResponse
		want  error
	}{
		{name: "empty response", reply: &fw.PlayerCommandResponse{}, want: playercmd.ErrResultUnknown},
		{name: "unknown status", reply: &fw.PlayerCommandResponse{Version: 1, Status: fw.PlayerCommandStatus(999)}, want: playercmd.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := grpc.NewServer()
			fw.RegisterPlayerCommandServiceServer(srv, commandReplyServer{fn: func(context.Context, *fw.PlayerCommandRequest) (*fw.PlayerCommandResponse, error) {
				return tc.reply, nil
			}})
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = srv.Serve(ln) }()
			defer srv.Stop()
			c, err := NewClient(ClientOptions{Key: commandTestKey, MaxBytes: 128, Timeout: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err := c.Forward(context.Background(), commandNode("http://"+ln.Addr().String()), commandDelivery()); !errors.Is(err, tc.want) {
				t.Fatalf("不确定/未知响应映射为 %v，期望 %v", err, tc.want)
			}
		})
	}
}

type commandReplyServer struct {
	fw.UnimplementedPlayerCommandServiceServer
	fn commandReplyFunc
}

func (s commandReplyServer) Execute(ctx context.Context, req *fw.PlayerCommandRequest) (*fw.PlayerCommandResponse, error) {
	return s.fn(ctx, req)
}

type commandReplyFunc func(context.Context, *fw.PlayerCommandRequest) (*fw.PlayerCommandResponse, error)

func (f commandReplyFunc) Execute(ctx context.Context, req *fw.PlayerCommandRequest) (*fw.PlayerCommandResponse, error) {
	return f(ctx, req)
}

func TestCommandRPCReplyLost(t *testing.T) {
	calls := atomic.Int32{}
	server, address := serveCommand(t, receiverFunc(func(context.Context, playercmd.Delivery) error {
		calls.Add(1)
		return nil
	}), grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		_, err := handler(ctx, req)
		if err != nil {
			return nil, err
		}
		return nil, status.Error(codes.Unavailable, "reply lost")
	}))
	_ = server
	c, err := NewClient(ClientOptions{Key: commandTestKey, MaxBytes: 128, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Forward(context.Background(), commandNode(address), commandDelivery()); !errors.Is(err, playercmd.ErrResultUnknown) {
		t.Fatalf("确认丢失应返回 ResultUnknown，得到 %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("接收器调用次数 = %d，期望 1", calls.Load())
	}
}

func TestCommandRPCAuth(t *testing.T) {
	calls := atomic.Int32{}
	_, address := serveCommand(t, receiverFunc(func(context.Context, playercmd.Delivery) error {
		calls.Add(1)
		return nil
	}))
	conn, err := grpc.NewClient("passthrough:///"+address[len("http://"):], grpc.WithTransportCredentials(insecureCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = fw.NewPlayerCommandServiceClient(conn).Execute(context.Background(), &fw.PlayerCommandRequest{Version: 1})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("未认证调用状态 = %v，期望 Unauthenticated", err)
	}
	if calls.Load() != 0 {
		t.Fatal("未认证请求触碰了 receiver")
	}
}

func TestCommandRPCBodyLimit(t *testing.T) {
	calls := atomic.Int32{}
	_, address := serveCommand(t, receiverFunc(func(context.Context, playercmd.Delivery) error {
		calls.Add(1)
		return nil
	}))
	conn, err := grpc.NewClient("passthrough:///"+address[len("http://"):], grpc.WithTransportCredentials(insecureCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+commandTestKey)
	response, err := fw.NewPlayerCommandServiceClient(conn).Execute(ctx, &fw.PlayerCommandRequest{Version: 2})
	if err != nil || response.Status != fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_INVALID {
		t.Fatalf("未知版本未被稳定拒绝：response=%v err=%v", response, err)
	}
	response, err = fw.NewPlayerCommandServiceClient(conn).Execute(ctx, &fw.PlayerCommandRequest{Version: 1, Body: make([]byte, 256)})
	if err != nil || response.Status != fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_INVALID {
		t.Fatalf("超限正文未被稳定拒绝：response=%v err=%v", response, err)
	}
	if calls.Load() != 0 {
		t.Fatal("无效请求进入 receiver")
	}
}

func TestCommandRPCStatusMapping(t *testing.T) {
	cases := []struct {
		name string
		in   error
		out  error
	}{
		{"applied", nil, nil},
		{"stale owner", playercmd.ErrStaleOwner, playercmd.ErrStaleOwner},
		{"busy", playercmd.ErrBusy, playercmd.ErrBusy},
		{"not found", playercmd.ErrNotFound, playercmd.ErrNotFound},
		{"conflict", playercmd.ErrConflict, playercmd.ErrConflict},
		{"business rejected", playercmd.ErrBusinessRejected, playercmd.ErrBusinessRejected},
		{"draining classified busy", playercmd.ErrDraining, playercmd.ErrBusy},
		{"receiver timeout unknown", context.DeadlineExceeded, playercmd.ErrResultUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, address := serveCommand(t, receiverFunc(func(context.Context, playercmd.Delivery) error { return tc.in }))
			c, err := NewClient(ClientOptions{Key: commandTestKey, MaxBytes: 128, Timeout: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err := c.Forward(context.Background(), commandNode(address), commandDelivery()); !errors.Is(err, tc.out) {
				t.Fatalf("Forward() = %v，期望 %v", err, tc.out)
			}
		})
	}
}

func TestCommandRPCConcurrentClose(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	_, address := serveCommand(t, receiverFunc(func(context.Context, playercmd.Delivery) error {
		entered <- struct{}{}
		<-release
		return nil
	}))
	c, err := NewClient(ClientOptions{Key: commandTestKey, MaxBytes: 128, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 4)
	for i := 0; i < cap(results); i++ {
		go func() { results <- c.Forward(context.Background(), commandNode(address), commandDelivery()) }()
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("receiver 未收到并发调用")
	}
	closed := make(chan struct{})
	for i := 0; i < 3; i++ {
		go func() { _ = c.Close(); closed <- struct{}{} }()
	}
	for i := 0; i < 3; i++ {
		select {
		case <-closed:
		case <-time.After(time.Second):
			t.Fatal("并发 Close 未返回")
		}
	}
	close(release)
	for i := 0; i < cap(results); i++ {
		select {
		case <-results:
		case <-time.After(3 * time.Second):
			t.Fatal("在途 Forward 未退出")
		}
	}
	if err := c.Forward(context.Background(), commandNode(address), commandDelivery()); !errors.Is(err, playercmd.ErrUnavailable) {
		t.Fatalf("Close 后 Forward() = %v", err)
	}
}

func TestCommandRPCHandlerDrainWaitsForReceiver(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	handler, err := NewHandler(ServerOptions{Key: commandTestKey, Receiver: receiverFunc(func(context.Context, playercmd.Delivery) error {
		close(entered)
		<-release
		return nil
	}), MaxBytes: 128, MaxInFlight: 1, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	if err := handler.Register(server); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	conn, err := grpc.NewClient("passthrough:///"+listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+commandTestKey)
	callDone := make(chan struct{})
	go func() {
		defer close(callDone)
		_, _ = fw.NewPlayerCommandServiceClient(conn).Execute(ctx, &fw.PlayerCommandRequest{
			Version: 1, SourceRealmId: 1, SourcePlayerId: 11, TargetRealmId: 2, TargetPlayerId: 22,
			Command: playercmd.InternalCommandMin, OperationId: "drain", CreatedAtUnixNano: time.Now().UnixNano(),
			OwnerNodeId: "node-b", OwnerEpoch: 7,
		})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("receiver 未进入")
	}
	drainCtx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := handler.Drain(drainCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("阻塞 receiver 时 Drain() = %v", err)
	}
	close(release)
	if err := handler.Drain(context.Background()); err != nil {
		t.Fatalf("receiver 返回后 Drain() = %v", err)
	}
	select {
	case <-callDone:
	case <-time.After(time.Second):
		t.Fatal("RPC 回调未实际退出")
	}
	reply, err := fw.NewPlayerCommandServiceClient(conn).Execute(ctx, &fw.PlayerCommandRequest{
		Version: 1, SourceRealmId: 1, SourcePlayerId: 11, TargetRealmId: 2, TargetPlayerId: 22,
		Command: playercmd.InternalCommandMin, OperationId: "after-drain", CreatedAtUnixNano: time.Now().UnixNano(),
		OwnerNodeId: "node-b", OwnerEpoch: 7,
	})
	if err != nil || reply.Status != fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_BUSY {
		t.Fatalf("停止接纳后的请求没有稳定拒绝: reply=%v err=%v", reply, err)
	}
}

func TestCommandRPCServerTimeoutUsesHandlerBudget(t *testing.T) {
	handlerBudget := 50 * time.Millisecond
	_, address := serveCommandWithTimeout(t, handlerBudget, receiverFunc(func(ctx context.Context, _ playercmd.Delivery) error {
		<-ctx.Done()
		return ctx.Err()
	}))
	client, err := NewClient(ClientOptions{Key: commandTestKey, MaxBytes: 128, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	started := time.Now()
	err = client.Forward(context.Background(), commandNode(address), commandDelivery())
	elapsed := time.Since(started)
	if !errors.Is(err, playercmd.ErrResultUnknown) {
		t.Fatalf("Forward() = %v, want server-side timeout classified as ResultUnknown", err)
	}
	if elapsed < handlerBudget || elapsed >= 500*time.Millisecond {
		t.Fatalf("RPC returned after %v; want server's ~%v budget within a 1s client deadline", elapsed, handlerBudget)
	}
}

func serveCommandWithTimeout(t *testing.T, timeout time.Duration, receiver playercmd.Receiver) (*grpc.Server, string) {
	t.Helper()
	srv := grpc.NewServer()
	if err := Register(srv, ServerOptions{Key: commandTestKey, Receiver: receiver, MaxBytes: 128, MaxInFlight: 2, Timeout: timeout}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Stop() })
	return srv, "http://" + ln.Addr().String()
}

func TestCommandRPCConnectionLimit(t *testing.T) {
	_, address := serveCommand(t, receiverFunc(func(context.Context, playercmd.Delivery) error { return nil }))
	c, err := NewClient(ClientOptions{Key: commandTestKey, MaxBytes: 128, Timeout: time.Second, MaxNodes: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	first, release, err := c.acquire(commandNode(address))
	if err != nil {
		t.Fatal(err)
	}
	second := commandNode(address)
	second.ID = "node-c"
	if _, _, err := c.acquire(second); !errors.Is(err, playercmd.ErrBusy) {
		t.Fatalf("连接已满时 acquire() = %v", err)
	}
	release()
	_, releaseSecond, err := c.acquire(second)
	if err != nil {
		t.Fatalf("空闲连接未按上限淘汰: %v", err)
	}
	releaseSecond()
	if len(c.nodes) != 1 || first == nil {
		t.Fatalf("连接缓存大小/首连接无效: %d", len(c.nodes))
	}
}

func TestCommandRPCTLSVerifiesServerCertificate(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	var calls atomic.Int32
	_, address := serveCommand(t, receiverFunc(func(context.Context, playercmd.Delivery) error { calls.Add(1); return nil }), grpc.Creds(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}})))
	node := commandNode("https://" + address[len("http://"):])
	untrusted, err := NewClient(ClientOptions{Key: commandTestKey, MaxBytes: 128, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer untrusted.Close()
	if err := untrusted.Forward(context.Background(), node, commandDelivery()); err == nil {
		t.Fatal("接受了不受信任的服务端证书")
	}
	trusted, err := NewClient(ClientOptions{Key: commandTestKey, MaxBytes: 128, Timeout: time.Second, TLS: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}})
	if err != nil {
		t.Fatal(err)
	}
	defer trusted.Close()
	if err := trusted.Forward(context.Background(), node, commandDelivery()); err != nil {
		t.Fatalf("受信任 TLS 请求失败: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("TLS 接收器调用次数 = %d", calls.Load())
	}
}

func TestCommandRPCTLSMinimumVersionIsPreserved(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	var calls atomic.Int32
	_, address := serveCommand(t, receiverFunc(func(context.Context, playercmd.Delivery) error { calls.Add(1); return nil }), grpc.Creds(credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}},
	})))
	client, err := NewClient(ClientOptions{Key: commandTestKey, MaxBytes: 128, Timeout: time.Second, TLS: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if client.opts.TLS.MinVersion != tls.VersionTLS13 {
		t.Fatalf("NewClient lowered TLS minimum to %#x", client.opts.TLS.MinVersion)
	}
	if err := client.Forward(context.Background(), commandNode("https://"+address[len("http://"):]), commandDelivery()); err == nil {
		t.Fatal("TLS 1.3-only client connected to TLS 1.2-only server")
	}
	if calls.Load() != 0 {
		t.Fatalf("TLS policy mismatch reached receiver %d times", calls.Load())
	}
}

func insecureCredentials() credentials.TransportCredentials { return insecure.NewCredentials() }
