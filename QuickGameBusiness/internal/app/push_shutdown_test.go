package app

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification/rpc"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
)

type blockingPushReceiver struct{ entered, release chan struct{} }

func (r *blockingPushReceiver) Accept(context.Context, notification.Delivery) error {
	close(r.entered)
	<-r.release
	return nil
}

// 验证整个运行时在强制关闭 gRPC 后仍等待接收回调，而不提前允许关闭数据库。
func TestPushRuntimeDrainAfterForcedGRPCStop(t *testing.T) {
	receiver := &blockingPushReceiver{make(chan struct{}), make(chan struct{})}
	key := strings.Repeat("k", 32)
	handler, err := rpc.NewHandler(receiver, rpc.ServerOptions{Key: key, MaxBytes: 1024, MaxInFlight: 1, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	p := &pushRuntime{handler: handler, grpc: handler.NewServer(nil), grpcStopped: make(chan struct{}), grpcForceStopped: make(chan struct{})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go p.grpc.Serve(ln)
	defer p.grpc.Stop()
	unblock := sync.OnceFunc(func() { close(receiver.release) })
	defer unblock()
	client, err := rpc.NewClient(rpc.ClientOptions{Key: key, MaxBytes: 1024, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	sent := make(chan error, 1)
	go func() {
		sent <- client.Forward(context.Background(), discovery.Node{ID: "node", Address: "http://" + ln.Addr().String(), Protocol: discovery.ProtocolGRPC}, notification.Delivery{Key: ownership.Key{RealmID: 1, PlayerID: 42}, Owner: ownership.Token{NodeID: "node", Epoch: 1}, Message: notification.Message{Command: 9001002}})
	}()
	select {
	case <-receiver.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("接收回调未开始")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	drained := make(chan error, 1)
	go func() { drained <- p.drain(ctx) }()
	select {
	case err := <-drained:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("超时排空: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Stop 阻塞了有截止时间的排空")
	}
	if err := <-sent; !errors.Is(err, notification.ErrResultUnknown) {
		t.Fatalf("断开后的投递结果: %v", err)
	}
	probe, stop := context.WithTimeout(context.Background(), 20*time.Millisecond)
	if err := handler.Drain(probe); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("回调尚未退出却已排空: %v", err)
	}
	stop()
	unblock()
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	if err := p.drain(ctx2); err != nil {
		t.Fatal(err)
	}
}
