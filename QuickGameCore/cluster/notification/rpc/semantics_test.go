package rpc

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	n "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

const internalKey = "01234567890123456789012345678901"

func delivery() n.Delivery {
	return n.Delivery{Key: ownership.Key{RealmID: 1, PlayerID: 42}, Owner: ownership.Token{NodeID: "n", Epoch: 7}, Message: n.Message{Command: testPushCommand, Body: []byte("hello")}}
}
func clientFor(t *testing.T, options ClientOptions) *Client {
	t.Helper()
	c, err := NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}
func nodeAt(address string) discovery.Node {
	return discovery.Node{ID: "n", Address: address, Protocol: discovery.ProtocolGRPC}
}
func waitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("等待接收器超时")
	}
}

func TestBusinessStatusesSurviveGRPC(t *testing.T) {
	for _, want := range []error{nil, n.ErrOffline, n.ErrStaleOwner, n.ErrBackpressure, n.ErrDraining, n.ErrUnavailable, n.ErrResultUnknown, n.ErrInvalidMessage, n.ErrUnauthorized, n.ErrUnsupported, n.ErrDisabled, n.ErrNotReady} {
		name := "accepted"
		if want != nil {
			name = want.Error()
		}
		t.Run(name, func(t *testing.T) {
			h, err := NewHandler(acceptFunc(func(context.Context, n.Delivery) error { return want }), ServerOptions{Key: internalKey, MaxBytes: 1024, MaxInFlight: 1, Timeout: time.Second})
			if err != nil {
				t.Fatal(err)
			}
			srv, address := serveHandler(t, h)
			defer srv.Stop()
			c := clientFor(t, ClientOptions{Key: internalKey, MaxBytes: 1024, Timeout: time.Second})
			if got := c.Forward(context.Background(), nodeAt(address), delivery()); !errors.Is(got, want) {
				t.Fatalf("got %v want %v", got, want)
			}
		})
	}
}

func TestCanceledDeliveryIsUnknownAndNotRepeated(t *testing.T) {
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var calls atomic.Int32
	h, _ := NewHandler(acceptFunc(func(ctx context.Context, _ n.Delivery) error {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-ctx.Done()
		close(canceled)
		<-release // 模拟接纳之后仍持有资源的回调；取消 RPC 不代表可以关闭数据库。
		return nil
	}), ServerOptions{Key: internalKey, MaxBytes: 1024, MaxInFlight: 1, Timeout: time.Second})
	srv, address := serveHandler(t, h)
	defer srv.Stop()
	c := clientFor(t, ClientOptions{Key: internalKey, MaxBytes: 1024, Timeout: time.Second})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Forward(ctx, nodeAt(address), delivery()) }()
	waitSignal(t, entered)
	// 使用第二条节点连接验证全局接纳预算；单连接的 streams 另受 HTTP/2 上限约束。
	excess := clientFor(t, ClientOptions{Key: internalKey, MaxBytes: 1024, Timeout: time.Second})
	if err := excess.Forward(context.Background(), nodeAt(address), delivery()); !errors.Is(err, n.ErrBackpressure) {
		t.Fatalf("未拒绝超额请求: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, n.ErrResultUnknown) {
		t.Fatalf("取消被错误解释为未投递: %v", err)
	}
	waitSignal(t, canceled)
	drainCtx, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer stop()
	if err := h.Drain(drainCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("排空提前完成: %v", err)
	}
	if err := excess.Forward(context.Background(), nodeAt(address), delivery()); !errors.Is(err, n.ErrDraining) {
		t.Fatalf("停机后接纳了新请求: %v", err)
	}
	unblock()
	if err := h.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("投递重复: %d", calls.Load())
	}
}

func TestPanicAndDisconnectedReplyAreUnknown(t *testing.T) {
	for _, disconnect := range []bool{false, true} {
		t.Run(map[bool]string{false: "panic", true: "connection lost"}[disconnect], func(t *testing.T) {
			var calls atomic.Int32
			var srv *grpc.Server
			h, _ := NewHandler(acceptFunc(func(context.Context, n.Delivery) error {
				calls.Add(1)
				if disconnect {
					srv.Stop()
					return nil
				}
				panic("入队后故障")
			}), ServerOptions{Key: internalKey, MaxBytes: 1024, MaxInFlight: 1, Timeout: time.Second})
			var address string
			srv, address = serveHandler(t, h)
			defer srv.Stop()
			c := clientFor(t, ClientOptions{Key: internalKey, MaxBytes: 1024, Timeout: time.Second})
			if err := c.Forward(context.Background(), nodeAt(address), delivery()); !errors.Is(err, n.ErrResultUnknown) {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatalf("应用调用次数: %d", calls.Load())
			}
		})
	}
}

