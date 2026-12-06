package player

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"sync"
	"testing"
	"time"
)

// 测试用权威锁，真实 PostgreSQL 行锁另有集成测试。
type pushOwner struct {
	mu    sync.Mutex
	epoch int64
}

func (o *pushOwner) Claim(context.Context, ownership.Key) (ownership.Token, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.epoch++
	return ownership.Token{NodeID: "n", Epoch: o.epoch}, nil
}
func (o *pushOwner) ReleasePlayer(context.Context, ownership.Key, ownership.Token) error { return nil }
func (o *pushOwner) Touch(context.Context, ownership.Key, ownership.Token) error         { return nil }
func (o *pushOwner) Guard(_ context.Context, _ ownership.Key, t ownership.Token, fn func() ([]byte, error)) ([]byte, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if t.Epoch != o.epoch {
		return nil, ownership.ErrLost
	}
	return fn()
}
func (o *pushOwner) Admit(_ context.Context, _ ownership.Key, t ownership.Token, fn func() error) (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if t.Epoch != o.epoch {
		return false, ownership.ErrLost
	}
	err := fn()
	return err == nil, err
}
func TestPushNegotiationReadyAndReplacement(t *testing.T) {
	r := notification.NewRegistry(128)
	r.Register(testPushCommand, &wrapperspb.StringValue{})
	r.Freeze()
	owner := &pushOwner{}
	var received []uint64
	s, signer := setup(t, func(o *Options[score]) {
		o.Ownership = owner
		o.Push = &PushOptions{Registry: r, Guard: owner, NodeID: "n", Healthy: func() bool { return true }, Send: func(id uint64, _ *fw.Envelope) error { received = append(received, id); return nil }}
	})
	login := func(id uint64, capable bool) (*session.Session, *fw.Envelope) {
		ticket, _ := signer.Sign(42, time.Now(), time.Minute)
		body, _ := proto.Marshal(&fw.LoginRequest{Ticket: ticket, AcceptPush: capable})
		sess := session.New(id)
		res := s.Handle(context.Background(), sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, RequestId: 1, Command: 1, Body: body})
		if res.Code != 0 {
			t.Fatal(res)
		}
		return sess, res
	}
	old, res := login(1, true)
	m, _ := r.Encode(testPushCommand, wrapperspb.String("hello"))
	d := notification.Delivery{Key: Key{RealmID: 1, PlayerID: 42}, Owner: ownership.Token{NodeID: "n", Epoch: 1}, Message: m}
	if err := s.Accept(context.Background(), d); !errors.Is(err, notification.ErrNotReady) {
		t.Fatal(err)
	}
	s.ResponseQueued(old, res)
	if err := s.Accept(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	newer, newRes := login(2, true)
	s.ResponseQueued(newer, newRes)
	s.ConnectionClosed(old)
	if err := s.Accept(context.Background(), d); !errors.Is(err, notification.ErrStaleOwner) {
		t.Fatal(err)
	}
	d.Owner.Epoch = 2
	if err := s.Accept(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if len(received) != 2 || received[0] != 1 || received[1] != 2 {
		t.Fatal(received)
	}
	legacy, legacyRes := login(3, false)
	s.ResponseQueued(legacy, legacyRes)
	d.Owner.Epoch = 3
	if err := s.Accept(context.Background(), d); !errors.Is(err, notification.ErrUnsupported) {
		t.Fatal(err)
	}
}
