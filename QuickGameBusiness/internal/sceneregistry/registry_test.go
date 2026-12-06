package sceneregistry

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"example.local/demo/internal/platform/config"
	mvccpb "go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func TestValidateRoomRejectsUntrustedAddressAndMalformedRegistration(t *testing.T) {
	valid := Room{RoomID: "room-a", Name: "房间 A", RealmID: 7, Address: "127.0.0.1:9021", Incarnation: "0123456789abcdef"}
	for _, tc := range []struct {
		name string
		edit func(*Room)
	}{
		{"remote address", func(r *Room) { r.Address = "192.0.2.1:9021" }},
		{"invalid room id", func(r *Room) { r.RoomID = "../x" }},
		{"empty incarnation", func(r *Room) { r.Incarnation = "" }},
		{"missing realm", func(r *Room) { r.RealmID = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			room := valid
			tc.edit(&room)
			data, _ := json.Marshal(room)
			if _, err := validateRoomValue("room-a", data); err == nil {
				t.Fatal("untrusted registration was accepted")
			}
		})
	}
	if ip := net.ParseIP("127.0.0.1"); ip == nil {
		t.Fatal("test requires loopback support")
	}
}

func TestResolveRejectsInvalidRegistrationJSON(t *testing.T) {
	reader := registryReaderStub{values: map[string][]byte{"/test/scene-rooms/room-a": []byte(`{"room_id":"room-a","address":"localhost:90"}`)}}
	if _, err := Resolve(context.Background(), reader, "test", "room-a", 7); err == nil {
		t.Fatal("incomplete registration JSON was accepted")
	}
}

