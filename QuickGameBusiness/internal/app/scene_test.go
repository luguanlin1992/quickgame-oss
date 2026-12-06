package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
	"example.local/demo/internal/battle"
	"example.local/demo/internal/leaderboard"
	"example.local/demo/internal/platform/config"
	demoplayer "example.local/demo/internal/player"
	"example.local/demo/internal/scene"
	"example.local/demo/internal/sceneregistry"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	mvccpb "go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// worldSceneClient 保留真实 World 的身份、成员凭据、重启和快照语义，只省去网络传输。
type worldSceneClient struct {
	mu            sync.Mutex
	w             *scene.World
	snapshots     int
	viewSnapshots int
	pollViews     int
	pollRequests  []*scenev1.PollViewsRequest
	heartbeats    []*scenev1.HeartbeatRequest
	closed        int
	healthErr     error
	healthStatus  scenev1.Status
}

// aoiTestSceneClient 在真实 World RPC 语义外记录 AOI 调用，并可注入迟到或空批次响应。
type aoiTestSceneClient struct {
	sceneClient
	viewSnapshot *gamev1.SceneSnapshot
	updates      []*scenev1.ViewUpdate
	wrongUpdate  *scenev1.ViewUpdate
	onPoll       func()
}

func (c *aoiTestSceneClient) ViewSnapshot(ctx context.Context, req *scenev1.ViewSnapshotRequest) (*scenev1.ViewSnapshotResponse, error) {
	if c.viewSnapshot != nil {
		return &scenev1.ViewSnapshotResponse{Status: scenev1.Status_STATUS_OK, Identity: req.Identity, Membership: req.Membership, Snapshot: proto.Clone(c.viewSnapshot).(*gamev1.SceneSnapshot)}, nil
	}
	return c.sceneClient.(interface {
		ViewSnapshot(context.Context, *scenev1.ViewSnapshotRequest) (*scenev1.ViewSnapshotResponse, error)
	}).ViewSnapshot(ctx, req)
}

func (c *aoiTestSceneClient) PollViews(ctx context.Context, req *scenev1.PollViewsRequest) (*scenev1.PollViewsResponse, error) {
	if c.onPoll != nil {
		c.onPoll()
	}
	if recorder, ok := c.sceneClient.(*worldSceneClient); ok {
		recorder.mu.Lock()
		recorder.pollViews++
		recorder.pollRequests = append(recorder.pollRequests, proto.Clone(req).(*scenev1.PollViewsRequest))
		recorder.mu.Unlock()
	}
	updates := c.updates
	if c.wrongUpdate != nil {
		updates = []*scenev1.ViewUpdate{c.wrongUpdate}
	}
	return &scenev1.PollViewsResponse{Status: scenev1.Status_STATUS_OK, Updates: updates}, nil
}

func (c *aoiTestSceneClient) Heartbeat(ctx context.Context, req *scenev1.HeartbeatRequest) (*scenev1.HeartbeatResponse, error) {
	if recorder, ok := c.sceneClient.(*worldSceneClient); ok {
		recorder.mu.Lock()
		recorder.heartbeats = append(recorder.heartbeats, proto.Clone(req).(*scenev1.HeartbeatRequest))
		recorder.mu.Unlock()
	}
	return &scenev1.HeartbeatResponse{Status: scenev1.Status_STATUS_OK, LatestSeq: 23}, nil
}

type realmLeaderboardSource struct{ revisionRealm, rowsRealm uint32 }

func (s *realmLeaderboardSource) LeaderboardRevision(_ context.Context, realm uint32) (int64, error) {
	s.revisionRealm = realm
	return 2, nil
}
func (s *realmLeaderboardSource) TopWins(_ context.Context, realm uint32, _ int) (int64, []battle.WinEntry, error) {
	s.rowsRealm = realm
	return 2, []battle.WinEntry{{PlayerID: 91, Wins: 6}}, nil
}

func TestSceneRuntimeLeaderboardUsesAuthenticatedRealm(t *testing.T) {
	source := &realmLeaderboardSource{}
	board, err := leaderboard.New(source, nil, "unit")
	if err != nil {
		t.Fatal(err)
	}
	runtime := &sceneRuntime{leaderboard: board}
	identity := player.RequestIdentity{Key: ownership.Key{RealmID: 29, PlayerID: 77}}
	response, err := runtime.Leaderboard(context.Background(), identity, &gamev1.SceneLeaderboardRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if source.revisionRealm != 29 || source.rowsRealm != 29 {
		t.Fatalf("queried realms revision=%d rows=%d, want authenticated realm 29", source.revisionRealm, source.rowsRealm)
	}
	if len(response.Entries) != 1 || response.Entries[0].PlayerId != 91 || response.Entries[0].Wins != 6 {
		t.Fatalf("unexpected response: %+v", response)
	}
}

type roomRegistryStub struct {
	values map[string][]byte
	err    error
}

func (s roomRegistryStub) Get(_ context.Context, key string, _ ...clientv3.OpOption) (*clientv3.GetResponse, error) {
	if s.err != nil {
		return nil, s.err
	}
	resp := &clientv3.GetResponse{}
	for k, value := range s.values {
		if k == key || strings.HasPrefix(k, key) {
			resp.Kvs = append(resp.Kvs, &mvccpb.KeyValue{Key: []byte(k), Value: value})
		}
	}
	return resp, nil
}

func TestSceneRoomsUsesAuthenticatedRealmAndHidesRegistryAddress(t *testing.T) {
	encode := func(id, name, address string, realm uint32) []byte {
		value, _ := json.Marshal(sceneregistry.Room{RoomID: id, Name: name, Address: address, RealmID: realm, Incarnation: "incarnation"})
		return value
	}
	runtime := &sceneRuntime{discovery: true, namespace: "game/dev", registry: roomRegistryStub{values: map[string][]byte{
		"/game/dev/scene-rooms/a": encode("a", "甲房", "127.0.0.1:9001", 9),
		"/game/dev/scene-rooms/b": encode("b", "乙房", "127.0.0.1:9002", 9),
		"/game/dev/scene-rooms/c": encode("c", "别区房", "127.0.0.1:9003", 10),
	}}, roomHealth: func(_ context.Context, address string) (uint32, error) {
		if address == "127.0.0.1:9002" {
			return 0, errors.New("offline")
		}
		return 3, nil
	}}
	response, err := runtime.Rooms(context.Background(), player.RequestIdentity{Key: ownership.Key{RealmID: 9, PlayerID: 1}}, &gamev1.SceneRoomsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Rooms) != 1 || response.Rooms[0].RoomId != "a" || response.Rooms[0].Name != "甲房" || response.Rooms[0].MemberCount != 3 {
		t.Fatalf("unexpected rooms: %+v", response.Rooms)
	}
	if fields := response.Rooms[0].ProtoReflect().Descriptor().Fields(); fields.Len() != 3 {
		t.Fatalf("room response exposes %d fields, want only id/name/count", fields.Len())
	}
}

type healthOnlySceneClient struct {
	sceneClient
	memberCount uint32
}

func (c healthOnlySceneClient) Health(context.Context, *scenev1.HealthRequest) (*scenev1.HealthResponse, error) {
	return &scenev1.HealthResponse{Status: scenev1.Status_STATUS_OK, MemberCount: c.memberCount}, nil
}

func TestSceneRoomsLegacyModeReturnsDefaultRoom(t *testing.T) {
	runtime := &sceneRuntime{client: healthOnlySceneClient{memberCount: 4}, timeout: time.Second}
	response, err := runtime.Rooms(context.Background(), player.RequestIdentity{Key: ownership.Key{RealmID: 9, PlayerID: 1}}, &gamev1.SceneRoomsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Rooms) != 1 || response.Rooms[0].RoomId != "default" || response.Rooms[0].MemberCount != 4 {
		t.Fatalf("unexpected default room response: %+v", response.Rooms)
	}
}

func TestSceneRoomsRequiresAuthenticatedRealm(t *testing.T) {
	runtime := &sceneRuntime{}
	if _, err := runtime.Rooms(context.Background(), player.RequestIdentity{}, &gamev1.SceneRoomsRequest{}); err == nil {
		t.Fatal("room listing accepted an identity without a realm")
	}
}

func TestSceneEnterRequestCarriesRoomIDWithoutChangingExistingField(t *testing.T) {
	desc := (&gamev1.SceneEnterRequest{}).ProtoReflect().Descriptor().Fields()
	roomField := desc.ByName("room_id")
	if roomField == nil || roomField.Number() != 2 {
		t.Fatalf("SceneEnterRequest room_id field=%v, want field 2", roomField)
	}
	if sequence := desc.ByName("enter_sequence"); sequence == nil || sequence.Number() != 1 {
		t.Fatalf("enter_sequence field changed: %v", sequence)
	}
}

func TestSceneEnterRoutesByRegisteredRoomAndRequiresLeaveToSwitch(t *testing.T) {
	encode := func(id, address string) []byte {
		value, _ := json.Marshal(sceneregistry.Room{RoomID: id, Name: id, Address: address, RealmID: 3, Incarnation: "inc-" + id})
		return value
	}
	worldA, _ := scene.NewWorld(scene.Options{})
	worldB, _ := scene.NewWorld(scene.Options{})
	clientA, clientB := &worldSceneClient{w: worldA}, &worldSceneClient{w: worldB}
	life, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	runtime := &sceneRuntime{discovery: true, namespace: "game/dev", registry: roomRegistryStub{values: map[string][]byte{
		"/game/dev/scene-room-realms/3/a": encode("a", "127.0.0.1:9001"),
		"/game/dev/scene-room-realms/3/b": encode("b", "127.0.0.1:9002"),
	}}, roomClients: map[string]sceneClient{}, roomClient: func(address string) (sceneClient, error) {
		if address == "127.0.0.1:9001" {
			return clientA, nil
		}
		return clientB, nil
	}, timeout: time.Second, subscriptions: map[sceneIdentity]sceneSubscription{}, instances: map[uint32]string{}, realmRevision: map[uint32]uint64{}, pendingEnters: map[ownership.Key]int{}, maxSubscriptions: 8, life: life, cancel: cancel}
	id := testSceneID(99, 1, 1)
	entered, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1, RoomId: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Move(context.Background(), id, &gamev1.SceneMoveRequest{Membership: entered.Membership, InputSequence: 1, DirectionX: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 2, RoomId: "b"}); err == nil {
		t.Fatal("switched rooms without leaving")
	}
	snapA, _ := worldA.SnapshotContext(context.Background(), 3)
	snapB, _ := worldB.SnapshotContext(context.Background(), 3)
	if snapA == nil || len(snapA.Players) != 1 || snapB != nil {
		t.Fatalf("room routing leaked: room a=%v, room b=%v", snapA, snapB)
	}
	if _, err := runtime.Leave(context.Background(), id, &gamev1.SceneLeaveRequest{Membership: entered.Membership}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 2, RoomId: "b"}); err != nil {
		t.Fatal(err)
	}
}

