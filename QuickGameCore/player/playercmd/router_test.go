package playercmd

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
)

type routerDirectory struct {
	route    discovery.Route
	routeErr error
	node     discovery.Node
	nodes    map[string]discovery.Node
	nodeErr  error
}

func (d *routerDirectory) Route(context.Context, ownership.Key) (discovery.Route, error) {
	return d.route, d.routeErr
}
func (d *routerDirectory) Node(_ context.Context, id string) (discovery.Node, error) {
	if node, ok := d.nodes[id]; ok {
		return node, d.nodeErr
	}
	return d.node, d.nodeErr
}
func (*routerDirectory) Publish(context.Context, discovery.Route) error { return nil }
func (*routerDirectory) Remove(context.Context, discovery.Route) error  { return nil }

type routerLocator struct {
	token  ownership.Token
	err    error
	calls  int
	lookup func(context.Context, ownership.Key) (ownership.Token, error)
}

func (l *routerLocator) Lookup(ctx context.Context, key ownership.Key) (ownership.Token, error) {
	l.calls++
	if l.lookup != nil {
		return l.lookup(ctx, key)
	}
	return l.token, l.err
}

type routerReceiver struct {
	calls int
	err   error
}

func (r *routerReceiver) ExecuteInternal(context.Context, Delivery) error {
	r.calls++
	return r.err
}

type routerActivator struct {
	token ownership.Token
	err   error
	calls int
}

func (a *routerActivator) ActivateIdle(context.Context, ownership.Key) (ownership.Token, error) {
	a.calls++
	return a.token, a.err
}

type routerForwarder struct {
	calls int
	node  discovery.Node
	del   Delivery
	err   error
	wait  bool
}

func (f *routerForwarder) Forward(ctx context.Context, node discovery.Node, del Delivery) error {
	f.calls++
	f.node, f.del = node, del
	if f.wait {
		<-ctx.Done()
		return ctx.Err()
	}
	return f.err
}

func routeMessage() Message {
	return Message{Version: Version, Source: ownership.Key{RealmID: 1, PlayerID: 10}, Target: ownership.Key{RealmID: 1, PlayerID: 20}, Command: InternalCommandMin + 1, OperationID: "route-op", CreatedAt: time.Now(), Body: []byte{}}
}

