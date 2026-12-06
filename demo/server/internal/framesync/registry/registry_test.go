package registry

import (
	"context"
	"crypto/rand"
	"os"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"pj0.local/server/internal/platform/config"
)

func TestRegistrationRecoversAfterLeaseLossAndRevokesOnExit(t *testing.T) {
	endpoint := os.Getenv("PJ0_TEST_ETCD_ENDPOINT")
	if endpoint == "" {
		t.Skip("设置 PJ0_TEST_ETCD_ENDPOINT 以使用 etcd 测试实例")
	}
	directory, err := New([]string{endpoint}, "quickgame/test-"+rand.Text())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = directory.Close() })
	address := config.FrameSyncEndpoints{WebSocketURL: "wss://example.com/ws", KCPURL: "kcp://example.com:50006"}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		directory.Run(ctx, address)
	}()
	t.Cleanup(func() { cancel(); <-done })

	waitLease := func(previous clientv3.LeaseID) clientv3.LeaseID {
		t.Helper()
		deadline := time.Now().Add(12 * time.Second)
		for time.Now().Before(deadline) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			res, err := directory.client.Get(ctx, directory.prefix, clientv3.WithPrefix())
			cancel()
			if err == nil && len(res.Kvs) == 1 {
				lease := clientv3.LeaseID(res.Kvs[0].Lease)
				if lease != 0 && lease != previous {
					return lease
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("未发现新的帧同步租约")
		return 0
	}
	first := waitLease(0)
	if _, err := directory.client.Revoke(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	waitLease(first)
	if nodes, err := directory.List(t.Context()); err != nil || len(nodes) != 1 || nodes[0] != address {
		t.Fatalf("恢复后的注册记录不正确: %v %v", nodes, err)
	}
	cancel()
	<-done
	if nodes, err := directory.List(t.Context()); err != nil || len(nodes) != 0 {
		t.Fatalf("进程退出后仍有注册记录: %v %v", nodes, err)
	}
}