type fixedSnapshotSceneClient struct {
	sceneClient
	snapshot *gamev1.SceneSnapshot
}

func (c fixedSnapshotSceneClient) Snapshot(context.Context, *scenev1.SnapshotRequest) (*scenev1.SnapshotResponse, error) {
	return &scenev1.SnapshotResponse{Status: scenev1.Status_STATUS_OK, Snapshot: c.snapshot}, nil
}
func (c fixedSnapshotSceneClient) ViewSnapshot(_ context.Context, req *scenev1.ViewSnapshotRequest) (*scenev1.ViewSnapshotResponse, error) {
	return &scenev1.ViewSnapshotResponse{Status: scenev1.Status_STATUS_OK, Identity: req.Identity, Membership: req.Membership, Snapshot: c.snapshot}, nil
}

func TestDiscoveredSnapshotRejectsNewInstanceBehindOldMembership(t *testing.T) {
	value, _ := json.Marshal(sceneregistry.Room{RoomID: "room-a", Name: "A", Address: "127.0.0.1:9001", RealmID: 3, Incarnation: "inc-a"})
	identity := testSceneID(77, 1, 1)
	client := fixedSnapshotSceneClient{snapshot: &gamev1.SceneSnapshot{InstanceId: "new-world-instance", RealmId: 3}}
	runtime := &sceneRuntime{discovery: true, namespace: "game/dev", registry: roomRegistryStub{values: map[string][]byte{"/game/dev/scene-room-realms/3/room-a": value}}, timeout: time.Second, client: client, subscriptions: map[sceneIdentity]sceneSubscription{sceneIdentityOf(identity): {identity: identity, membership: "old-membership", roomID: "room-a", incarnation: "inc-a", instanceID: "old-world-instance", client: client}}, realmRevision: map[uint32]uint64{}}
	if _, err := runtime.Snapshot(context.Background(), identity, &gamev1.SceneSnapshotRequest{Membership: "old-membership"}); err == nil {
		t.Fatal("old membership received a snapshot from a restarted world")
	}
	if _, err := runtime.lookup(identity, "old-membership"); err == nil {
		t.Fatal("stale instance subscription remained active")
	}
}

func TestDiscoveredSnapshotRejectsChangedDirectoryIncarnation(t *testing.T) {
	value, _ := json.Marshal(sceneregistry.Room{RoomID: "room-a", Name: "A", Address: "127.0.0.1:9001", RealmID: 3, Incarnation: "inc-new"})
	identity := testSceneID(76, 1, 1)
	client := fixedSnapshotSceneClient{snapshot: &gamev1.SceneSnapshot{InstanceId: "new-world-instance", RealmId: 3}}
	runtime := &sceneRuntime{discovery: true, namespace: "game/dev", registry: roomRegistryStub{values: map[string][]byte{"/game/dev/scene-room-realms/3/room-a": value}}, timeout: time.Second, client: client, subscriptions: map[sceneIdentity]sceneSubscription{sceneIdentityOf(identity): {identity: identity, membership: "old-membership", roomID: "room-a", incarnation: "inc-old", instanceID: "old-world-instance", client: client}}, realmRevision: map[uint32]uint64{}}
	if _, err := runtime.Snapshot(context.Background(), identity, &gamev1.SceneSnapshotRequest{Membership: "old-membership"}); err == nil {
		t.Fatal("old registration incarnation read a restarted room")
	}
	if _, err := runtime.lookup(identity, "old-membership"); err == nil {
		t.Fatal("changed registration kept the old subscription")
	}
}

type failedLeaveSceneClient struct {
	sceneClient
	err error
}

func (c failedLeaveSceneClient) Leave(context.Context, *scenev1.LeaveRequest) (*scenev1.LeaveResponse, error) {
	return nil, c.err
}

func TestDiscoveredLeaveUnknownResultKeepsSubscriptionAndBlocksSwitch(t *testing.T) {
	encode := func(id, address string) []byte {
		data, _ := json.Marshal(sceneregistry.Room{RoomID: id, Name: id, Address: address, RealmID: 3, Incarnation: "inc-" + id})
		return data
	}
	identity := testSceneID(78, 1, 1)
	oldClient := failedLeaveSceneClient{err: status.Error(codes.DeadlineExceeded, "response lost")}
	newClient := &worldSceneClient{w: func() *scene.World { w, _ := scene.NewWorld(scene.Options{}); return w }()}
	runtime := &sceneRuntime{discovery: true, namespace: "game/dev", registry: roomRegistryStub{values: map[string][]byte{
		"/game/dev/scene-room-realms/3/room-a": encode("room-a", "127.0.0.1:9001"),
		"/game/dev/scene-room-realms/3/room-b": encode("room-b", "127.0.0.1:9002"),
	}}, roomClients: map[string]sceneClient{}, roomClient: func(address string) (sceneClient, error) {
		if address == "127.0.0.1:9001" {
			return oldClient, nil
		}
		return newClient, nil
	}, timeout: time.Second, subscriptions: map[sceneIdentity]sceneSubscription{sceneIdentityOf(identity): {identity: identity, membership: "membership", roomID: "room-a", incarnation: "inc-room-a", client: oldClient}}, realmRevision: map[uint32]uint64{}, maxSubscriptions: 8}
	if _, err := runtime.Leave(context.Background(), identity, &gamev1.SceneLeaveRequest{Membership: "membership"}); err == nil {
		t.Fatal("unknown Leave result returned success")
	}
	if _, err := runtime.lookup(identity, "membership"); err != nil {
		t.Fatalf("unknown Leave result discarded subscription: %v", err)
	}
	if _, err := runtime.Enter(context.Background(), identity, &gamev1.SceneEnterRequest{EnterSequence: 2, RoomId: "room-b"}); err == nil {
		t.Fatal("switched room after unknown Leave result")
	}
}

