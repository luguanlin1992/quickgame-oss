package etcd

import (
	"context"
	"errors"
	"fmt"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	clientv3 "go.etcd.io/etcd/client/v3"
	"os"
	"testing"
	"time"
)

func TestDirectoryConditionalRemoveAndRecovery(t *testing.T) {
	endpoint := os.Getenv("GAME_TEST_ETCD_ENDPOINTS")
	if endpoint == "" {
		t.Skip("requires GAME_TEST_ETCD_ENDPOINTS")
	}
	c, err := clientv3.New(clientv3.Config{Endpoints: []string{endpoint}, DialTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	prefix := fmt.Sprintf("test-push-%d", time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	d, err := New(c, prefix, 5)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Start(ctx, discovery.Node{ID: "node-a", Address: "http://127.0.0.1:9002", Protocol: discovery.ProtocolGRPC}); err != nil {
		t.Fatal(err)
	}
	defer d.Close(context.Background())
	route := discovery.Route{Key: ownership.Key{RealmID: 1, PlayerID: 42}, Owner: ownership.Token{NodeID: "node-a", Epoch: 2}}
	if err = d.Publish(ctx, route); err != nil {
		t.Fatal(err)
	}
	old := route
	old.Owner.Epoch = 1
	if err = d.Publish(ctx, old); !errors.Is(err, ownership.ErrLost) {
		t.Fatal("stale publish", err)
	}
	if err = d.Remove(ctx, old); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Route(ctx, route.Key); err != nil || got != route {
		t.Fatal(got, err)
	}
	generation := d.Generation()
	if _, err = c.Revoke(ctx, clientv3.LeaseID(generation)); err != nil {
		t.Fatal(err)
	}
	for d.Generation() == generation || !d.Healthy() {
		select {
		case <-ctx.Done():
			t.Fatal("lease not restored")
		case <-time.After(20 * time.Millisecond):
		}
	}
	if _, err = d.Route(ctx, route.Key); !errors.Is(err, discovery.ErrNotFound) {
		t.Fatal("old route restored without authority", err)
	}
	if err = d.Publish(ctx, route); err != nil {
		t.Fatal(err)
	}
	if err = d.Remove(ctx, route); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Route(ctx, route.Key); !errors.Is(err, discovery.ErrNotFound) {
		t.Fatal(err)
	}
}
