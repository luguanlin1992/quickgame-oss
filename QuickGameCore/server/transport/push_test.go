package transport

import (
	"context"
	"errors"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"net"
	"sync"
	"testing"
	"time"
)

const testPushCommand uint32 = 9001002

func TestPushConcurrentClose(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	p := newPeer(a, 1, testOptions())
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { _ = p.enqueue(&fw.Envelope{Kind: fw.Kind_KIND_PUSH, Body: []byte("x")}) })
	}
	wg.Go(p.closeOutput)
	wg.Wait()
	if err := p.enqueue(&fw.Envelope{Kind: fw.Kind_KIND_PUSH}); !errors.Is(err, session.ErrClosed) {
		t.Fatal(err)
	}
}
func TestPushOwnsPayloadAndBudget(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	p := newPeer(a, 1, testOptions())
	msg := &fw.Envelope{Kind: fw.Kind_KIND_PUSH, Body: []byte("x")}
	if err := p.enqueue(msg); err != nil {
		t.Fatal(err)
	}
	msg.Body[0] = 'z'
	queued := <-p.out
	if string(queued.msg.Body) != "x" {
		t.Fatal("message aliases caller")
	}
	p.bytes = p.opts.OutboundBytes
	if err := p.enqueue(msg); !errors.Is(err, ErrBackpressure) {
		t.Fatal(err)
	}
	p.closeOutput()
}
func TestResponseQueuedHookOrder(t *testing.T) {
	var s *Server
	var err error
	s, err = New(testOptions(), echo, testLogger(), Hooks{ResponseQueued: func(sess *session.Session, res *fw.Envelope) {
		if err := s.Send(sess.ID(), &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_PUSH, Command: testPushCommand}); err != nil {
			t.Error(err)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve(ln)
	defer func() { ctx, c := context.WithTimeout(context.Background(), time.Second); defer c(); _ = s.Drain(ctx) }()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	if err := wire.Write(conn, ping(1), 1024); err != nil {
		t.Fatal(err)
	}
	for _, want := range []fw.Kind{fw.Kind_KIND_RESPONSE, fw.Kind_KIND_PUSH} {
		got, err := wire.Read(conn, 1024)
		if err != nil || got.Kind != want {
			t.Fatal(got, err)
		}
	}
}