type roomRestartOnEnterClient struct {
	sceneClient
	values map[string][]byte
	calls  int
}

func (c *roomRestartOnEnterClient) Enter(context.Context, *scenev1.EnterRequest) (*scenev1.EnterResponse, error) {
	c.calls++
	if c.calls == 1 {
		value, _ := json.Marshal(sceneregistry.Room{RoomID: "room-a", Name: "A", Address: "127.0.0.1:9001", RealmID: 3, Incarnation: "inc-new"})
		c.values["/game/dev/scene-room-realms/3/room-a"] = value
	}
	return nil, status.Error(codes.Unavailable, "enter outcome unknown")
}

func TestEnterUnknownResultDoesNotRetryAcrossRoomIncarnation(t *testing.T) {
	values := map[string][]byte{}
	oldValue, _ := json.Marshal(sceneregistry.Room{RoomID: "room-a", Name: "A", Address: "127.0.0.1:9001", RealmID: 3, Incarnation: "inc-old"})
	values["/game/dev/scene-room-realms/3/room-a"] = oldValue
	client := &roomRestartOnEnterClient{values: values}
	runtime := &sceneRuntime{discovery: true, namespace: "game/dev", registry: roomRegistryStub{values: values}, roomClients: map[string]sceneClient{}, roomClient: func(string) (sceneClient, error) { return client, nil }, timeout: time.Second, subscriptions: map[sceneIdentity]sceneSubscription{}, instances: map[uint32]string{}, realmRevision: map[uint32]uint64{}, pendingEnters: map[ownership.Key]int{}, maxSubscriptions: 4}
	_, err := runtime.Enter(context.Background(), testSceneID(75, 1, 1), &gamev1.SceneEnterRequest{EnterSequence: 5, RoomId: "room-a"})
	if !errors.Is(err, persistence.ErrResultUnknown) {
		t.Fatalf("Enter error = %v, want result unknown after restart", err)
	}
	if client.calls != 1 {
		t.Fatalf("Enter RPC calls=%d, want no retry on replacement process", client.calls)
	}
}

type closeProbeSceneClient struct {
	sceneClient
	closed int
}

func (c *closeProbeSceneClient) Close() error { c.closed++; return nil }

func TestDiscoveredRoomReplacementClosesOldIncarnationConnection(t *testing.T) {
	old := &closeProbeSceneClient{}
	runtime := &sceneRuntime{roomClients: map[string]sceneClient{"room-a\x00old": old}, roomClient: func(string) (sceneClient, error) { return &closeProbeSceneClient{}, nil }, subscriptions: map[sceneIdentity]sceneSubscription{}}
	if _, err := runtime.discoveredRoomClient(sceneregistry.Room{RoomID: "room-a", Address: "127.0.0.1:9001", Incarnation: "new"}); err != nil {
		t.Fatal(err)
	}
	if old.closed != 1 {
		t.Fatalf("old incarnation connection closed %d times, want 1", old.closed)
	}
}

type transientRoomResolveRegistry struct{ roomRegistryStub }

func (r transientRoomResolveRegistry) Get(ctx context.Context, key string, options ...clientv3.OpOption) (*clientv3.GetResponse, error) {
	if key == "/game/dev/scene-room-realms/3/room-a" {
		return nil, errors.New("temporary etcd timeout")
	}
	return r.roomRegistryStub.Get(ctx, key, options...)
}

func TestTransientRoomResolveFailureKeepsSubscription(t *testing.T) {
	value, _ := json.Marshal(sceneregistry.Room{RoomID: "room-a", Name: "A", Address: "127.0.0.1:9001", RealmID: 3, Incarnation: "inc-a"})
	identity := testSceneID(79, 1, 1)
	client := &worldSceneClient{}
	runtime := &sceneRuntime{discovery: true, namespace: "game/dev", registry: transientRoomResolveRegistry{roomRegistryStub{values: map[string][]byte{"/game/dev/scene-room-realms/3/room-a": value}}}, timeout: time.Second, subscriptions: map[sceneIdentity]sceneSubscription{sceneIdentityOf(identity): {identity: identity, membership: "membership", roomID: "room-a", incarnation: "inc-a", instanceID: "instance", client: client}}, realmRevision: map[uint32]uint64{}}
	runtime.pollDiscoveredRooms(context.Background())
	if _, err := runtime.lookup(identity, "membership"); err != nil {
		t.Fatalf("transient directory failure discarded a live membership: %v", err)
	}
	if runtime.failures.Load() == 0 {
		t.Fatal("transient directory failure was not recorded")
	}
}

func discoveryRoomRuntime(count int, check func(context.Context, string) (uint32, error)) *sceneRuntime {
	values := make(map[string][]byte, count)
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("room-%02d", i)
		value, _ := json.Marshal(sceneregistry.Room{RoomID: id, Name: id, RealmID: 9, Address: fmt.Sprintf("127.0.0.1:%d", 9000+i), Incarnation: "incarnation"})
		values[fmt.Sprintf("/game/dev/scene-room-realms/9/%s", id)] = value
	}
	return &sceneRuntime{discovery: true, namespace: "game/dev", registry: roomRegistryStub{values: values}, roomHealth: check}
}