func TestRouteMissingUsesAuthority(t *testing.T) {
	owner := ownership.Token{NodeID: "remote", Epoch: 9}
	directory := &routerDirectory{routeErr: discovery.ErrNotFound, node: discovery.Node{ID: "remote", Address: "127.0.0.1:9000", Protocol: discovery.ProtocolGRPC}}
	locator := &routerLocator{token: owner}
	forwarder := &routerForwarder{}
	activator := &routerActivator{}
	router, err := NewRouter(RouterOptions{Directory: directory, Locator: locator, Local: &routerReceiver{}, Activator: activator, Forwarder: forwarder, NodeID: "local", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.Execute(context.Background(), routeMessage()); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if locator.calls != 1 || forwarder.calls != 1 || activator.calls != 0 {
		t.Fatalf("lookup/forward/activation calls = %d/%d/%d, want 1/1/0", locator.calls, forwarder.calls, activator.calls)
	}
	if forwarder.del.Owner != owner || forwarder.node.ID != "remote" {
		t.Fatalf("forwarded owner/node = %#v/%#v", forwarder.del.Owner, forwarder.node)
	}
}

func TestOwnerUnavailableDoesNotSteal(t *testing.T) {
	msg := routeMessage()
	owner := ownership.Token{NodeID: "remote", Epoch: 11}
	directory := &routerDirectory{route: discovery.Route{Key: msg.Target, Owner: owner}, node: discovery.Node{ID: "remote", Address: "127.0.0.1:9000", Protocol: discovery.ProtocolGRPC}}
	locator := &routerLocator{}
	activator := &routerActivator{}
	forwarder := &routerForwarder{err: ErrUnavailable}
	router, err := NewRouter(RouterOptions{Directory: directory, Locator: locator, Local: &routerReceiver{}, Activator: activator, Forwarder: forwarder, NodeID: "local", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.Execute(context.Background(), msg); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Execute() error = %v, want ErrUnavailable", err)
	}
	if activator.calls != 0 || locator.calls != 0 {
		t.Fatalf("activated/looked up after valid-owner delivery failure = %d/%d", activator.calls, locator.calls)
	}
}

func TestRouteStaleOwnerRefreshesOnce(t *testing.T) {
	msg := routeMessage()
	stale := ownership.Token{NodeID: "old", Epoch: 1}
	fresh := ownership.Token{NodeID: "new", Epoch: 2}
	directory := &routerDirectory{route: discovery.Route{Key: msg.Target, Owner: stale}, nodes: map[string]discovery.Node{
		"old": {ID: "old", Address: "127.0.0.1:9000", Protocol: discovery.ProtocolGRPC},
		"new": {ID: "new", Address: "127.0.0.1:9001", Protocol: discovery.ProtocolGRPC},
	}}
	locator := &routerLocator{token: fresh}
	forwarder := &routerForwarder{err: ErrStaleOwner}
	router, err := NewRouter(RouterOptions{Directory: directory, Locator: locator, Local: &routerReceiver{}, Activator: &routerActivator{}, Forwarder: forwarder, NodeID: "local", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.Execute(context.Background(), msg); !errors.Is(err, ErrStaleOwner) {
		t.Fatalf("Execute() error = %v, want final stale result", err)
	}
	if locator.calls != 1 || forwarder.calls != 2 || forwarder.del.Owner != fresh {
		t.Fatalf("lookup/forward/final owner = %d/%d/%#v", locator.calls, forwarder.calls, forwarder.del.Owner)
	}
}

func TestRouteNoOwnerActivatesLocally(t *testing.T) {
	msg := routeMessage()
	local := ownership.Token{NodeID: "local", Epoch: 3}
	directory := &routerDirectory{routeErr: discovery.ErrNotFound}
	locator := &routerLocator{err: ownership.ErrLost}
	receiver := &routerReceiver{}
	activator := &routerActivator{token: local}
	router, err := NewRouter(RouterOptions{Directory: directory, Locator: locator, Local: receiver, Activator: activator, Forwarder: &routerForwarder{}, NodeID: "local", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.Execute(context.Background(), msg); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if activator.calls != 1 || receiver.calls != 1 {
		t.Fatalf("activation/receiver calls = %d/%d", activator.calls, receiver.calls)
	}
}

func TestRouteOccupiedUsesReturnedOwner(t *testing.T) {
	msg := routeMessage()
	owner := ownership.Token{NodeID: "remote", Epoch: 4}
	directory := &routerDirectory{routeErr: discovery.ErrNotFound, node: discovery.Node{ID: "remote", Address: "127.0.0.1:9010", Protocol: discovery.ProtocolGRPC}}
	locator := &routerLocator{err: ownership.ErrLost}
	activator := &routerActivator{err: &ownership.OccupiedError{Token: owner}}
	forwarder := &routerForwarder{}
	router, err := NewRouter(RouterOptions{Directory: directory, Locator: locator, Local: &routerReceiver{}, Activator: activator, Forwarder: forwarder, NodeID: "local", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.Execute(context.Background(), msg); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if forwarder.calls != 1 || forwarder.del.Owner != owner || activator.calls != 1 {
		t.Fatalf("forward calls/owner/activation = %d/%#v/%d", forwarder.calls, forwarder.del.Owner, activator.calls)
	}
}

func TestRouteUnknownActivationDoesNotExecuteCandidate(t *testing.T) {
	msg := routeMessage()
	candidate := ownership.Token{NodeID: "local", Epoch: 7}
	receiver := &routerReceiver{}
	activator := &routerActivator{token: candidate, err: ErrResultUnknown}
	router, err := NewRouter(RouterOptions{Directory: &routerDirectory{routeErr: discovery.ErrNotFound}, Locator: &routerLocator{err: ownership.ErrLost}, Local: receiver, Activator: activator, Forwarder: &routerForwarder{}, NodeID: "local", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.Execute(context.Background(), msg); !errors.Is(err, ErrResultUnknown) {
		t.Fatalf("Execute() error = %v, want ErrResultUnknown", err)
	}
	if receiver.calls != 0 {
		t.Fatalf("executed candidate token after unknown acquisition: %d calls", receiver.calls)
	}
}

func TestRouteDeliveryTimeoutIsResultUnknown(t *testing.T) {
	msg := routeMessage()
	owner := ownership.Token{NodeID: "remote", Epoch: 5}
	forwarder := &routerForwarder{wait: true}
	directory := &routerDirectory{route: discovery.Route{Key: msg.Target, Owner: owner}, node: discovery.Node{ID: "remote", Address: "127.0.0.1:9020", Protocol: discovery.ProtocolGRPC}}
	router, err := NewRouter(RouterOptions{Directory: directory, Locator: &routerLocator{}, Local: &routerReceiver{}, Activator: &routerActivator{}, Forwarder: forwarder, NodeID: "local", Timeout: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.Execute(context.Background(), msg); !errors.Is(err, ErrResultUnknown) {
		t.Fatalf("Execute() error = %v, want ErrResultUnknown", err)
	}
	if forwarder.calls != 1 {
		t.Fatalf("forward calls = %d, want 1", forwarder.calls)
	}
}

func TestRouteLookupTimeoutDoesNotActivate(t *testing.T) {
	msg := routeMessage()
	activator := &routerActivator{}
	locator := &routerLocator{lookup: func(ctx context.Context, _ ownership.Key) (ownership.Token, error) {
		<-ctx.Done()
		// 即使依赖将超时误分类为“无 owner”，超时查询结果也不能授权激活。
		return ownership.Token{}, ownership.ErrLost
	}}
	router, err := NewRouter(RouterOptions{Directory: &routerDirectory{routeErr: discovery.ErrNotFound}, Locator: locator, Local: &routerReceiver{}, Activator: activator, Forwarder: &routerForwarder{}, NodeID: "local", Timeout: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := router.Execute(context.Background(), msg); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Execute() error = %v, want ErrUnavailable", err)
	}
	if activator.calls != 0 {
		t.Fatalf("activated after timed-out owner lookup: %d calls", activator.calls)
	}
}
