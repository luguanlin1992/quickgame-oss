package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
	"example.local/demo/internal/battle"
	"example.local/demo/internal/sceneregistry"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type settlementClient struct {
	sceneClient
	mu             sync.Mutex
	pending        []*scenev1.PendingResult
	pendingCalls   int
	acks           []string
	ackErrs        []error
	pendingStarted chan struct{}
	pendingOnce    sync.Once
}

func (c *settlementClient) PendingResults(_ context.Context, req *scenev1.PendingResultsRequest) (*scenev1.PendingResultsResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pendingCalls++
	c.pendingOnce.Do(func() {
		if c.pendingStarted != nil {
			close(c.pendingStarted)
		}
	})
	if int(req.GetLimit()) != 64 {
		return nil, errors.New("unexpected pending limit")
	}
	return &scenev1.PendingResultsResponse{Status: scenev1.Status_STATUS_OK, Results: append([]*scenev1.PendingResult(nil), c.pending...)}, nil
}
func (c *settlementClient) AckResult(_ context.Context, req *scenev1.AckResultRequest) (*scenev1.AckResultResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acks = append(c.acks, req.GetBattleId())
	if len(c.ackErrs) != 0 {
		err := c.ackErrs[0]
		c.ackErrs = c.ackErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	return &scenev1.AckResultResponse{Status: scenev1.Status_STATUS_OK}, nil
}
func (c *settlementClient) Health(context.Context, *scenev1.HealthRequest) (*scenev1.HealthResponse, error) {
	return &scenev1.HealthResponse{Status: scenev1.Status_STATUS_OK}, nil
}
func (c *settlementClient) Close() error { return nil }

type slowSnapshotClient struct {
	*settlementClient
	blockSnapshot bool
	stage         chan struct{}
	release       chan struct{}
	stageOnce     sync.Once
}

func (c *slowSnapshotClient) PollViews(ctx context.Context, req *scenev1.PollViewsRequest) (*scenev1.PollViewsResponse, error) {
	if c.blockSnapshot {
		c.stageOnce.Do(func() { close(c.stage) })
		select {
		case <-c.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	response := &scenev1.PollViewsResponse{Status: scenev1.Status_STATUS_OK}
	for _, view := range req.GetViews() {
		response.Updates = append(response.Updates, &scenev1.ViewUpdate{Identity: view.GetIdentity(), Membership: view.GetMembership(), Patch: &gamev1.ScenePatch{InstanceId: "instance", BaseSeq: 1, StreamSeq: 2, PlayersLeft: []int64{999}}})
	}
	return response, nil
}

type settlementStore struct {
	mu      sync.Mutex
	results []battle.Result
	err     error
	ids     map[string]bool
}

type blockingSettlementStore struct{ calls chan struct{} }

func (s blockingSettlementStore) SaveBattleResult(ctx context.Context, _ battle.Result) (bool, int64, error) {
	s.calls <- struct{}{}
	<-ctx.Done()
	return false, 0, ctx.Err()
}

func (s *settlementStore) SaveBattleResult(_ context.Context, r battle.Result) (bool, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, 0, s.err
	}
	if s.ids == nil {
		s.ids = make(map[string]bool)
	}
	if s.ids[r.BattleID] {
		return false, 1, nil
	}
	s.ids[r.BattleID] = true
	s.results = append(s.results, r)
	return true, 1, nil
}

func pendingBattleResult() *scenev1.PendingResult {
	return &scenev1.PendingResult{RealmId: 7, BattleId: "battle-1", ConfigVersion: "rules-v1", StartedAtUnixMs: 1000, EndedAtUnixMs: 2000, WinnerId: 20, Participants: []*scenev1.PendingParticipantResult{{PlayerId: 10, FinalHp: 0}, {PlayerId: 20, FinalHp: 35}}}
}

func settlementRuntime(client sceneClient, store battleResultStore) *sceneRuntime {
	life, cancel := context.WithCancel(context.Background())
	return &sceneRuntime{client: client, battleStore: store, timeout: time.Second, interval: 100 * time.Millisecond, life: life, cancel: cancel}
}

func TestBattleSettlementProcessesResultsWithoutSubscriptions(t *testing.T) {
	client := &settlementClient{pending: []*scenev1.PendingResult{pendingBattleResult()}}
	store := &settlementStore{}
	runtime := settlementRuntime(client, store)
	defer runtime.cancel()
	runtime.settlePendingResults(context.Background())
	if client.pendingCalls != 1 || len(client.acks) != 1 || client.acks[0] != "battle-1" {
		t.Fatalf("poll/ack without subscriptions: calls=%d acks=%v", client.pendingCalls, client.acks)
	}
	if len(store.results) != 1 {
		t.Fatalf("saved results = %d, want 1", len(store.results))
	}
	got := store.results[0]
	if got.RealmID != 7 || got.WinnerID != 20 || !got.StartedAt.Equal(time.UnixMilli(1000)) || !got.EndedAt.Equal(time.UnixMilli(2000)) {
		t.Fatalf("unexpected result: %+v", got)
	}
	if got.Players[0] != (battle.PlayerResult{PlayerID: 10, HP: 0}) || got.Players[1] != (battle.PlayerResult{PlayerID: 20, HP: 35, Alive: true}) {
		t.Fatalf("unexpected participant conversion: %+v", got.Players)
	}
}

func TestBattleSettlementDoesNotAckSaveFailure(t *testing.T) {
	client := &settlementClient{pending: []*scenev1.PendingResult{pendingBattleResult()}}
	store := &settlementStore{err: errors.New("database unavailable")}
	runtime := settlementRuntime(client, store)
	defer runtime.cancel()
	runtime.settlePendingResults(context.Background())
	if len(client.acks) != 0 {
		t.Fatalf("ACKs after failed save: %v", client.acks)
	}
}

func TestBattleSettlementRetriesSameIDAfterAckFailure(t *testing.T) {
	client := &settlementClient{pending: []*scenev1.PendingResult{pendingBattleResult()}, ackErrs: []error{status.Error(codes.Unavailable, "lost ack")}}
	store := &settlementStore{}
	runtime := settlementRuntime(client, store)
	defer runtime.cancel()
	runtime.settlePendingResults(context.Background())
	runtime.settlePendingResults(context.Background())
	if len(client.acks) != 2 || client.acks[0] != client.acks[1] {
		t.Fatalf("ACK retry ids = %v", client.acks)
	}
	if len(store.results) != 1 {
		t.Fatalf("idempotent save count = %d, want 1", len(store.results))
	}
}

func TestBattleSettlementConcurrentInstancesSaveOneBattle(t *testing.T) {
	store := &settlementStore{}
	clients := []*settlementClient{{pending: []*scenev1.PendingResult{pendingBattleResult()}}, {pending: []*scenev1.PendingResult{pendingBattleResult()}}}
	runtimes := []*sceneRuntime{settlementRuntime(clients[0], store), settlementRuntime(clients[1], store)}
	defer runtimes[0].cancel()
	defer runtimes[1].cancel()
	var wg sync.WaitGroup
	for _, runtime := range runtimes {
		wg.Add(1)
		go func(runtime *sceneRuntime) { defer wg.Done(); runtime.settlePendingResults(context.Background()) }(runtime)
	}
	wg.Wait()
	if len(store.results) != 1 {
		t.Fatalf("concurrent idempotent save count = %d, want 1", len(store.results))
	}
	for _, client := range clients {
		if len(client.acks) != 1 || client.acks[0] != "battle-1" {
			t.Fatalf("instance ACKs = %v, want same battle id", client.acks)
		}
	}
}

func TestDiscoveredBattleSettlementPollsAndAcksEveryRegisteredRoom(t *testing.T) {
	roomValue := func(id string) []byte {
		data, _ := json.Marshal(sceneregistry.Room{RoomID: id, Name: id, RealmID: 7, Address: "127.0.0.1:9001", Incarnation: "inc-" + id})
		return data
	}
	first := &settlementClient{pending: []*scenev1.PendingResult{pendingBattleResult()}}
	second := &settlementClient{pending: []*scenev1.PendingResult{pendingBattleResult()}}
	runtime := settlementRuntime(nil, &settlementStore{})
	runtime.discovery = true
	runtime.namespace = "game/dev"
	runtime.realmID = 7
	runtime.registry = roomRegistryStub{values: map[string][]byte{
		"/game/dev/scene-room-realms/7/room-a": roomValue("room-a"),
		"/game/dev/scene-room-realms/7/room-b": roomValue("room-b"),
	}}
	runtime.roomClients = make(map[string]sceneClient)
	runtime.roomClient = func(address string) (sceneClient, error) {
		if address != "127.0.0.1:9001" {
			t.Fatalf("unexpected internal address %q", address)
		}
		if len(runtime.roomClients) == 0 {
			return first, nil
		}
		return second, nil
	}
	defer runtime.cancel()
	runtime.settlePendingResults(context.Background())
	if first.pendingCalls != 1 || second.pendingCalls != 1 || len(first.acks) != 1 || len(second.acks) != 1 {
		t.Fatalf("room settlement calls/acks = (%d,%v) (%d,%v)", first.pendingCalls, first.acks, second.pendingCalls, second.acks)
	}
}

func TestBattleSettlementLoopStopsOnShutdown(t *testing.T) {
	client := &settlementClient{}
	runtime := settlementRuntime(client, &settlementStore{})
	runtime.interval = 10 * time.Millisecond
	if err := runtime.start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(35 * time.Millisecond)
	if err := runtime.shutdown(); err != nil {
		t.Fatal(err)
	}
	client.mu.Lock()
	before := client.pendingCalls
	client.mu.Unlock()
	time.Sleep(30 * time.Millisecond)
	client.mu.Lock()
	after := client.pendingCalls
	client.mu.Unlock()
	if before == 0 || after != before {
		t.Fatalf("pending calls before/after shutdown = %d/%d", before, after)
	}
}

func TestDiscoveredSceneRuntimeStartsBackgroundLoopsWithoutFixedClient(t *testing.T) {
	life, cancel := context.WithCancel(context.Background())
	runtime := &sceneRuntime{discovery: true, namespace: "game/dev", realmID: 7, registry: roomRegistryStub{values: map[string][]byte{}}, battleStore: &settlementStore{}, roomClients: map[string]sceneClient{}, timeout: time.Second, interval: 5 * time.Millisecond, subscriptions: map[sceneIdentity]sceneSubscription{}, instances: map[uint32]string{}, realmRevision: map[uint32]uint64{}, pendingEnters: map[ownership.Key]int{}, maxSubscriptions: 4, life: life, cancel: cancel}
	if err := runtime.start(); err != nil {
		t.Fatal(err)
	}
	if !runtime.started.Load() || !runtime.ready.Load() {
		t.Fatalf("discovery runtime start state: started=%v ready=%v", runtime.started.Load(), runtime.ready.Load())
	}
	if err := runtime.shutdown(); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveryUsesConfiguredRealmWhenDirectoryHasMoreThan64GlobalRooms(t *testing.T) {
	values := make(map[string][]byte, 65)
	roomBytes := func(id string, realm uint32) []byte {
		data, _ := json.Marshal(sceneregistry.Room{RoomID: id, Name: id, RealmID: realm, Address: "127.0.0.1:9001", Incarnation: "inc-" + id})
		return data
	}
	values["/game/dev/scene-room-realms/7/target-room"] = roomBytes("target-room", 7)
	for realm := uint32(1); realm <= 65; realm++ {
		if realm == 7 {
			continue
		}
		id := fmt.Sprintf("room-%02d", realm)
		values[fmt.Sprintf("/game/dev/scene-room-realms/%d/%s", realm, id)] = roomBytes(id, realm)
	}
	registry := roomRegistryStub{values: values}
	life, cancel := context.WithCancel(context.Background())
	startRuntime := &sceneRuntime{discovery: true, namespace: "game/dev", realmID: 7, registry: registry, timeout: time.Second, interval: time.Hour, subscriptions: map[sceneIdentity]sceneSubscription{}, instances: map[uint32]string{}, realmRevision: map[uint32]uint64{}, pendingEnters: map[ownership.Key]int{}, maxSubscriptions: 4, roomClients: map[string]sceneClient{}, battleStore: &settlementStore{}, life: life, cancel: cancel}
	if err := startRuntime.start(); err != nil {
		t.Fatalf("startup queried unrelated realms and exceeded its limit: %v", err)
	}
	if err := startRuntime.shutdown(); err != nil {
		t.Fatal(err)
	}
	settleClient := &settlementClient{}
	settleRuntime := settlementRuntime(nil, &settlementStore{})
	settleRuntime.discovery, settleRuntime.namespace, settleRuntime.realmID = true, "game/dev", 7
	settleRuntime.registry = registry
	settleRuntime.roomClients = map[string]sceneClient{}
	settleRuntime.roomClient = func(string) (sceneClient, error) { return settleClient, nil }
	settleRuntime.settleDiscoveredRooms(context.Background())
	if settleClient.pendingCalls != 1 {
		t.Fatalf("configured realm settlement calls=%d, want 1", settleClient.pendingCalls)
	}
	settleRuntime.cancel()
}

func TestBattleSettlementRunsWhilePollOrPushIsSlow(t *testing.T) {
	for _, blockedOperation := range []string{"poll", "push"} {
		t.Run(blockedOperation, func(t *testing.T) {
			base := &settlementClient{pendingStarted: make(chan struct{})}
			release := make(chan struct{})
			client := &slowSnapshotClient{settlementClient: base, blockSnapshot: blockedOperation == "poll", stage: make(chan struct{}), release: release}
			runtime := settlementRuntime(client, &settlementStore{})
			runtime.interval = 10 * time.Millisecond
			runtime.send = func(context.Context, ownership.Key, uint32, proto.Message) error { return nil }
			runtime.subscriptions = make(map[sceneIdentity]sceneSubscription)
			runtime.instances = make(map[uint32]string)
			if blockedOperation == "push" {
				runtime.send = func(ctx context.Context, _ ownership.Key, _ uint32, _ proto.Message) error {
					client.stageOnce.Do(func() { close(client.stage) })
					select {
					case <-release:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}
			}
			id := player.RequestIdentity{Key: ownership.Key{RealmID: 7, PlayerID: 33}, Owner: ownership.Token{NodeID: "node", Epoch: 1}, Generation: 1}
			runtime.subscriptions = map[sceneIdentity]sceneSubscription{sceneIdentityOf(id): {identity: id, membership: "member", instanceID: "instance", client: client}}
			runtime.instances[7] = "instance"
			runtime.lastMembershipCheck = time.Now()
			if err := runtime.start(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-client.stage:
			case <-time.After(time.Second):
				close(release)
				_ = runtime.shutdown()
				t.Fatal("PollViews/push did not block")
			}
			select {
			case <-base.pendingStarted:
			case <-time.After(500 * time.Millisecond):
				close(release)
				_ = runtime.shutdown()
				t.Fatal("settlement poll waited for snapshot/push loop")
			}
			close(release)
			if err := runtime.shutdown(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBattleSettlementBoundsDatabaseSaveAndContinuesPolling(t *testing.T) {
	client := &settlementClient{pending: []*scenev1.PendingResult{pendingBattleResult()}}
	store := blockingSettlementStore{calls: make(chan struct{}, 4)}
	runtime := settlementRuntime(client, store)
	runtime.timeout = 20 * time.Millisecond
	runtime.interval = 5 * time.Millisecond
	if err := runtime.start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-store.calls:
		case <-time.After(time.Second):
			_ = runtime.shutdown()
			t.Fatalf("database save attempt %d did not time out and allow another poll", i+1)
		}
	}
	if err := runtime.shutdown(); err != nil {
		t.Fatal(err)
	}
}