func TestSceneRoomsChecksAll64RoomsBeforeReturning(t *testing.T) {
	var checked atomic.Int32
	runtime := discoveryRoomRuntime(sceneregistry.MaxRooms, func(ctx context.Context, _ string) (uint32, error) {
		select {
		case <-time.After(350 * time.Millisecond):
			checked.Add(1)
			return 1, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	})
	response, err := runtime.Rooms(context.Background(), player.RequestIdentity{Key: ownership.Key{RealmID: 9, PlayerID: 1}}, &gamev1.SceneRoomsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if checked.Load() != sceneregistry.MaxRooms || len(response.Rooms) != sceneregistry.MaxRooms {
		t.Fatalf("returned %d of %d checks / rooms", checked.Load(), len(response.Rooms))
	}
}

func TestSceneRoomsReturnsErrorWhenCallerCancels(t *testing.T) {
	started := make(chan struct{}, 1)
	runtime := discoveryRoomRuntime(1, func(ctx context.Context, _ string) (uint32, error) {
		started <- struct{}{}
		<-ctx.Done()
		return 0, ctx.Err()
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := runtime.Rooms(ctx, player.RequestIdentity{Key: ownership.Key{RealmID: 9, PlayerID: 1}}, &gamev1.SceneRoomsRequest{})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("health check did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled refresh returned a successful partial list")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled refresh did not stop")
	}
}

func TestSceneRoomsHealthChecksHaveGlobalConcurrencyLimit(t *testing.T) {
	const requestCount = 8
	var active, peak atomic.Int32
	release := make(chan struct{})
	runtime := discoveryRoomRuntime(64, func(ctx context.Context, _ string) (uint32, error) {
		current := active.Add(1)
		for {
			old := peak.Load()
			if current <= old || peak.CompareAndSwap(old, current) {
				break
			}
		}
		defer active.Add(-1)
		select {
		case <-release:
			return 1, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	})
	identity := player.RequestIdentity{Key: ownership.Key{RealmID: 9, PlayerID: 1}}
	var done sync.WaitGroup
	done.Add(requestCount)
	for i := 0; i < requestCount; i++ {
		go func() {
			defer done.Done()
			_, _ = runtime.Rooms(context.Background(), identity, &gamev1.SceneRoomsRequest{})
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	finished := make(chan struct{})
	go func() { done.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent room refreshes did not finish")
	}
	if peak.Load() > maxConcurrentRoomHealthChecks {
		t.Fatalf("peak health checks=%d exceeds global cap %d", peak.Load(), maxConcurrentRoomHealthChecks)
	}
}

type gatedSceneClient struct {
	sceneClient
	started chan struct{}
	release chan struct{}
}

type snapshotFailureClient struct{ *worldSceneClient }

type lostEnterReplyClient struct {
	sceneClient
	mu        sync.Mutex
	sequences []uint64
}

func (c *lostEnterReplyClient) Enter(ctx context.Context, req *scenev1.EnterRequest) (*scenev1.EnterResponse, error) {
	c.mu.Lock()
	c.sequences = append(c.sequences, req.EnterSequence)
	call := len(c.sequences)
	c.mu.Unlock()
	resp, err := c.sceneClient.Enter(ctx, req)
	if err == nil && call == 1 {
		return nil, status.Error(codes.Unavailable, "simulated lost Enter reply")
	}
	return resp, err
}

type unavailableEnterClient struct {
	sceneClient
	mu        sync.Mutex
	sequences []uint64
}

func (c *unavailableEnterClient) Enter(_ context.Context, req *scenev1.EnterRequest) (*scenev1.EnterResponse, error) {
	c.mu.Lock()
	c.sequences = append(c.sequences, req.EnterSequence)
	c.mu.Unlock()
	return nil, status.Error(codes.Unavailable, "scene server is restarting")
}

func (c *snapshotFailureClient) PollViews(context.Context, *scenev1.PollViewsRequest) (*scenev1.PollViewsResponse, error) {
	return nil, status.Error(codes.Unavailable, "temporary scene outage")
}

func (c *gatedSceneClient) PollViews(ctx context.Context, _ *scenev1.PollViewsRequest) (*scenev1.PollViewsResponse, error) {
	close(c.started)
	select {
	case <-c.release:
		return &scenev1.PollViewsResponse{Status: scenev1.Status_STATUS_OK}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *worldSceneClient) Enter(ctx context.Context, req *scenev1.EnterRequest) (*scenev1.EnterResponse, error) {
	return c.w.EnterContext(ctx, req, time.Now())
}
func (c *worldSceneClient) Move(ctx context.Context, req *scenev1.MoveRequest) (*scenev1.MoveResponse, error) {
	return c.w.MoveContext(ctx, req, time.Now())
}
func (c *worldSceneClient) PlaceBomb(ctx context.Context, req *scenev1.PlaceBombRequest) (*scenev1.PlaceBombResponse, error) {
	return c.w.PlaceBombContext(ctx, req, time.Now())
}
func (c *worldSceneClient) PendingResults(ctx context.Context, req *scenev1.PendingResultsRequest) (*scenev1.PendingResultsResponse, error) {
	results, err := c.w.PendingResultsContext(ctx, int(req.GetLimit()))
	if err != nil {
		return nil, err
	}
	return &scenev1.PendingResultsResponse{Status: scenev1.Status_STATUS_OK, Results: results}, nil
}
func (c *worldSceneClient) AckResult(ctx context.Context, req *scenev1.AckResultRequest) (*scenev1.AckResultResponse, error) {
	code, err := c.w.AckResultContext(ctx, req.GetRealmId(), req.GetBattleId(), time.Now())
	return &scenev1.AckResultResponse{Status: code}, err
}
func (c *worldSceneClient) Heartbeat(ctx context.Context, req *scenev1.HeartbeatRequest) (*scenev1.HeartbeatResponse, error) {
	c.mu.Lock()
	c.heartbeats = append(c.heartbeats, proto.Clone(req).(*scenev1.HeartbeatRequest))
	world := c.w
	c.mu.Unlock()
	return world.HeartbeatContext(ctx, req, time.Now())
}
func (c *worldSceneClient) Leave(ctx context.Context, req *scenev1.LeaveRequest) (*scenev1.LeaveResponse, error) {
	return c.w.LeaveContext(ctx, req, time.Now())
}
func (c *worldSceneClient) Snapshot(ctx context.Context, req *scenev1.SnapshotRequest) (*scenev1.SnapshotResponse, error) {
	c.mu.Lock()
	c.snapshots++
	world := c.w
	c.mu.Unlock()
	snap, err := world.SnapshotContext(ctx, req.RealmId)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, status.Error(codes.NotFound, "scene does not exist")
	}
	return &scenev1.SnapshotResponse{Status: scenev1.Status_STATUS_OK, Snapshot: snap}, nil
}
func (c *worldSceneClient) ViewSnapshot(ctx context.Context, req *scenev1.ViewSnapshotRequest) (*scenev1.ViewSnapshotResponse, error) {
	c.mu.Lock()
	c.viewSnapshots++
	world := c.w
	c.mu.Unlock()
	view, err := world.ViewSnapshotContext(ctx, req.GetIdentity(), req.GetMembership())
	if err != nil {
		return nil, err
	}
	return &scenev1.ViewSnapshotResponse{Status: scenev1.Status_STATUS_OK, Identity: req.Identity, Membership: req.Membership, Snapshot: view}, nil
}
func (c *worldSceneClient) PollViews(ctx context.Context, req *scenev1.PollViewsRequest) (*scenev1.PollViewsResponse, error) {
	c.mu.Lock()
	c.pollViews++
	c.pollRequests = append(c.pollRequests, proto.Clone(req).(*scenev1.PollViewsRequest))
	world := c.w
	c.mu.Unlock()
	refs := make([]scene.ViewRef, 0, len(req.GetViews()))
	for _, ref := range req.GetViews() {
		if ref != nil {
			refs = append(refs, scene.ViewRef{Identity: ref.Identity, Membership: ref.Membership})
		}
	}
	updates, err := world.PollViewsContext(ctx, refs)
	if err != nil {
		return nil, err
	}
	response := &scenev1.PollViewsResponse{Status: scenev1.Status_STATUS_OK}
	for _, update := range updates {
		response.Updates = append(response.Updates, &scenev1.ViewUpdate{Identity: update.Identity, Membership: update.Membership, Patch: update.Patch})
	}
	return response, nil
}
func (c *worldSceneClient) Health(ctx context.Context, _ *scenev1.HealthRequest) (*scenev1.HealthResponse, error) {
	c.mu.Lock()
	healthErr, healthStatus, world := c.healthErr, c.healthStatus, c.w
	c.mu.Unlock()
	if healthErr != nil {
		return nil, healthErr
	}
	stats, err := world.StatsContext(ctx)
	if healthStatus == scenev1.Status_STATUS_UNSPECIFIED {
		healthStatus = scenev1.Status_STATUS_OK
	}
	return &scenev1.HealthResponse{Status: healthStatus, SceneCount: uint32(stats.SceneCount), MemberCount: uint32(stats.MemberCount)}, err
}
func (c *worldSceneClient) Close() error { c.mu.Lock(); c.closed++; c.mu.Unlock(); return nil }

func testSceneRuntime(t *testing.T, world *scene.World, send func(context.Context, ownership.Key, uint32, proto.Message) error) *sceneRuntime {
	t.Helper()
	life, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &sceneRuntime{client: &worldSceneClient{w: world}, timeout: time.Second, interval: 100 * time.Millisecond, send: send, subscriptions: make(map[sceneIdentity]sceneSubscription), instances: make(map[uint32]string), realmRevision: make(map[uint32]uint64), pendingEnters: make(map[ownership.Key]int), maxSubscriptions: 512, life: life, cancel: cancel}
}

func testSceneID(playerID int64, epoch int64, generation uint64) player.RequestIdentity {
	return player.RequestIdentity{Key: ownership.Key{RealmID: 3, PlayerID: playerID}, Owner: ownership.Token{NodeID: "node-a", Epoch: epoch}, SessionID: uint64(epoch + 20), Generation: generation}
}

type sceneTestOwners struct{}

func (sceneTestOwners) Claim(context.Context, ownership.Key) (ownership.Token, error) {
	return ownership.Token{NodeID: "scene-test-node", Epoch: 1}, nil
}
func (sceneTestOwners) Touch(context.Context, ownership.Key, ownership.Token) error { return nil }
func (sceneTestOwners) Guard(_ context.Context, _ ownership.Key, _ ownership.Token, run func() ([]byte, error)) ([]byte, error) {
	return run()
}
func (sceneTestOwners) ReleasePlayer(context.Context, ownership.Key, ownership.Token) error {
	return nil
}

func sceneEnvelope(t *testing.T, id uint64, command uint32, message proto.Message) *fw.Envelope {
	t.Helper()
	body, err := proto.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	return &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, RequestId: id, Command: command, Body: body}
}

func TestSceneLocalSubscriptionCapacityReturnsBusyToClient(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	runtime.maxSubscriptions = 1
	if _, err := runtime.Enter(context.Background(), testSceneID(41, 1, 1), &gamev1.SceneEnterRequest{EnterSequence: 1}); err != nil {
		t.Fatal(err)
	}

	signer, err := auth.New([]byte("01234567890123456789012345678901"), 3)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc, err := demoplayer.New(signer, actor.Options{MailboxSize: 8, MailboxBytes: 1 << 20, MaxKeys: 8}, logger, demoplayer.WithOwnership(sceneTestOwners{}), demoplayer.WithSceneGateway(runtime))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Drain(context.Background()) })
	token, err := signer.Sign(42, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	sess := session.New(1)
	login := svc.Handle(context.Background(), sess, sceneEnvelope(t, 1, uint32(gamev1.Command_COMMAND_LOGIN), &fw.LoginRequest{Ticket: token}))
	if login.Code != uint32(fw.Code_CODE_OK) {
		t.Fatalf("login response code = %d", login.Code)
	}
	response := svc.Handle(context.Background(), sess, sceneEnvelope(t, 2, uint32(gamev1.CommandSceneEnter), &gamev1.SceneEnterRequest{EnterSequence: 1}))
	if response.Code != uint32(fw.Code_CODE_BUSY) {
		t.Fatalf("client scene entry at local capacity got code %d, want CODE_BUSY", response.Code)
	}
}

func TestSceneSubscriptionCleanupIsConditional(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	oldID, freshID := testSceneID(41, 1, 1), testSceneID(41, 2, 2)
	old, err := runtime.Enter(context.Background(), oldID, &gamev1.SceneEnterRequest{EnterSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := runtime.Enter(context.Background(), freshID, &gamev1.SceneEnterRequest{EnterSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Leave(context.Background(), oldID, &gamev1.SceneLeaveRequest{Membership: old.Membership}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.lookup(freshID, fresh.Membership); err != nil {
		t.Fatalf("late old Leave removed current subscription: %v", err)
	}
	if _, err := runtime.Move(context.Background(), freshID, &gamev1.SceneMoveRequest{Membership: old.Membership, InputSequence: 1}); err == nil {
		t.Fatal("old membership credential authorized a new generation")
	}
}

func TestScenePlaceBombRequiresCurrentMembershipAndForwardsSequence(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	id := testSceneID(51, 1, 1)
	entered, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Enter(context.Background(), testSceneID(52, 1, 1), &gamev1.SceneEnterRequest{EnterSequence: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.PlaceBomb(context.Background(), id, &gamev1.ScenePlaceBombRequest{Membership: "old", InputSequence: 1}); err == nil {
		t.Fatal("stale membership placed a bomb")
	}
	if _, err := runtime.PlaceBomb(context.Background(), id, &gamev1.ScenePlaceBombRequest{Membership: entered.Membership, InputSequence: 7}); err != nil {
		t.Fatalf("current member could not place a bomb: %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runtime.PlaceBomb(canceled, id, &gamev1.ScenePlaceBombRequest{Membership: entered.Membership, InputSequence: 8}); err == nil {
		t.Fatal("canceled bomb request unexpectedly succeeded")
	}
	snapshot, err := w.SnapshotContext(context.Background(), id.Key.RealmID)
	if err != nil || len(snapshot.GetBombs()) != 1 {
		t.Fatalf("canceled RPC changed bombs=%v err=%v", snapshot.GetBombs(), err)
	}
	if _, err := runtime.Enter(context.Background(), testSceneID(51, 2, 2), &gamev1.SceneEnterRequest{EnterSequence: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.PlaceBomb(context.Background(), id, &gamev1.ScenePlaceBombRequest{Membership: entered.Membership, InputSequence: 8}); err == nil {
		t.Fatal("expired identity placed a bomb after a newer generation entered")
	}
}

func TestSceneAOIPollsOneBatchPerRealmWithoutIdlePush(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	sends := 0
	runtime := testSceneRuntime(t, w, func(_ context.Context, _ ownership.Key, command uint32, message proto.Message) error {
		if command != uint32(gamev1.PushCommand_PUSH_SCENE_PATCH) {
			t.Fatalf("AOI poll sent command %d payload %s", command, message)
		}
		sends++
		return nil
	})
	for _, id := range []player.RequestIdentity{testSceneID(41, 1, 1), testSceneID(42, 1, 1)} {
		if _, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1}); err != nil {
			t.Fatal(err)
		}
	}
	runtime.lastMembershipCheck = time.Now()
	runtime.pollOnce(context.Background())
	client := runtime.client.(*worldSceneClient)
	if client.snapshots != 0 || client.pollViews != 1 {
		t.Fatalf("snapshot RPCs=%d PollViews RPCs=%d, want 0 and 1", client.snapshots, client.pollViews)
	}
	if len(client.pollRequests) != 1 || len(client.pollRequests[0].Views) != 2 {
		t.Fatalf("PollViews request = %+v, want one batch with both subscriptions", client.pollRequests)
	}
	runtime.pollOnce(context.Background())
	if sends != 1 || client.pollViews != 2 {
		t.Fatalf("second idle poll sends=%d PollViews RPCs=%d, want no new send and one request", sends, client.pollViews)
	}
}

func TestSceneAOIPollsPushOnlyMemberPatchAndSkipEmptyBatch(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	base := &worldSceneClient{w: w}
	client := &aoiTestSceneClient{sceneClient: base}
	var recipients []ownership.Key
	var commands []uint32
	var pushes []*gamev1.ScenePatchPush
	runtime := testSceneRuntime(t, w, func(_ context.Context, key ownership.Key, command uint32, message proto.Message) error {
		recipients = append(recipients, key)
		commands = append(commands, command)
		if push, ok := message.(*gamev1.ScenePatchPush); ok {
			pushes = append(pushes, proto.Clone(push).(*gamev1.ScenePatchPush))
		}
		return nil
	})
	runtime.client = client
	ids := []player.RequestIdentity{testSceneID(41, 1, 1), testSceneID(42, 1, 1)}
	entered := make([]*gamev1.SceneEnterResponse, 0, len(ids))
	for _, id := range ids {
		response, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1})
		if err != nil {
			t.Fatal(err)
		}
		entered = append(entered, response)
	}
	client.updates = []*scenev1.ViewUpdate{{Identity: sceneProtoIdentity(ids[0]), Membership: entered[0].Membership, Patch: &gamev1.ScenePatch{InstanceId: entered[0].Snapshot.InstanceId, BaseSeq: 1, StreamSeq: 2, PlayersChanged: []*gamev1.ScenePlayerChange{{PlayerId: ids[0].Key.PlayerID}}}}}
	runtime.pollOnce(context.Background())
	if len(pushes) != 1 || len(recipients) != 1 || recipients[0] != ids[0].Key || commands[0] != uint32(gamev1.PushCommand_PUSH_SCENE_PATCH) {
		t.Fatalf("AOI update deliveries = keys %v commands %v, want only player %d patch", recipients, commands, ids[0].Key.PlayerID)
	}
	if pushes[0].Membership != entered[0].Membership || pushes[0].Patch.StreamSeq != 2 {
		t.Fatalf("wrong member patch delivered: %+v", pushes[0])
	}
	client.updates = nil
	runtime.pollOnce(context.Background())
	if len(pushes) != 1 {
		t.Fatalf("empty PollViews result sent %d pushes, want no idle push", len(pushes)-1)
	}
}

func TestSceneAOISeparatesFarRoomMembersByWorldPatch(t *testing.T) {
	// 前两个可用格分别位于地图两端；额外空格满足房间 192 人容量校验。
	mapData := scene.Map{Width: 512, Height: 2, Tiles: make([]scene.Tile, 512*2)}
	for i := range mapData.Tiles {
		mapData.Tiles[i] = 1
	}
	mapData.Tiles[0], mapData.Tiles[511] = 0, 0
	for i := 512; i < 702; i++ {
		mapData.Tiles[i] = 0
	}
	w, err := scene.NewWorld(scene.Options{Map: mapData})
	if err != nil {
		t.Fatal(err)
	}
	base := &worldSceneClient{w: w}
	var delivered []ownership.Key
	runtime := testSceneRuntime(t, w, func(_ context.Context, key ownership.Key, command uint32, message proto.Message) error {
		if command != uint32(gamev1.PushCommand_PUSH_SCENE_PATCH) {
			t.Fatalf("command=%d, want ScenePatchPush", command)
		}
		if _, ok := message.(*gamev1.ScenePatchPush); !ok {
			t.Fatalf("push type=%T, want ScenePatchPush", message)
		}
		delivered = append(delivered, key)
		return nil
	})
	runtime.client = base
	ids := []player.RequestIdentity{testSceneID(41, 1, 1), testSceneID(42, 1, 1)}
	entered := make([]*gamev1.SceneEnterResponse, 2)
	for i, id := range ids {
		entered[i], err = runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(entered[i].GetSnapshot().GetPlayers()) != 1 || entered[i].GetSnapshot().GetPlayers()[0].GetPlayerId() != id.Key.PlayerID {
			t.Fatalf("initial view for player %d exposed remote members: %v", id.Key.PlayerID, entered[i].GetSnapshot().GetPlayers())
		}
	}
	// 先消费第二名玩家入场与战斗开始事件，后续只观测放弹的局部变化。
	runtime.pollOnce(context.Background())
	delivered = nil
	if _, err := runtime.PlaceBomb(context.Background(), ids[0], &gamev1.ScenePlaceBombRequest{Membership: entered[0].Membership, InputSequence: 1}); err != nil {
		t.Fatal(err)
	}
	runtime.pollOnce(context.Background())
	if len(delivered) != 1 || delivered[0] != ids[0].Key {
		t.Fatalf("far member bomb deliveries=%v, want only player %d", delivered, ids[0].Key.PlayerID)
	}
}

func TestSceneAOIPushFailureKeepsMembership(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	base := &worldSceneClient{w: w}
	client := &aoiTestSceneClient{sceneClient: base}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return errors.New("push failed") })
	runtime.client = client
	id := testSceneID(41, 1, 1)
	entered, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	client.updates = []*scenev1.ViewUpdate{{Identity: sceneProtoIdentity(id), Membership: entered.Membership, Patch: &gamev1.ScenePatch{InstanceId: entered.Snapshot.InstanceId, BaseSeq: 1, StreamSeq: 2, PlayersLeft: []int64{999}}}}
	runtime.pollOnce(context.Background())
	if _, err := runtime.lookup(id, entered.Membership); err != nil {
		t.Fatalf("push failure removed valid subscription: %v", err)
	}
}

func TestSceneAOIPollSplitsRequestsAtConfiguredMaxBytes(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	base := &worldSceneClient{w: w}
	client := &aoiTestSceneClient{sceneClient: base}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	runtime.client = client
	for i := uint64(1); i <= 6; i++ {
		if _, err := runtime.Enter(context.Background(), testSceneID(int64(40+i), 1, 1), &gamev1.SceneEnterRequest{EnterSequence: 1}); err != nil {
			t.Fatal(err)
		}
	}
	runtime.mu.Lock()
	var sample sceneSubscription
	for _, sub := range runtime.subscriptions {
		sample = sub
		break
	}
	runtime.mu.Unlock()
	ref := &scenev1.ViewRef{Identity: sceneProtoIdentity(sample.identity), Membership: sample.membership}
	limit := 2*proto.Size(&scenev1.PollViewsRequest{Views: []*scenev1.ViewRef{ref}}) + 20
	runtime.maxBytes = limit
	runtime.pollOnce(context.Background())
	base.mu.Lock()
	requests := append([]*scenev1.PollViewsRequest(nil), base.pollRequests...)
	base.mu.Unlock()
	if len(requests) < 2 {
		t.Fatalf("PollViews batches=%d, want multiple under %d bytes", len(requests), limit)
	}
	for _, request := range requests {
		if size := proto.Size(request); size > limit {
			t.Fatalf("PollViews request size=%d exceeds MaxBytes=%d", size, limit)
		}
	}
}

func TestSceneAOIDropsLateMembershipAndInstancePatches(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*scenev1.ViewUpdate, *gamev1.SceneEnterResponse)
	}{{name: "membership", mutate: func(update *scenev1.ViewUpdate, _ *gamev1.SceneEnterResponse) { update.Membership = "old-membership" }}, {name: "instance", mutate: func(update *scenev1.ViewUpdate, _ *gamev1.SceneEnterResponse) {
		update.Patch.InstanceId = "old-instance"
	}}} {
		t.Run(test.name, func(t *testing.T) {
			w, err := scene.NewWorld(scene.Options{})
			if err != nil {
				t.Fatal(err)
			}
			base := &worldSceneClient{w: w}
			client := &aoiTestSceneClient{sceneClient: base}
			sends := 0
			runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { sends++; return nil })
			runtime.client = client
			id := testSceneID(41, 1, 1)
			entered, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1})
			if err != nil {
				t.Fatal(err)
			}
			update := &scenev1.ViewUpdate{Identity: sceneProtoIdentity(id), Membership: entered.Membership, Patch: &gamev1.ScenePatch{InstanceId: entered.Snapshot.InstanceId, BaseSeq: 1, StreamSeq: 2, PlayersLeft: []int64{999}}}
			test.mutate(update, entered)
			client.updates = []*scenev1.ViewUpdate{update}
			runtime.pollOnce(context.Background())
			if sends != 0 {
				t.Fatalf("late %s patch caused %d pushes", test.name, sends)
			}
			if _, err := runtime.lookup(id, entered.Membership); err != nil {
				t.Fatalf("late patch removed current membership: %v", err)
			}
		})
	}
}

func TestSceneAOIDropsPatchAfterRoomIncarnationChangesDuringPoll(t *testing.T) {
	encode := func(incarnation string) []byte {
		data, _ := json.Marshal(sceneregistry.Room{RoomID: "room-a", Name: "A", Address: "127.0.0.1:9001", RealmID: 3, Incarnation: incarnation})
		return data
	}
	values := map[string][]byte{"/game/dev/scene-room-realms/3/room-a": encode("inc-old")}
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	base := &worldSceneClient{w: w}
	client := &aoiTestSceneClient{sceneClient: base}
	var sends atomic.Int32
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { sends.Add(1); return nil })
	runtime.discovery = true
	runtime.namespace = "game/dev"
	runtime.registry = roomRegistryStub{values: values}
	runtime.roomClients = map[string]sceneClient{}
	runtime.roomClient = func(string) (sceneClient, error) { return client, nil }
	client.onPoll = func() { values["/game/dev/scene-room-realms/3/room-a"] = encode("inc-new") }
	id := testSceneID(41, 1, 1)
	entered, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1, RoomId: "room-a"})
	if err != nil {
		t.Fatal(err)
	}
	otherID := testSceneID(42, 1, 1)
	other, err := runtime.Enter(context.Background(), otherID, &gamev1.SceneEnterRequest{EnterSequence: 1, RoomId: "room-a"})
	if err != nil {
		t.Fatal(err)
	}
	client.updates = []*scenev1.ViewUpdate{{Identity: sceneProtoIdentity(id), Membership: entered.Membership, Patch: &gamev1.ScenePatch{InstanceId: entered.Snapshot.InstanceId, BaseSeq: 1, StreamSeq: 2, PlayersLeft: []int64{999}}}}
	runtime.pollOnce(context.Background())
	if sends.Load() != 0 {
		t.Fatalf("old incarnation patch caused %d pushes", sends.Load())
	}
	if _, err := runtime.lookup(id, entered.Membership); err == nil {
		t.Fatal("room incarnation change retained old membership")
	}
	if _, err := runtime.lookup(otherID, other.Membership); err == nil {
		t.Fatal("room incarnation change retained another member's old subscription")
	}
}

