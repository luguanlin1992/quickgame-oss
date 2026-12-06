package rpc

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	n "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type replyServer struct {
	fw.UnimplementedPushServiceServer
	reply *fw.PushDeliveryResponse
	err   error
	calls atomic.Int32
}

func (s *replyServer) Deliver(context.Context, *fw.PushDeliveryRequest) (*fw.PushDeliveryResponse, error) {
	s.calls.Add(1)
	return s.reply, s.err
}

func TestUnconfirmedGRPCReplyNeverMeansAccepted(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply *fw.PushDeliveryResponse
		err   error
	}{
		{name: "empty", reply: &fw.PushDeliveryResponse{}},
		{name: "unknown version", reply: &fw.PushDeliveryResponse{Version: 2}},
		{name: "unknown status", reply: &fw.PushDeliveryResponse{Version: 1, Status: fw.PushStatus(999)}},
		{name: "unavailable after application", err: status.Error(codes.Unavailable, "response lost")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := &replyServer{reply: tc.reply, err: tc.err}
			srv := grpc.NewServer()
			fw.RegisterPushServiceServer(srv, handler)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			go srv.Serve(ln)
			defer srv.Stop()
			c := clientFor(t, ClientOptions{Key: internalKey, MaxBytes: 1024, Timeout: time.Second})
			if err := c.Forward(context.Background(), nodeAt("http://"+ln.Addr().String()), delivery()); !errors.Is(err, n.ErrResultUnknown) {
				t.Fatalf("不确定响应被误判: %v", err)
			}
			if handler.calls.Load() != 1 {
				t.Fatalf("重复执行: %d", handler.calls.Load())
			}
		})
	}
}
