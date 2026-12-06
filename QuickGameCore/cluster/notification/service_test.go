package notification

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"testing"
	"time"
)

type directoryStub struct{ route discovery.Route }

func (d directoryStub) Node(context.Context, string) (discovery.Node, error) {
	return discovery.Node{ID: "remote", Protocol: 1, Address: "http://127.0.0.1:9002"}, nil
}
func (d directoryStub) Route(context.Context, ownership.Key) (discovery.Route, error) {
	if d.route.Owner.Epoch == 0 {
		return discovery.Route{}, discovery.ErrNotFound
	}
	return d.route, nil
}
func (directoryStub) Publish(context.Context, discovery.Route) error { return nil }
func (directoryStub) Remove(context.Context, discovery.Route) error  { return nil }

type locatorStub struct{ token ownership.Token }

func (l locatorStub) Lookup(context.Context, ownership.Key) (ownership.Token, error) {
	return l.token, nil
}

type receiverFunc func(context.Context, Delivery) error

func (f receiverFunc) Accept(c context.Context, d Delivery) error { return f(c, d) }

type forwardFunc func(context.Context, discovery.Node, Delivery) error

func (f forwardFunc) Forward(c context.Context, n discovery.Node, d Delivery) error {
	return f(c, n, d)
}
func TestRoutingRetrySemantics(t *testing.T) {
	key := ownership.Key{RealmID: 1, PlayerID: 2}
	old := ownership.Token{NodeID: "remote", Epoch: 1}
	next := ownership.Token{NodeID: "remote", Epoch: 2}
	for _, first := range []error{ErrStaleOwner, ErrResultUnknown, ErrBackpressure, nil} {
		t.Run("result_"+fmtError(first), func(t *testing.T) {
			r := NewRegistry(64)
			r.Register(testPushCommand, &wrapperspb.StringValue{})
			r.Freeze()
			calls := 0
			s, err := New(Options{Registry: r, Directory: directoryStub{discovery.Route{Key: key, Owner: old}}, Locator: locatorStub{next}, NodeID: "local", Local: receiverFunc(func(context.Context, Delivery) error { t.Fatal("wrong local route"); return nil }), Forwarder: forwardFunc(func(_ context.Context, _ discovery.Node, d Delivery) error {
				calls++
				if calls == 1 {
					return first
				}
				if d.Owner != next {
					t.Fatal("retry did not refresh owner")
				}
				return nil
			}), Timeout: time.Second, MaxInFlight: 2})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Drain(context.Background())
			err = s.Send(context.Background(), key, testPushCommand, wrapperspb.String("notice"))
			want := 1
			if first == ErrStaleOwner {
				want = 2
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, first) {
				t.Fatal(err)
			}
			if calls != want {
				t.Fatalf("calls %d want %d", calls, want)
			}
		})
	}
}
func fmtError(err error) string {
	if err == nil {
		return "ok"
	}
	return err.Error()
}