func TestSceneSnapshotUsesMemberAOIFullView(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	base := &worldSceneClient{w: w}
	client := &aoiTestSceneClient{sceneClient: base}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	runtime.client = base
	id := testSceneID(41, 1, 1)
	entered, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	client.viewSnapshot = &gamev1.SceneSnapshot{InstanceId: entered.Snapshot.InstanceId, RealmId: 3, StreamSeq: 9, Players: []*gamev1.ScenePlayer{{PlayerId: 41}}}
	runtime.mu.Lock()
	sub := runtime.subscriptions[sceneIdentityOf(id)]
	sub.client = client
	runtime.subscriptions[sceneIdentityOf(id)] = sub
	runtime.mu.Unlock()
	response, err := runtime.Snapshot(context.Background(), id, &gamev1.SceneSnapshotRequest{Membership: entered.Membership})
	if err != nil {
		t.Fatal(err)
	}
	if response.Snapshot.StreamSeq != 9 || len(response.Snapshot.Players) != 1 || response.Snapshot.Players[0].PlayerId != 41 {
		t.Fatalf("explicit snapshot = %+v, want complete member-local view", response.Snapshot)
	}
}

func TestSceneSnapshotRejectsStaleWorldInstance(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	base := &worldSceneClient{w: w}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	runtime.client = base
	id := testSceneID(41, 1, 1)
	entered, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	client := &aoiTestSceneClient{sceneClient: base, viewSnapshot: &gamev1.SceneSnapshot{InstanceId: "old-instance", RealmId: 3}}
	runtime.mu.Lock()
	sub := runtime.subscriptions[sceneIdentityOf(id)]
	sub.client = client
	runtime.subscriptions[sceneIdentityOf(id)] = sub
	runtime.mu.Unlock()
	if _, err := runtime.Snapshot(context.Background(), id, &gamev1.SceneSnapshotRequest{Membership: entered.Membership}); err == nil {
		t.Fatal("snapshot from stale world instance was accepted")
	}
	if _, err := runtime.lookup(id, entered.Membership); err == nil {
		t.Fatal("stale world instance kept the old membership")
	}
}

