package rpc_test

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	notify "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	notifyrpc "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification/rpc"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	commandrpc "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd/rpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const sharedInternalKey = "01234567890123456789012345678901"

type pushReceiver struct{}

func (pushReceiver) Accept(context.Context, notify.Delivery) error { return nil }

type commandReceiver struct{ calls atomic.Int32 }

func (r *commandReceiver) ExecuteInternal(context.Context, playercmd.Delivery) error {
	r.calls.Add(1)
	return nil
}

func TestSharedServerAllowsOnlyFrozenMethodsBeforeBodyRead(t *testing.T) {
	push, err := notifyrpc.NewHandler(pushReceiver{}, notifyrpc.ServerOptions{Key: sharedInternalKey, MaxBytes: 2048, MaxInFlight: 2, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	server, err := push.NewServerWithMethods(nil, fw.PlayerCommandService_Execute_FullMethodName)
	if err != nil {
		t.Fatal(err)
	}
	commands := &commandReceiver{}
	if err := commandrpc.Register(server, commandrpc.ServerOptions{Key: sharedInternalKey, Receiver: commands, MaxBytes: 2048, MaxInFlight: 2, Timeout: time.Second}); err != nil {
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
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+sharedInternalKey)
	_, err = fw.NewPlayerCommandServiceClient(conn).Execute(ctx, &fw.PlayerCommandRequest{
		Version: 1, SourceRealmId: 1, SourcePlayerId: 11, TargetRealmId: 2, TargetPlayerId: 22,
		Command: playercmd.InternalCommandMin, OperationId: "shared", CreatedAtUnixNano: time.Now().UnixNano(),
		OwnerNodeId: "node-b", OwnerEpoch: 7,
	})
	if err != nil {
		t.Fatalf("显式允许的命令方法失败: %v", err)
	}
	if commands.calls.Load() != 1 {
		t.Fatalf("命令 receiver 调用次数 = %d", commands.calls.Load())
	}
	_, err = fw.NewPlayerCommandServiceClient(conn).Execute(context.Background(), &fw.PlayerCommandRequest{
		Version: 1, SourceRealmId: 1, SourcePlayerId: 11, TargetRealmId: 2, TargetPlayerId: 22,
		Command: playercmd.InternalCommandMin, OperationId: "unauth", CreatedAtUnixNano: time.Now().UnixNano(),
		OwnerNodeId: "node-b", OwnerEpoch: 7,
	})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("正文前未认证的共享 server 调用状态 = %v", err)
	}
	if commands.calls.Load() != 1 {
		t.Fatal("认证前调用了 command receiver")
	}
	err = conn.Invoke(ctx, "/game.framework.v1.PlayerCommandService/Unknown", &fw.PlayerCommandRequest{}, &fw.PlayerCommandResponse{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("冻结清单之外的方法状态 = %v", err)
	}
	if commands.calls.Load() != 1 {
		t.Fatal("未知方法进入 command receiver")
	}
}

func TestSharedServerRejectsMalformedAllowlist(t *testing.T) {
	h, err := notifyrpc.NewHandler(pushReceiver{}, notifyrpc.ServerOptions{Key: sharedInternalKey, MaxBytes: 1024, MaxInFlight: 1, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"", "Execute", "/bad", "/a/b/c", "/game.framework.v1.Service/"} {
		if _, err := h.NewServerWithMethods(nil, method); err == nil {
			t.Errorf("接受非法允许方法 %q", method)
		}
	}
	if _, err := h.NewServerWithMethods(nil, fw.PushService_Deliver_FullMethodName); err == nil {
		t.Fatal("允许清单重复添加固定 Push 方法")
	}
}

func TestSharedServerAuthenticatesCommandHeadersBeforeBody(t *testing.T) {
	push, err := notifyrpc.NewHandler(pushReceiver{}, notifyrpc.ServerOptions{Key: sharedInternalKey, MaxBytes: 2048, MaxInFlight: 2, Timeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	server, err := push.NewServerWithMethods(nil, fw.PlayerCommandService_Execute_FullMethodName)
	if err != nil {
		t.Fatal(err)
	}
	commands := &commandReceiver{}
	if err := commandrpc.Register(server, commandrpc.ServerOptions{Key: sharedInternalKey, Receiver: commands, MaxBytes: 2048, MaxInFlight: 2, Timeout: time.Second}); err != nil {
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
	desc := &grpc.StreamDesc{}

	unauthenticated, cancelUnauthenticated := context.WithTimeout(context.Background(), time.Second)
	stream, err := conn.NewStream(unauthenticated, desc, fw.PlayerCommandService_Execute_FullMethodName)
	if err != nil {
		t.Fatalf("创建未认证 headers-only stream: %v", err)
	}
	if err := stream.RecvMsg(new(fw.PlayerCommandResponse)); status.Code(err) != codes.Unauthenticated {
		cancelUnauthenticated()
		t.Fatalf("未认证且无正文的 stream 状态 = %v", err)
	}
	cancelUnauthenticated()

	ctx, cancel := context.WithTimeout(metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+sharedInternalKey), time.Second)
	defer cancel()
	stream, err = conn.NewStream(ctx, desc, fw.PlayerCommandService_Execute_FullMethodName)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	err = stream.RecvMsg(new(fw.PlayerCommandResponse))
	elapsed := time.Since(started)
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("合法认证但未发送正文的 stream 状态 = %v", err)
	}
	// 服务端共享 tap 的预算为 50ms，而客户端 deadline 为 1s；耗时范围证明是服务端读取预算先结束。
	if elapsed < 25*time.Millisecond || elapsed >= 500*time.Millisecond {
		t.Fatalf("headers-only 半包请求耗时 %s，期望服务端 50ms 预算先于客户端 1s deadline 到期", elapsed)
	}
	if commands.calls.Load() != 0 {
		t.Fatalf("headers-only 请求进入 Receiver %d 次", commands.calls.Load())
	}
}

func TestSharedServerRejectsRegisteredCommandMethodWithoutAllowlist(t *testing.T) {
	push, err := notifyrpc.NewHandler(pushReceiver{}, notifyrpc.ServerOptions{Key: sharedInternalKey, MaxBytes: 2048, MaxInFlight: 2, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	server := push.NewServer(nil)
	commands := &commandReceiver{}
	if err := commandrpc.Register(server, commandrpc.ServerOptions{Key: sharedInternalKey, Receiver: commands, MaxBytes: 2048, MaxInFlight: 2, Timeout: time.Second}); err != nil {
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
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+sharedInternalKey)
	err = conn.Invoke(ctx, fw.PlayerCommandService_Execute_FullMethodName, &fw.PlayerCommandRequest{Version: 1}, new(fw.PlayerCommandResponse))
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("已注册但未显式允许的方法状态 = %v", err)
	}
	if commands.calls.Load() != 0 {
		t.Fatalf("未列入白名单的 Execute 进入 Receiver %d 次", commands.calls.Load())
	}
}
