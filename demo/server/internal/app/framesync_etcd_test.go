package app

import (
	"crypto/rand"
	"os"
	"slices"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/protobuf/proto"

	gamev1 "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/platform/config"
)

func TestWebSocketDiscoversFrameSyncInstances(t *testing.T) {
	endpoint := os.Getenv("PJ0_TEST_ETCD_ENDPOINT")
	if endpoint == "" {
		t.Skip("设置 PJ0_TEST_ETCD_ENDPOINT 以使用 etcd 测试实例")
	}
	client, err := clientv3.New(clientv3.Config{Endpoints: []string{endpoint}, DialTimeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	namespace := "quickgame/test-" + rand.Text()
	register := func(id, ws, kcp string) clientv3.LeaseID {
		t.Helper()
		lease, err := client.Grant(t.Context(), 10)
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.Put(t.Context(), "/"+namespace+"/framesync/"+id,
			`{"websocket_url":"`+ws+`","kcp_url":"`+kcp+`"}`, clientv3.WithLease(lease.ID))
		if err != nil {
			t.Fatal(err)
		}
		return lease.ID
	}
	const first = "wss://first.example.com/ws"
	const second = "wss://second.example.com/ws"
	a := register("a", first, "kcp://first.example.com:50006")
	b := register("b", second, "kcp://second.example.com:50006")
	cfg := config.Config{ConfigDir: "../../../config/json", EtcdEndpoints: []string{endpoint}, EtcdNamespace: namespace}
	send := testWebSocket(t, testWebSocketServerWithConfig(t, cfg))
	login, err := proto.Marshal(&gamev1.QuickLoginRequest{Username: "帧同步发现"})
	if err != nil {
		t.Fatal(err)
	}
	if reply := send(1, gamev1.CommandQuickLogin, login); reply.Code != 0 {
		t.Fatalf("登录失败: %v", reply)
	}
	lookup := func(id uint64) *gamev1.GetFrameSyncEndpointsResponse {
		t.Helper()
		reply := send(id, gamev1.CommandGetFrameSyncEndpoints, nil)
		var result gamev1.GetFrameSyncEndpointsResponse
		if reply.Code != 0 {
			t.Fatalf("读取 etcd 地址失败: %v", reply)
		}
		if err := proto.Unmarshal(reply.Body, &result); err != nil {
			t.Fatal(err)
		}
		return &result
	}
	result := lookup(2)
	nodes := []string{}
	for _, instance := range result.Instances {
		nodes = append(nodes, instance.WebsocketUrl)
	}
	if result.WebsocketUrl != first || !slices.Equal(nodes, []string{first, second}) {
		t.Fatalf("在线实例或兼容地址不正确: %v", result)
	}
	if _, err := client.Revoke(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if got := lookup(3); got.WebsocketUrl != second || len(got.Instances) != 1 || got.Instances[0].WebsocketUrl != second {
		t.Fatalf("摘除节点后的入口不正确: %v", got)
	}
	if _, err := client.Revoke(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	if got := lookup(4); got.WebsocketUrl != "" || got.KcpUrl != "" || len(got.Instances) != 0 {
		t.Fatalf("无在线节点时仍返回地址: %v", got)
	}
}