func TestSceneHeartbeatForwardsAppliedAndReturnsLatestSequence(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	base := &worldSceneClient{w: w}
	client := &aoiTestSceneClient{sceneClient: base}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	runtime.client = client
	id := testSceneID(41, 1, 1)
	entered, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	response, err := runtime.Heartbeat(context.Background(), id, &gamev1.SceneHeartbeatRequest{Membership: entered.Membership, LastAppliedSeq: 21})
	if err != nil {
		t.Fatal(err)
	}
	if !response.Accepted || response.LatestSeq != 23 {
		t.Fatalf("heartbeat response = %+v, want accepted latest_seq=23", response)
	}
	base.mu.Lock()
	defer base.mu.Unlock()
	if len(base.heartbeats) != 1 || base.heartbeats[0].LastAppliedSeq != 21 {
		t.Fatalf("heartbeat RPCs = %+v, want last_applied_seq=21", base.heartbeats)
	}
}

func TestSceneHeartbeatReportsWorldLatestAfterPatchPoll(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	base := &worldSceneClient{w: w}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	runtime.client = base
	first, err := runtime.Enter(context.Background(), testSceneID(41, 1, 1), &gamev1.SceneEnterRequest{EnterSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.Enter(context.Background(), testSceneID(42, 1, 1), &gamev1.SceneEnterRequest{EnterSequence: 1}); err != nil {
		t.Fatal(err)
	}
	runtime.lastMembershipCheck = time.Now()
	runtime.pollOnce(context.Background())
	heartbeat, err := runtime.Heartbeat(context.Background(), testSceneID(41, 1, 1), &gamev1.SceneHeartbeatRequest{Membership: first.Membership, LastAppliedSeq: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !heartbeat.Accepted || heartbeat.LatestSeq != 2 {
		t.Fatalf("heartbeat = %+v, want latest_seq 2", heartbeat)
	}
	base.mu.Lock()
	defer base.mu.Unlock()
	if len(base.heartbeats) != 1 || base.heartbeats[0].GetLastAppliedSeq() != 1 {
		t.Fatalf("heartbeat request = %+v, want last_applied_seq 1", base.heartbeats)
	}
}

func TestSceneOldPollResultCannotDeleteNewEnter(t *testing.T) {
	for _, oldMemberExists := range []bool{false, true} {
		t.Run(map[bool]string{false: "not-found", true: "old-instance"}[oldMemberExists], func(t *testing.T) {
			oldWorld, err := scene.NewWorld(scene.Options{})
			if err != nil {
				t.Fatal(err)
			}
			base := &worldSceneClient{w: oldWorld}
			gate := &gatedSceneClient{sceneClient: base, started: make(chan struct{}), release: make(chan struct{})}
			life, cancel := context.WithCancel(context.Background())
			defer cancel()
			runtime := &sceneRuntime{client: gate, timeout: time.Second, interval: 100 * time.Millisecond, send: func(context.Context, ownership.Key, uint32, proto.Message) error { return nil }, subscriptions: make(map[sceneIdentity]sceneSubscription), instances: make(map[uint32]string), realmRevision: make(map[uint32]uint64), pendingEnters: make(map[ownership.Key]int), maxSubscriptions: 10, life: life, cancel: cancel}
			oldID := testSceneID(41, 1, 1)
			var old *gamev1.SceneEnterResponse
			if oldMemberExists {
				old, err = runtime.Enter(context.Background(), oldID, &gamev1.SceneEnterRequest{EnterSequence: 1})
				if err != nil {
					t.Fatal(err)
				}
			} else {
				old = &gamev1.SceneEnterResponse{Membership: "old-credential"}
				runtime.mu.Lock()
				runtime.subscriptions[sceneIdentityOf(oldID)] = sceneSubscription{identity: oldID, membership: old.Membership}
				runtime.instances[oldID.Key.RealmID] = "old-instance"
				runtime.realmRevision[oldID.Key.RealmID]++
				runtime.mu.Unlock()
			}
			pollDone := make(chan struct{})
			go func() { runtime.pollOnce(context.Background()); close(pollDone) }()
			select {
			case <-gate.started:
			case <-time.After(time.Second):
				t.Fatal("old snapshot did not start")
			}

			newWorld, err := scene.NewWorld(scene.Options{})
			if err != nil {
				t.Fatal(err)
			}
			base.mu.Lock()
			base.w = newWorld
			base.mu.Unlock()
			freshID := testSceneID(41, 2, 2)
			fresh, err := runtime.Enter(context.Background(), freshID, &gamev1.SceneEnterRequest{EnterSequence: 1})
			if err != nil {
				t.Fatal(err)
			}
			freshInstance := fresh.Snapshot.InstanceId
			close(gate.release)
			select {
			case <-pollDone:
			case <-time.After(time.Second):
				t.Fatal("old snapshot did not finish")
			}

			if _, err := runtime.lookup(freshID, fresh.Membership); err != nil {
				t.Fatalf("old poll removed new Enter: %v", err)
			}
			runtime.mu.Lock()
			gotInstance := runtime.instances[freshID.Key.RealmID]
			runtime.mu.Unlock()
			if gotInstance != freshInstance {
				t.Fatalf("old poll replaced instance %q with %q", freshInstance, gotInstance)
			}
		})
	}
}

func TestSceneSubscriptionsStayBoundedAcrossFailedSnapshots(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := &snapshotFailureClient{worldSceneClient: &worldSceneClient{w: w}}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	runtime.client = client
	runtime.maxSubscriptions = 2
	for generation := uint64(1); generation <= 20; generation++ {
		id := testSceneID(41, 1, generation)
		if _, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1}); err != nil {
			t.Fatalf("Enter generation %d: %v", generation, err)
		}
		runtime.pollOnce(context.Background())
	}
	if got := len(runtime.subscriptions); got != 1 {
		t.Fatalf("subscription count after repeated reconnects = %d, want 1", got)
	}
	for _, playerID := range []int64{42, 43} {
		_, err := runtime.Enter(context.Background(), testSceneID(playerID, 1, 1), &gamev1.SceneEnterRequest{EnterSequence: 1})
		if playerID == 42 && err != nil {
			t.Fatal(err)
		}
		if playerID == 43 && err == nil {
			t.Fatal("Enter exceeded configured subscription capacity")
		}
	}
	if got := len(runtime.subscriptions); got != 2 {
		t.Fatalf("subscription count exceeded capacity: %d", got)
	}
}

func TestSceneEnterRetriesUnavailableWithSameSequence(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	runtime.ready.Store(true)
	runtime.client = &lostEnterReplyClient{sceneClient: runtime.client}

	resp, err := runtime.Enter(context.Background(), testSceneID(41, 1, 1), &gamev1.SceneEnterRequest{EnterSequence: 7})
	if err != nil {
		t.Fatal(err)
	}
	client := runtime.client.(*lostEnterReplyClient)
	client.mu.Lock()
	sequences := append([]uint64(nil), client.sequences...)
	client.mu.Unlock()
	if len(sequences) != 2 || sequences[0] != 7 || sequences[1] != 7 {
		t.Fatalf("Enter retry sequences = %v, want [7 7]", sequences)
	}
	if resp.Membership == "" || resp.Snapshot.GetVersion() != 1 {
		t.Fatalf("same-sequence retry changed or duplicated scene entry: %v", resp)
	}
	if runtime.ready.Load() {
		t.Fatal("Unavailable Enter left cached scene readiness true")
	}
}

func TestSceneEnterUnavailableIsResultUnknown(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	runtime.ready.Store(true)
	runtime.client = &unavailableEnterClient{}

	_, err = runtime.Enter(context.Background(), testSceneID(41, 1, 1), &gamev1.SceneEnterRequest{EnterSequence: 9})
	if !errors.Is(err, persistence.ErrResultUnknown) {
		t.Fatalf("persistent Unavailable error = %v, want result-unknown classification", err)
	}
	client := runtime.client.(*unavailableEnterClient)
	client.mu.Lock()
	sequences := append([]uint64(nil), client.sequences...)
	client.mu.Unlock()
	if len(sequences) != 2 || sequences[0] != 9 || sequences[1] != 9 {
		t.Fatalf("Enter retry sequences = %v, want [9 9]", sequences)
	}
	if runtime.ready.Load() {
		t.Fatal("Unavailable Enter left cached scene readiness true")
	}
}

func TestSceneEnterRPCErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		code codes.Code
		want error
	}{
		{name: "transport outcome unknown", code: codes.Unavailable, want: persistence.ErrResultUnknown},
		{name: "deadline outcome unknown", code: codes.DeadlineExceeded, want: persistence.ErrResultUnknown},
		{name: "explicit request rejection", code: codes.InvalidArgument, want: dispatch.ErrBadRequest},
		{name: "server capacity rejection", code: codes.ResourceExhausted, want: persistence.ErrCapacity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := classifySceneEnterError(status.Error(tc.code, "test"))
			if !errors.Is(err, tc.want) {
				t.Fatalf("classified error = %v, want errors.Is(_, %v)", err, tc.want)
			}
		})
	}
}