func TestInvalidOrOversizedRequestNeverReachesReceiver(t *testing.T) {
	var calls atomic.Int32
	h, _ := NewHandler(acceptFunc(func(context.Context, n.Delivery) error { calls.Add(1); return nil }), ServerOptions{Key: internalKey, MaxBytes: 128, MaxInFlight: 1, Timeout: time.Second})
	srv, address := serveHandler(t, h)
	defer srv.Stop()
	c := clientFor(t, ClientOptions{Key: internalKey, MaxBytes: 128, Timeout: time.Second})
	bad := delivery()
	bad.Key.PlayerID = 0
	if err := c.Forward(context.Background(), nodeAt(address), bad); !errors.Is(err, n.ErrInvalidMessage) {
		t.Fatal(err)
	}
	bad = delivery()
	bad.Message.Body = []byte(strings.Repeat("x", 256))
	if err := c.Forward(context.Background(), nodeAt(address), bad); !errors.Is(err, n.ErrInvalidMessage) {
		t.Fatal(err)
	}
	// 绕过正常客户端的尺寸检查，确认服务端解码前的硬上限生效。
	conn, err := grpc.NewClient("passthrough:///"+strings.TrimPrefix(address, "http://"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+internalKey), time.Second)
	defer cancel()
	_, err = fw.NewPushServiceClient(conn).Deliver(ctx, &fw.PushDeliveryRequest{Version: 1, RealmId: 1, PlayerId: 42, NodeId: "n", Epoch: 7, Command: testPushCommand, Body: bad.Message.Body})
	if err == nil {
		t.Fatal("服务端接受了超限消息")
	}
	if calls.Load() != 0 {
		t.Fatal("非法消息进入接收器")
	}
}

func TestConnectionCacheReusesAndEvictsOnlyIdleNodes(t *testing.T) {
	h, _ := NewHandler(acceptFunc(func(context.Context, n.Delivery) error { return nil }), ServerOptions{Key: internalKey, MaxBytes: 1024, MaxInFlight: 1, Timeout: time.Second})
	srv, address := serveHandler(t, h)
	defer srv.Stop()
	c := clientFor(t, ClientOptions{Key: internalKey, MaxBytes: 1024, Timeout: time.Second, MaxNodes: 1})
	first, release, err := c.acquire(nodeAt(address))
	if err != nil {
		t.Fatal(err)
	}
	second, release2, err := c.acquire(nodeAt(address))
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("同一节点未复用 channel")
	}
	other := nodeAt(address)
	other.ID = "other"
	if _, _, err = c.acquire(other); !errors.Is(err, n.ErrBackpressure) {
		t.Fatalf("淘汰在途连接: %v", err)
	}
	release()
	release2()
	next, release3, err := c.acquire(other)
	if err != nil {
		t.Fatal(err)
	}
	if next == first {
		t.Fatal("不同节点共用旧 channel")
	}
	release3()
	if len(c.nodes) != 1 {
		t.Fatal("缓存超出上限")
	}
	c.Close()
	if err = c.Forward(context.Background(), nodeAt(address), delivery()); !errors.Is(err, n.ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestRejectLegacyNodeAndUnsafeAddress(t *testing.T) {
	c := clientFor(t, ClientOptions{Key: internalKey, MaxBytes: 1024, Timeout: time.Second})
	legacy := nodeAt("http://127.0.0.1:9002")
	legacy.Protocol = 1
	if err := c.Forward(context.Background(), legacy, delivery()); !errors.Is(err, n.ErrUnavailable) {
		t.Fatal(err)
	}
	for _, address := range []string{"http://10.0.0.1:9002", "https://0.0.0.0:9002", "http://127.0.0.1:0", "https://127.0.0.1:65536", "http://127.0.0.1:9002/path", "http://user:secret@127.0.0.1:9002"} {
		if err := ValidateAddress(address); err == nil {
			t.Errorf("接受非法地址 %s", address)
		}
	}
}
