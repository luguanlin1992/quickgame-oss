package rpc

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	n "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestServerBoundsIncompleteRequestWithoutClientDeadline(t *testing.T) {
	var calls atomic.Int32
	h, _ := NewHandler(acceptFunc(func(context.Context, n.Delivery) error { calls.Add(1); return nil }), ServerOptions{Key: internalKey, MaxBytes: 1024, MaxInFlight: 2, Timeout: 50 * time.Millisecond})
	srv, address := serveHandler(t, h)
	defer srv.Stop()
	conn, err := grpc.NewClient("passthrough:///"+strings.TrimPrefix(address, "http://"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// 只发送 RPC headers，不发送正文，也不设置客户端 deadline，验证服务端读取预算。
	ctx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+internalKey))
	defer cancel()
	stream, err := conn.NewStream(ctx, &grpc.StreamDesc{}, fw.PushService_Deliver_FullMethodName)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- stream.RecvMsg(new(fw.PushDeliveryResponse)) }()
	select {
	case err := <-done:
		if status.Code(err) != codes.DeadlineExceeded {
			t.Fatalf("读取超时状态: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("未设置客户端 deadline 的半包请求未被服务端终止")
	}
	if calls.Load() != 0 {
		t.Fatal("未完成请求进入了接收器")
	}
}