func TestSceneRestartInvalidatesSubscriptions(t *testing.T) {
	oldWorld, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := &worldSceneClient{w: oldWorld}
	life, cancel := context.WithCancel(context.Background())
	defer cancel()
	runtime := &sceneRuntime{client: client, timeout: time.Second, interval: 100 * time.Millisecond, send: func(context.Context, ownership.Key, uint32, proto.Message) error { return nil }, subscriptions: make(map[sceneIdentity]sceneSubscription), instances: make(map[uint32]string), realmRevision: make(map[uint32]uint64), pendingEnters: make(map[ownership.Key]int), maxSubscriptions: 10, life: life, cancel: cancel}
	id := testSceneID(41, 1, 1)
	entered, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	newWorld, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// 服务进程重启后内存为空，旧成员凭据已经不存在。
	client.mu.Lock()
	client.w = newWorld
	client.mu.Unlock()
	runtime.pollOnce(context.Background())
	if _, err := runtime.lookup(id, entered.Membership); err == nil {
		t.Fatal("restart retained a stale local subscription")
	}
}

func TestSceneDisconnectEventuallyClearsSubscription(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	id := testSceneID(41, 1, 1)
	entered, err := runtime.Enter(context.Background(), id, &gamev1.SceneEnterRequest{EnterSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟场景服务的 50 ms Tick 持续运行至成员租约过期。
	w.Tick(time.Now().Add(6 * time.Second))
	runtime.pollOnce(context.Background())
	if _, err := runtime.lookup(id, entered.Membership); err == nil {
		t.Fatal("expired disconnected member kept its local subscription")
	}
}

func TestSceneRuntimeLifecycle(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	runtime := testSceneRuntime(t, w, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil })
	if err := runtime.start(); err != nil {
		t.Fatal(err)
	}
	if !runtime.ready.Load() {
		t.Fatal("health check did not mark scene ready")
	}
	client := runtime.client.(*worldSceneClient)
	initialFailures := runtime.failures.Load()
	client.mu.Lock()
	client.healthStatus = scenev1.Status_STATUS_UNAVAILABLE
	client.mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for (runtime.ready.Load() || runtime.failures.Load() == initialFailures) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if runtime.ready.Load() || runtime.failures.Load() <= initialFailures {
		t.Fatalf("periodic Health did not record non-OK status: ready=%t failures=%d initial=%d", runtime.ready.Load(), runtime.failures.Load(), initialFailures)
	}
	if err := runtime.shutdown(); err != nil {
		t.Fatal(err)
	}
	if runtime.ready.Load() {
		t.Fatal("shutdown left scene ready")
	}
	if err := runtime.shutdown(); err != nil {
		t.Fatal(err)
	}
	if client.closed < 1 {
		t.Fatal("scene RPC connection was not closed")
	}
}

func TestSceneStartupFailureClosesConnection(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := &worldSceneClient{w: w, healthErr: errors.New("scene unavailable")}
	life, cancel := context.WithCancel(context.Background())
	runtime := &sceneRuntime{client: client, timeout: time.Second, interval: 100 * time.Millisecond, send: func(context.Context, ownership.Key, uint32, proto.Message) error { return nil }, subscriptions: make(map[sceneIdentity]sceneSubscription), instances: make(map[uint32]string), realmRevision: make(map[uint32]uint64), pendingEnters: make(map[ownership.Key]int), maxSubscriptions: 10, life: life, cancel: cancel}
	if err := runtime.start(); err == nil {
		t.Fatal("startup succeeded with failed scene Health")
	}
	if err := runtime.shutdown(); err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	closed := client.closed
	client.mu.Unlock()
	if closed != 1 {
		t.Fatalf("failed startup closed client %d times, want once", closed)
	}
}

func TestSceneStartupFailureWithNilRegistryDoesNotPanic(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	store := &settlementStore{}
	runtime, err := newSceneRuntime(config.SceneConfig{Addr: "127.0.0.1:1", Key: strings.Repeat("k", 32), Timeout: time.Second, MaxBytes: 1 << 20, MaxPlayersPerRealm: 1, MaxScenes: 1}, 1, func(context.Context, ownership.Key, uint32, proto.Message) error { return nil }, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.registry != nil {
		t.Fatalf("non-discovery registry = %#v, want nil", runtime.registry)
	}
	// 用可计数客户端替代刚创建的网络客户端，隔离健康检查失败与清理语义。
	if err := runtime.client.Close(); err != nil {
		t.Fatal(err)
	}
	client := &worldSceneClient{w: w, healthErr: errors.New("scene unavailable")}
	runtime.client = client
	if err := runtime.start(); !errors.Is(err, client.healthErr) {
		t.Fatalf("startup error = %v, want original Health error %v", err, client.healthErr)
	}
	if err := runtime.shutdown(); err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	closed := client.closed
	client.mu.Unlock()
	if closed != 1 {
		t.Fatalf("failed startup closed RPC client %d times, want once", closed)
	}
}

func TestSceneAppLifecycle(t *testing.T) {
	cfg := settings(t)
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := &worldSceneClient{w: w}
	life, cancel := context.WithCancel(context.Background())
	a.scene = &sceneRuntime{client: client, timeout: time.Second, interval: 100 * time.Millisecond, send: func(context.Context, ownership.Key, uint32, proto.Message) error { return nil }, subscriptions: make(map[sceneIdentity]sceneSubscription), instances: make(map[uint32]string), realmRevision: make(map[uint32]uint64), pendingEnters: make(map[ownership.Key]int), maxSubscriptions: 10, life: life, cancel: cancel}
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if err := a.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Start(); err == nil {
		t.Fatal("Shutdown-before-Start allowed a late app start")
	}
	if err := a.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	closed := client.closed
	client.mu.Unlock()
	if closed != 1 {
		t.Fatalf("App closed scene connection %d times, want once", closed)
	}

	failedApp, err := New(settings(t), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	failWorld, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	failClient := &worldSceneClient{w: failWorld, healthErr: errors.New("scene unavailable")}
	failLife, failCancel := context.WithCancel(context.Background())
	failedApp.scene = &sceneRuntime{client: failClient, timeout: time.Second, interval: 100 * time.Millisecond, send: func(context.Context, ownership.Key, uint32, proto.Message) error { return nil }, subscriptions: make(map[sceneIdentity]sceneSubscription), instances: make(map[uint32]string), realmRevision: make(map[uint32]uint64), pendingEnters: make(map[ownership.Key]int), maxSubscriptions: 10, life: failLife, cancel: failCancel}
	if err := failedApp.Start(); err == nil {
		t.Fatal("App started while scene Health failed")
	}
	if err := failedApp.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	failClient.mu.Lock()
	failedClosed := failClient.closed
	failClient.mu.Unlock()
	if failedClosed != 1 {
		t.Fatalf("failed App startup closed scene client %d times, want once", failedClosed)
	}
}
