package rpc

import (
	"context"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/grpc"
	"net"
	"testing"
	"time"
)

// 使用真实 gRPC 服务验证发送端的传输契约，旧 HTTP POST 实现不能通过此测试。
func TestForwardUsesUnaryGRPC(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	srv.RegisterService(&grpc.ServiceDesc{ServiceName: "game.framework.v1.PushService", HandlerType: (*interface{})(nil), Methods: []grpc.MethodDesc{{MethodName: "Deliver", Handler: func(_ any, ctx context.Context, decode func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
		req := new(fw.PushDeliveryRequest)
		if err := decode(req); err != nil {
			return nil, err
		}
		if req.PlayerId != 42 || req.NodeId != "n" || req.Epoch != 7 || string(req.Body) != "hello" {
			t.Errorf("投递字段丢失: %v", req)
		}
		return &fw.PushDeliveryResponse{Version: 1, Status: fw.PushStatus_PUSH_ACCEPTED}, nil
	}}}}, struct{}{})
	go srv.Serve(ln)
	defer srv.Stop()
	c, err := NewClient(ClientOptions{Key: "01234567890123456789012345678901", MaxBytes: 1024, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	err = c.Forward(context.Background(), discovery.Node{ID: "n", Address: "http://" + ln.Addr().String(), Protocol: 2}, notification.Delivery{Key: ownership.Key{RealmID: 1, PlayerID: 42}, Owner: ownership.Token{NodeID: "n", Epoch: 7}, Message: notification.Message{Command: 9001002, Body: []byte("hello")}})
	if err != nil {
		t.Fatalf("gRPC 投递失败: %v", err)
	}
}