func TestListFiltersByRealmAndBoundsDirectory(t *testing.T) {
	encode := func(id string, realm uint32) []byte {
		data, _ := json.Marshal(Room{RoomID: id, Name: "房间", RealmID: realm, Address: "127.0.0.1:9021", Incarnation: "incarnation"})
		return data
	}
	reader := registryReaderStub{values: map[string][]byte{
		"/test/scene-rooms/a": encode("a", 7),
		"/test/scene-rooms/b": encode("b", 8),
	}}
	rooms, err := List(context.Background(), reader, "test", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 || rooms[0].RoomID != "a" {
		t.Fatalf("realm filter returned %+v", rooms)
	}
	for i := 0; i <= MaxRooms; i++ {
		id := fmt.Sprintf("r%02d", i)
		reader.values["/test/scene-rooms/"+id] = encode(id, 7)
	}
	if _, err := List(context.Background(), reader, "test", 7); err == nil {
		t.Fatal("oversized registry directory was accepted")
	}
}

func TestListRealmLimitIsIndependentFromOtherRealms(t *testing.T) {
	encode := func(id string, realm uint32) []byte {
		data, _ := json.Marshal(Room{RoomID: id, Name: "房间", RealmID: realm, Address: "127.0.0.1:9021", Incarnation: "incarnation"})
		return data
	}
	values := map[string][]byte{}
	for i := 0; i < MaxRooms+10; i++ {
		id := fmt.Sprintf("foreign-%03d", i)
		values[roomRealmKey("test", 8, id)] = encode(id, 8)
	}
	values[roomRealmKey("test", 7, "target")] = encode("target", 7)
	rooms, err := List(context.Background(), registryReaderStub{values: values}, "test", 7)
	if err != nil {
		t.Fatalf("other realm directory size affected result: %v", err)
	}
	if len(rooms) != 1 || rooms[0].RoomID != "target" {
		t.Fatalf("realm list = %+v", rooms)
	}
}

func TestListDoesNotCountMirroredLegacyRegistrationTwice(t *testing.T) {
	data, _ := json.Marshal(Room{RoomID: "shared", Name: "兼容房间", RealmID: 7, Address: "127.0.0.1:9021", Incarnation: "same"})
	reader := registryReaderStub{values: map[string][]byte{
		roomKey("test", "shared"):         data,
		roomRealmKey("test", 7, "shared"): data,
	}}
	rooms, err := List(context.Background(), reader, "test", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 1 || rooms[0].RoomID != "shared" {
		t.Fatalf("mirrored registration counted more than once: %+v", rooms)
	}
}

type registryReaderStub struct{ values map[string][]byte }

func (s registryReaderStub) Get(_ context.Context, key string, options ...clientv3.OpOption) (*clientv3.GetResponse, error) {
	op := clientv3.OpGet(key, options...)
	resp := &clientv3.GetResponse{}
	keys := make([]string, 0, len(s.values))
	for storedKey := range s.values {
		if storedKey == key || op.IsOptsWithPrefix() && strings.HasPrefix(storedKey, key) {
			keys = append(keys, storedKey)
		}
	}
	sort.Strings(keys)
	for _, storedKey := range keys {
		if op.Limit() > 0 && int64(len(resp.Kvs)) >= op.Limit() {
			resp.More = true
			break
		}
		resp.Kvs = append(resp.Kvs, &mvccpb.KeyValue{Key: []byte(storedKey), Value: s.values[storedKey]})
	}
	return resp, nil
}

func TestRoomKeyUsesNamespaceAndEscapesNoComponents(t *testing.T) {
	if got := roomKey("/game/dev/", "room-1"); got != "/game/dev/scene-rooms/room-1" {
		t.Fatalf("room key = %q", got)
	}
}

func TestLeaseMonitorStopsBeforeLocalExpiryWhenKeepaliveStalls(t *testing.T) {
	ttl := 300 * time.Millisecond
	started := time.Now()
	var calls int
	pulse := func(ctx context.Context) (time.Duration, error) {
		calls++
		if calls == 1 {
			return ttl, nil
		}
		<-ctx.Done()
		return 0, ctx.Err()
	}
	ready, lost, done := make(chan error, 1), make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { defer close(done); monitorLease(ctx, started, ttl, pulse, ready, func() { close(lost) }) }()
	select {
	case err := <-ready:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("lease monitor did not confirm its first keepalive")
	}
	select {
	case <-lost:
		if elapsed := time.Since(started); elapsed >= ttl {
			t.Fatalf("service stop came after lease TTL: %s >= %s", elapsed, ttl)
		}
	case <-time.After(time.Second):
		t.Fatal("stalled keepalive did not stop service")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("lease monitor did not exit after loss")
	}
}

func TestLeaseMonitorCancellationIsNotLeaseLoss(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ttl := time.Second
	ready, lost, done := make(chan error, 1), make(chan struct{}), make(chan struct{})
	pulse := func(context.Context) (time.Duration, error) { return ttl, nil }
	go func() { defer close(done); monitorLease(ctx, time.Now(), ttl, pulse, ready, func() { close(lost) }) }()
	select {
	case err := <-ready:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("lease monitor did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("lease monitor did not stop on cancellation")
	}
	select {
	case <-lost:
		t.Fatal("normal cancellation was reported as lease loss")
	default:
	}
}

func TestRegistrationRejectsDuplicateRoomAndStopsOnLeaseLoss(t *testing.T) {
	endpoints := strings.TrimSpace(os.Getenv("GAME_TEST_ETCD_ENDPOINTS"))
	if endpoints == "" {
		t.Skip("set GAME_TEST_ETCD_ENDPOINTS to run the etcd lease integration test")
	}
	cfg := config.SceneConfig{Addr: "127.0.0.1:19021", Key: strings.Repeat("s", 32), RoomID: "test-" + fmt.Sprint(time.Now().UnixNano()), RoomName: "租约测试", RealmID: 9, Etcd: config.SceneEtcdConfig{Endpoints: strings.Split(endpoints, ","), Namespace: "test/scene-registry", LeaseTTL: 5, Timeout: 2 * time.Second}}
	for i := range cfg.Etcd.Endpoints {
		cfg.Etcd.Endpoints[i] = strings.TrimSpace(cfg.Etcd.Endpoints[i])
	}
	if ca := os.Getenv("GAME_ETCD_CA"); ca != "" {
		cfg.Etcd.CA = ca
	}
	if cert := os.Getenv("GAME_ETCD_CERT"); cert != "" {
		cfg.Etcd.Cert = cert
	}
	if key := os.Getenv("GAME_ETCD_KEY"); key != "" {
		cfg.Etcd.Key = key
	}
	cfg.Etcd.User, cfg.Etcd.Password = os.Getenv("GAME_ETCD_USER"), os.Getenv("GAME_ETCD_PASSWORD")
	client, err := NewClient(cfg.Etcd)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	lost := make(chan struct{})
	registration, err := Start(ctx, client, cfg, cfg.Addr, func() { close(lost) })
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := client.Get(ctx, roomKey(cfg.Etcd.Namespace, cfg.RoomID))
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy.Kvs) != 1 || legacy.Kvs[0].Lease != int64(registration.lease) {
		t.Fatal("new registration is not mirrored at the legacy key with the same lease")
	}
	if _, err := Start(ctx, client, cfg, cfg.Addr, nil); err == nil {
		t.Fatal("second process replaced an existing room ID")
	}
	if _, err := client.Revoke(ctx, registration.lease); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lost:
	case <-ctx.Done():
		t.Fatal("lease loss did not stop the scene service")
	}
	if err := registration.Close(ctx); err != nil {
		t.Fatal(err)
	}
}
