package rpc

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
)

const testPushCommand uint32 = 9001002

type acceptFunc func(context.Context, notification.Delivery) error

func (f acceptFunc) Accept(c context.Context, d notification.Delivery) error { return f(c, d) }
func TestRPCAuthentication(t *testing.T) {
	key := "01234567890123456789012345678901"
	h, err := NewHandler(acceptFunc(func(_ context.Context, d notification.Delivery) error {
		if d.Key.PlayerID != 42 || string(d.Message.Body) != "hello" {
			t.Error(d)
		}
		return nil
	}), ServerOptions{Key: key, MaxBytes: 1024, MaxInFlight: 2, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	srv, address := serveHandler(t, h)
	defer srv.Stop()
	c, err := NewClient(ClientOptions{Key: key, MaxBytes: 1024, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	d := notification.Delivery{Key: ownership.Key{RealmID: 1, PlayerID: 42}, Owner: ownership.Token{NodeID: "n", Epoch: 1}, Message: notification.Message{Command: testPushCommand, Body: []byte("hello")}}
	n := discovery.Node{ID: "n", Address: address, Protocol: discovery.ProtocolGRPC}
	if err = c.Forward(context.Background(), n, d); err != nil {
		t.Fatal(err)
	}
	bad, _ := NewClient(ClientOptions{Key: "wrongwrongwrongwrongwrongwrongwrong", MaxBytes: 1024, Timeout: time.Second})
	defer bad.Close()
	if err = bad.Forward(context.Background(), n, d); !errors.Is(err, notification.ErrUnauthorized) {
		t.Fatal(err)
	}

}

func TestDrainWaitsForActualReceiverExit(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	h, err := NewHandler(acceptFunc(func(context.Context, notification.Delivery) error { close(entered); <-release; return nil }), ServerOptions{Key: "01234567890123456789012345678901", MaxBytes: 1024, MaxInFlight: 1, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	srv, address := serveHandler(t, h)
	defer srv.Stop()
	c, _ := NewClient(ClientOptions{Key: "01234567890123456789012345678901", MaxBytes: 1024, Timeout: time.Second})
	defer c.Close()
	done := make(chan error, 1)
	go func() {
		done <- c.Forward(context.Background(), discovery.Node{ID: "n", Address: address, Protocol: discovery.ProtocolGRPC}, notification.Delivery{Key: ownership.Key{RealmID: 1, PlayerID: 2}, Owner: ownership.Token{NodeID: "n", Epoch: 1}, Message: notification.Message{Command: testPushCommand}})
	}()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := h.Drain(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	close(release)
	if err := h.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func serveHandler(t *testing.T, h *Handler) (*grpc.Server, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := h.NewServer(nil)
	go server.Serve(ln)
	return server, "http://" + ln.Addr().String()
}
