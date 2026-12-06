package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
	gameScene "example.local/demo/internal/game/scene"
	"example.local/demo/internal/leaderboard"
	"example.local/demo/internal/platform/config"
	"example.local/demo/internal/sceneregistry"
	"example.local/demo/internal/scenerpc"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	clientv3 "go.etcd.io/etcd/client/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type sceneClient interface {
	Enter(context.Context, *scenev1.EnterRequest) (*scenev1.EnterResponse, error)
	Move(context.Context, *scenev1.MoveRequest) (*scenev1.MoveResponse, error)
	PlaceBomb(context.Context, *scenev1.PlaceBombRequest) (*scenev1.PlaceBombResponse, error)
	PendingResults(context.Context, *scenev1.PendingResultsRequest) (*scenev1.PendingResultsResponse, error)
	AckResult(context.Context, *scenev1.AckResultRequest) (*scenev1.AckResultResponse, error)
	Heartbeat(context.Context, *scenev1.HeartbeatRequest) (*scenev1.HeartbeatResponse, error)
	Leave(context.Context, *scenev1.LeaveRequest) (*scenev1.LeaveResponse, error)
	Snapshot(context.Context, *scenev1.SnapshotRequest) (*scenev1.SnapshotResponse, error)
	ViewSnapshot(context.Context, *scenev1.ViewSnapshotRequest) (*scenev1.ViewSnapshotResponse, error)
	PollViews(context.Context, *scenev1.PollViewsRequest) (*scenev1.PollViewsResponse, error)
	Health(context.Context, *scenev1.HealthRequest) (*scenev1.HealthResponse, error)
	Close() error
}

type sceneIdentity struct {
	key        ownership.Key
	node       string
	epoch      int64
	session    uint64
	generation uint64
}

type sceneSubscription struct {
	identity    player.RequestIdentity
	membership  string
	roomID      string
	incarnation string
	instanceID  string
	client      sceneClient
}

type sceneProtoIdentityKey struct {
	realm      uint32
	player     int64
	node       string
	epoch      int64
	generation uint64
}

func sceneProtoKey(id *scenev1.Identity) sceneProtoIdentityKey {
	if id == nil {
		return sceneProtoIdentityKey{}
	}
	return sceneProtoIdentityKey{realm: id.GetRealmId(), player: id.GetPlayerId(), node: id.GetNodeId(), epoch: id.GetEpoch(), generation: id.GetGeneration()}
}

const (
	roomDiscoveryTimeout          = 4 * time.Second // 64 个房间分两轮探测，每项最多 1 秒，为 etcd 查询与响应留在 5 秒客户端时限内。
	roomHealthTimeout             = time.Second
	roomHealthWorkersPerRequest   = 32
	maxConcurrentRoomHealthChecks = 32
	membershipReconcileInterval   = 5 * time.Second
)

var (
	roomHealthAdmission = make(chan struct{}, maxConcurrentRoomHealthChecks)
	errRoomHealthBusy   = errors.New("scene room health check capacity is full")
)

// sceneRuntime 拥有 RPC 连接和唯一 AOI 轮询；身份表只保存值与成员凭据，不保存玩家状态指针。
type sceneRuntime struct {
	client      sceneClient
	roomClient  func(string) (sceneClient, error)
	roomClients map[string]sceneClient
	registry    sceneregistry.Reader
	discovery   bool
	namespace   string
	realmID     uint32 // demo 唯一服务区服，限定目录查询范围，避免其他区服房间影响容量预算。
	roomHealth  func(context.Context, string) (uint32, error)
	battleStore battleResultStore
	leaderboard *leaderboard.Service
	timeout     time.Duration
	interval    time.Duration
	maxBytes    int
	send        func(context.Context, ownership.Key, uint32, proto.Message) error

	mu                  sync.Mutex // 保护本地订阅和每个区服最近观察到的进程启动标识。
	subscriptions       map[sceneIdentity]sceneSubscription
	instances           map[uint32]string
	realmRevision       map[uint32]uint64     // 快照 RPC 返回时仅允许提交其开始时观察到的区服状态。
	lastMembershipCheck time.Time             // 低频管理校验时间戳；完整房间快照不会转发给客户端。
	pendingEnters       map[ownership.Key]int // 预留正在执行 Enter 的玩家名额，防止并发绕过硬容量。
	maxSubscriptions    int
	life                context.Context
	cancel              context.CancelFunc
	started             atomic.Bool
	ready               atomic.Bool
	startOnce           sync.Once
	stopOnce            sync.Once
	clientCloseOnce     sync.Once
	clientCloseErr      error
	wg                  sync.WaitGroup
	failures            atomic.Uint64
	backpressure        atomic.Uint64
}

// newSceneRuntime 在场景功能关闭时返回 nil；启用时只创建共享 RPC 客户端，不启动后台工作。
func newSceneRuntime(cfg config.SceneConfig, realmID uint32, send func(context.Context, ownership.Key, uint32, proto.Message) error, store battleResultStore, board *leaderboard.Service) (*sceneRuntime, error) {
	if cfg.Addr == "" && !cfg.Discovery {
		return nil, nil
	}
	if store == nil {
		return nil, errors.New("scene settlement requires PostgreSQL battle store")
	}
	if send == nil {
		return nil, errors.New("scene snapshot sender is required")
	}
	if cfg.MaxPlayersPerRealm <= 0 || cfg.MaxScenes <= 0 || cfg.MaxPlayersPerRealm > int(^uint(0)>>1)/cfg.MaxScenes {
		return nil, errors.New("invalid scene subscription capacity")
	}
	maxSubscriptions := cfg.MaxPlayersPerRealm * cfg.MaxScenes
	if maxSubscriptions > config.SceneSubscriptionLimit {
		return nil, errors.New("scene subscription capacity exceeds process limit")
	}
	var client sceneClient
	var registryClient *clientv3.Client
	var err error
	if cfg.Addr != "" && !cfg.Discovery {
		client, err = scenerpc.NewClient(scenerpc.ClientOptions{Address: cfg.Addr, Key: cfg.Key, Timeout: cfg.Timeout, MaxBytes: cfg.MaxBytes})
		if err != nil {
			return nil, err
		}
	}
	if cfg.Discovery {
		registryClient, err = sceneregistry.NewClient(cfg.Etcd)
		if err != nil {
			if client != nil {
				_ = client.Close()
			}
			return nil, err
		}
	}
	var registry sceneregistry.Reader
	if cfg.Discovery {
		registry = registryClient
	}
	life, cancel := context.WithCancel(context.Background())
	runtime := &sceneRuntime{client: client, registry: registry, discovery: cfg.Discovery, namespace: cfg.Etcd.Namespace, realmID: realmID, roomHealth: roomHealthCheck(cfg.Key, cfg.Timeout, cfg.MaxBytes), battleStore: store, leaderboard: board, timeout: cfg.Timeout, interval: 100 * time.Millisecond, maxBytes: cfg.MaxBytes, send: send, subscriptions: make(map[sceneIdentity]sceneSubscription), instances: make(map[uint32]string), realmRevision: make(map[uint32]uint64), pendingEnters: make(map[ownership.Key]int), maxSubscriptions: maxSubscriptions, life: life, cancel: cancel}
	if cfg.Discovery {
		runtime.roomClients = make(map[string]sceneClient)
		runtime.roomClient = func(address string) (sceneClient, error) {
			return scenerpc.NewClient(scenerpc.ClientOptions{Address: address, Key: cfg.Key, Timeout: cfg.Timeout, MaxBytes: cfg.MaxBytes})
		}
	}
	return runtime, nil
}

// roomHealthCheck 创建带内部 Bearer 鉴权的短连接探测；调用者为每个目标设置共享总时限。
func roomHealthCheck(key string, timeout time.Duration, maxBytes int) func(context.Context, string) (uint32, error) {
	return func(ctx context.Context, address string) (uint32, error) {
		client, err := scenerpc.NewClient(scenerpc.ClientOptions{Address: address, Key: key, Timeout: timeout, MaxBytes: maxBytes})
		if err != nil {
			return 0, err
		}
		defer client.Close()
		response, err := client.Health(ctx, &scenev1.HealthRequest{})
		if err != nil {
			return 0, err
		}
		return response.GetMemberCount(), nil
	}
}

func sceneIdentityOf(id player.RequestIdentity) sceneIdentity {
	return sceneIdentity{key: id.Key, node: id.Owner.NodeID, epoch: id.Owner.Epoch, session: id.SessionID, generation: id.Generation}
}

func sceneProtoIdentity(id player.RequestIdentity) *scenev1.Identity {
	return &scenev1.Identity{RealmId: id.Key.RealmID, PlayerId: id.Key.PlayerID, NodeId: id.Owner.NodeID, Epoch: id.Owner.Epoch, Generation: id.Generation}
}

func (s *sceneRuntime) callContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, s.timeout)
}

func (s *sceneRuntime) markUnavailable(err error) {
	if status.Code(err) == codes.Unavailable {
		s.ready.Store(false)
	}
}

// classifySceneEnterError 将可能已提交但未收到响应的 RPC 失败公开为可安全重试的结果未知。
func classifySceneEnterError(err error) error {
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.Canceled, codes.Internal, codes.Unknown:
		return errors.Join(persistence.ErrResultUnknown, err)
	case codes.ResourceExhausted:
		return errors.Join(persistence.ErrCapacity, err)
	case codes.InvalidArgument, codes.FailedPrecondition:
		return errors.Join(dispatch.ErrBadRequest, err)
	default:
		return err
	}
}

func (s *sceneRuntime) Enter(ctx context.Context, id player.RequestIdentity, req *gamev1.SceneEnterRequest) (*gamev1.SceneEnterResponse, error) {
	if req == nil {
		return nil, dispatch.ErrBadRequest
	}
	client, roomID, incarnation, err := s.enterClient(ctx, id.Key.RealmID, req.GetRoomId())
	if err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("scene entry is unavailable until a room is selected")
	}
	if s.discovery {
		s.mu.Lock()
		for key, current := range s.subscriptions {
			if key.key == id.Key && current.roomID != roomID {
				s.mu.Unlock()
				return nil, errors.New("leave the current room before switching rooms")
			}
		}
		s.mu.Unlock()
	}
	if err := s.reserveEnter(id.Key); err != nil {
		return nil, err
	}
	defer s.releaseEnter(id.Key)
	if ctx == nil {
		ctx = context.Background()
	}
	request := &scenev1.EnterRequest{Identity: sceneProtoIdentity(id), EnterSequence: req.EnterSequence}
	var resp *scenev1.EnterResponse
	for attempt := 0; attempt < 2; attempt++ {
		call, cancel := s.callContext(ctx)
		resp, err = client.Enter(call, request)
		cancel()
		if err == nil {
			break
		}
		s.markUnavailable(err)
		if status.Code(err) != codes.Unavailable {
			return nil, classifySceneEnterError(err)
		}
		if s.discovery {
			current, resolveErr := sceneregistry.Resolve(ctx, s.registry, s.namespace, roomID, id.Key.RealmID)
			if resolveErr != nil || current.Incarnation != incarnation {
				// Unavailable 可能是旧进程已提交后丢失响应；目录换代或不可读时禁止重试到新进程。
				return nil, classifySceneEnterError(err)
			}
		}
		// 新场景进程切换时，旧 gRPC transport 可能短暂拒绝拨号；Unavailable 也可能发生在服务端已提交后丢失响应。
		s.failures.Add(1)
		if attempt == 1 {
			return nil, classifySceneEnterError(err)
		}
	}
	if resp.GetStatus() != scenev1.Status_STATUS_OK || resp.GetMembership() == "" || resp.GetSnapshot() == nil || s.discovery && resp.GetSnapshot().GetInstanceId() == "" {
		return nil, errors.New("scene entry was not accepted")
	}
	// Enter 建立成员后立刻取成员局部快照；Enter 原始响应只用于兼容场景服务的入场确认。
	viewCall, viewCancel := s.callContext(ctx)
	view, viewErr := client.ViewSnapshot(viewCall, &scenev1.ViewSnapshotRequest{Identity: sceneProtoIdentity(id), Membership: resp.GetMembership()})
	viewCancel()
	if viewErr != nil {
		s.markUnavailable(viewErr)
		return nil, viewErr
	}
	if view == nil || view.GetStatus() != scenev1.Status_STATUS_OK || view.GetSnapshot() == nil || view.GetMembership() != resp.GetMembership() || !proto.Equal(view.GetIdentity(), sceneProtoIdentity(id)) || view.GetSnapshot().GetInstanceId() != resp.GetSnapshot().GetInstanceId() {
		return nil, errors.New("scene entry local view is unavailable or stale")
	}
	resp.Snapshot = view.Snapshot
	if s.discovery {
		current, resolveErr := sceneregistry.Resolve(ctx, s.registry, s.namespace, roomID, id.Key.RealmID)
		if resolveErr != nil || current.Incarnation != incarnation {
			if resolveErr != nil {
				return nil, errors.Join(persistence.ErrResultUnknown, resolveErr)
			}
			return nil, persistence.ErrResultUnknown
		}
	}
	s.mu.Lock()
	for key := range s.subscriptions {
		if key.key == id.Key {
			if key != sceneIdentityOf(id) {
				delete(s.subscriptions, key)
			}
		}
	}
	s.subscriptions[sceneIdentityOf(id)] = sceneSubscription{identity: id, membership: resp.Membership, roomID: roomID, incarnation: incarnation, instanceID: resp.Snapshot.InstanceId, client: client}
	if resp.Snapshot.InstanceId != "" {
		s.instances[id.Key.RealmID] = resp.Snapshot.InstanceId
	}
	s.realmRevision[id.Key.RealmID]++
	s.mu.Unlock()
	return &gamev1.SceneEnterResponse{Membership: resp.Membership, Snapshot: resp.Snapshot}, nil
}

// enterClient 通过认证区服解析可信房间目录；发现模式绝不把客户端数据当作地址。
func (s *sceneRuntime) enterClient(ctx context.Context, realm uint32, roomID string) (sceneClient, string, string, error) {
	if !s.discovery {
		if roomID != "" && roomID != "default" {
			return nil, "", "", errors.New("unknown scene room")
		}
		return s.client, "default", "", nil
	}
	if roomID == "" {
		return nil, "", "", errors.New("room_id is required")
	}
	room, err := sceneregistry.Resolve(ctx, s.registry, s.namespace, roomID, realm)
	if err != nil {
		return nil, "", "", err
	}
	client, err := s.discoveredRoomClient(room)
	if err != nil {
		return nil, "", "", err
	}
	return client, room.RoomID, room.Incarnation, nil
}

// discoveredRoomClient 缓存登记 incarnation 对应的连接，并在同名进程重启时清除旧订阅。
func (s *sceneRuntime) discoveredRoomClient(room sceneregistry.Room) (sceneClient, error) {
	if s.roomClient == nil {
		return nil, errors.New("scene room client factory is unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := room.RoomID + "\x00" + room.Incarnation
	if client := s.roomClients[key]; client != nil {
		return client, nil
	}
	client, err := s.roomClient(room.Address)
	if err != nil {
		return nil, err
	}
	// 同名房间的新 incarnation 不能继承旧连接或旧成员订阅。
	for cacheKey, old := range s.roomClients {
		cachedRoomID, _, hasSeparator := strings.Cut(cacheKey, "\x00")
		if hasSeparator && cachedRoomID == room.RoomID {
			delete(s.roomClients, cacheKey)
			_ = old.Close()
		}
	}
	for identity, sub := range s.subscriptions {
		if sub.roomID == room.RoomID && sub.incarnation != room.Incarnation {
			delete(s.subscriptions, identity)
		}
	}
	s.roomClients[key] = client
	return client, nil
}

// reserveEnter 限制活跃订阅与进行中 Enter 的玩家总数；同一玩家的重连复用一个名额。
func (s *sceneRuntime) reserveEnter(key ownership.Key) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	used := make(map[ownership.Key]struct{}, len(s.subscriptions)+len(s.pendingEnters))
	for identity := range s.subscriptions {
		used[identity.key] = struct{}{}
	}
	for pending, count := range s.pendingEnters {
		if count > 0 {
			used[pending] = struct{}{}
		}
	}
	if _, alreadyPresent := used[key]; !alreadyPresent && (s.maxSubscriptions <= 0 || len(used) >= s.maxSubscriptions) {
		return persistence.ErrCapacity
	}
	s.pendingEnters[key]++
	return nil
}

func (s *sceneRuntime) releaseEnter(key ownership.Key) {
	s.mu.Lock()
	if s.pendingEnters[key] <= 1 {
		delete(s.pendingEnters, key)
	} else {
		s.pendingEnters[key]--
	}
	s.mu.Unlock()
}

func (s *sceneRuntime) Move(ctx context.Context, id player.RequestIdentity, req *gamev1.SceneMoveRequest) (*gamev1.SceneMoveResponse, error) {
	sub, err := s.lookup(id, req.Membership)
	if err != nil {
		return nil, err
	}
	call, cancel := s.callContext(ctx)
	defer cancel()
	resp, err := sub.client.Move(call, &scenev1.MoveRequest{Identity: sceneProtoIdentity(id), Membership: sub.membership, InputSequence: req.InputSequence, DirectionX: req.DirectionX, DirectionY: req.DirectionY})
	if err != nil {
		s.markUnavailable(err)
		return nil, err
	}
	return &gamev1.SceneMoveResponse{Accepted: resp.GetStatus() == scenev1.Status_STATUS_OK}, nil
}

// PlaceBomb 仅允许当前本地订阅凭据放弹，并把取消与超时传递到场景服务。
func (s *sceneRuntime) PlaceBomb(ctx context.Context, id player.RequestIdentity, req *gamev1.ScenePlaceBombRequest) (*gamev1.ScenePlaceBombResponse, error) {
	if req == nil || req.Membership == "" || req.InputSequence == 0 {
		return nil, dispatch.ErrBadRequest
	}
	sub, err := s.lookup(id, req.Membership)
	if err != nil {
		return nil, err
	}
	call, cancel := s.callContext(ctx)
	defer cancel()
	resp, err := sub.client.PlaceBomb(call, &scenev1.PlaceBombRequest{Identity: sceneProtoIdentity(id), Membership: sub.membership, InputSequence: req.InputSequence})
	if err != nil {
		s.markUnavailable(err)
		return nil, err
	}
	return &gamev1.ScenePlaceBombResponse{Accepted: resp.GetStatus() == scenev1.Status_STATUS_OK}, nil
}

func (s *sceneRuntime) Heartbeat(ctx context.Context, id player.RequestIdentity, req *gamev1.SceneHeartbeatRequest) (*gamev1.SceneHeartbeatResponse, error) {
	sub, err := s.lookup(id, req.Membership)
	if err != nil {
		return nil, err
	}
	call, cancel := s.callContext(ctx)
	defer cancel()
	resp, err := sub.client.Heartbeat(call, &scenev1.HeartbeatRequest{Identity: sceneProtoIdentity(id), Membership: sub.membership, LastAppliedSeq: req.GetLastAppliedSeq()})
	if err != nil {
		s.markUnavailable(err)
		return nil, err
	}
	return &gamev1.SceneHeartbeatResponse{Accepted: resp.GetStatus() == scenev1.Status_STATUS_OK, LatestSeq: resp.GetLatestSeq()}, nil
}

func (s *sceneRuntime) Leave(ctx context.Context, id player.RequestIdentity, req *gamev1.SceneLeaveRequest) (*gamev1.SceneLeaveResponse, error) {
	if req.Membership == "" {
		return nil, errors.New("scene membership is required")
	}
	sub, lookupErr := s.lookup(id, req.Membership)
	if lookupErr != nil && !s.discovery {
		sub.client = s.client
	} else if lookupErr != nil {
		return nil, lookupErr
	}
	if sub.client == nil {
		return nil, errors.New("scene leave is unavailable")
	}
	call, cancel := s.callContext(ctx)
	resp, rpcErr := sub.client.Leave(call, &scenev1.LeaveRequest{Identity: sceneProtoIdentity(id), Membership: req.Membership})
	cancel()
	if rpcErr != nil {
		s.markUnavailable(rpcErr)
		if s.discovery {
			s.clearSubscriptionIfRoomChanged(ctx, id, sub)
		} else {
			// 旧单实例路径延续原重试语义；客户端须复用 membership 重试 Leave。
			s.removeIfMatches(id, req.Membership)
		}
		return nil, rpcErr
	}
	left := resp != nil && resp.GetStatus() == scenev1.Status_STATUS_OK
	if !s.discovery || left {
		s.removeIfMatches(id, req.Membership)
	} else if s.discovery && resp != nil && resp.GetStatus() == scenev1.Status_STATUS_STALE_MEMBERSHIP {
		// 场景明确拒绝旧凭据，说明成员已失效，可以安全解除本地切房锁。
		s.removeIfMatches(id, req.Membership)
	}
	return &gamev1.SceneLeaveResponse{Left: left}, nil
}

// clearSubscriptionIfRoomChanged 只有目录成功证明房间已下线或 incarnation 改变时才释放未知 Leave 的订阅。
func (s *sceneRuntime) clearSubscriptionIfRoomChanged(ctx context.Context, id player.RequestIdentity, sub sceneSubscription) {
	rooms, err := sceneregistry.List(ctx, s.registry, s.namespace, id.Key.RealmID)
	if err != nil {
		s.failures.Add(1)
		return
	}
	for _, room := range rooms {
		if room.RoomID == sub.roomID {
			if room.Incarnation != sub.incarnation {
				s.removeRoomSubscriptions(id.Key.RealmID, sub.roomID, sub.incarnation)
			}
			return
		}
	}
	s.removeRoomSubscriptions(id.Key.RealmID, sub.roomID, sub.incarnation)
}

func (s *sceneRuntime) removeRoomSubscriptions(realm uint32, roomID, incarnation string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for key, sub := range s.subscriptions {
		if key.key.RealmID == realm && sub.roomID == roomID && sub.incarnation == incarnation {
			delete(s.subscriptions, key)
			changed = true
		}
	}
	if changed {
		s.realmRevision[realm]++
	}
}

func (s *sceneRuntime) Snapshot(ctx context.Context, id player.RequestIdentity, req *gamev1.SceneSnapshotRequest) (*gamev1.SceneSnapshotResponse, error) {
	sub, err := s.lookup(id, req.Membership)
	if err != nil {
		return nil, err
	}
	if s.discovery {
		if err := s.validateSubscriptionRoom(ctx, id, sub); err != nil {
			return nil, err
		}
	}
	call, cancel := s.callContext(ctx)
	defer cancel()
	resp, err := sub.client.ViewSnapshot(call, &scenev1.ViewSnapshotRequest{Identity: sceneProtoIdentity(id), Membership: sub.membership})
	if err != nil {
		s.markUnavailable(err)
		return nil, err
	}
	if resp.GetStatus() != scenev1.Status_STATUS_OK || resp.GetSnapshot() == nil || resp.GetMembership() != sub.membership || !proto.Equal(resp.GetIdentity(), sceneProtoIdentity(id)) {
		return nil, errors.New("scene snapshot unavailable")
	}
	if resp.GetSnapshot().GetInstanceId() == "" || resp.GetSnapshot().GetInstanceId() != sub.instanceID {
		s.removeIfMatches(id, sub.membership)
		return nil, errors.New("scene world instance has changed")
	}
	if !s.isCurrentSubscription(sub) {
		return nil, errors.New("scene membership changed during snapshot")
	}
	if s.discovery {
		if err := s.validateSnapshotSubscription(ctx, id, sub, resp.GetSnapshot()); err != nil {
			return nil, err
		}
	}
	return &gamev1.SceneSnapshotResponse{Snapshot: resp.Snapshot}, nil
}

// validateSubscriptionRoom 确保动态订阅仍指向目录中的同一启动 incarnation。
func (s *sceneRuntime) validateSubscriptionRoom(ctx context.Context, id player.RequestIdentity, sub sceneSubscription) error {
	room, err := sceneregistry.Resolve(ctx, s.registry, s.namespace, sub.roomID, id.Key.RealmID)
	if err == nil && room.Incarnation == sub.incarnation {
		return nil
	}
	s.clearSubscriptionIfRoomChanged(ctx, id, sub)
	return errors.New("scene room instance is no longer registered")
}

// validateSnapshotSubscription 同时核验目录启动标识和场景世界实例标识，避免旧成员看到重启后的房间状态。
func (s *sceneRuntime) validateSnapshotSubscription(ctx context.Context, id player.RequestIdentity, sub sceneSubscription, snapshot *gamev1.SceneSnapshot) error {
	if err := s.validateSubscriptionRoom(ctx, id, sub); err != nil {
		return err
	}
	if snapshot == nil || snapshot.GetInstanceId() == "" || snapshot.GetInstanceId() != sub.instanceID {
		s.removeIfMatches(id, sub.membership)
		return errors.New("scene world instance has changed")
	}
	return nil
}

// Leaderboard 仅根据框架认证身份中的区服查询排行榜，不依赖场景成员资格。
func (s *sceneRuntime) Leaderboard(ctx context.Context, id player.RequestIdentity, _ *gamev1.SceneLeaderboardRequest) (*gamev1.SceneLeaderboardResponse, error) {
	if s.leaderboard == nil || id.Key.RealmID == 0 {
		return nil, errors.New("leaderboard is unavailable")
	}
	entries, err := s.leaderboard.Top(ctx, id.Key.RealmID)
	if err != nil {
		return nil, err
	}
	response := &gamev1.SceneLeaderboardResponse{Entries: make([]*gamev1.SceneLeaderboardResponse_Entry, 0, len(entries))}
	for _, entry := range entries {
		response.Entries = append(response.Entries, &gamev1.SceneLeaderboardResponse_Entry{PlayerId: entry.PlayerID, Wins: entry.Wins})
	}
	return response, nil
}

// Rooms 只依据框架认证身份中的区服列出可用房间，目录中的地址仅用于服务端健康探测。
func (s *sceneRuntime) Rooms(ctx context.Context, id player.RequestIdentity, _ *gamev1.SceneRoomsRequest) (*gamev1.SceneRoomsResponse, error) {
	if id.Key.RealmID == 0 {
		return nil, errors.New("authenticated realm is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if s.discovery {
		if s.registry == nil {
			return nil, errors.New("scene room directory is unavailable")
		}
		queryCtx, cancel := context.WithTimeout(ctx, roomDiscoveryTimeout)
		defer cancel()
		rooms, err := sceneregistry.List(queryCtx, s.registry, s.namespace, id.Key.RealmID)
		if err != nil {
			return nil, err
		}
		if err := queryCtx.Err(); err != nil {
			return nil, fmt.Errorf("scene room refresh canceled or timed out: %w", err)
		}
		return s.discoveredRooms(queryCtx, rooms)
	}
	if s.client == nil {
		return nil, errors.New("scene service is unavailable")
	}
	call, cancel := s.callContext(ctx)
	defer cancel()
	health, err := s.client.Health(call, &scenev1.HealthRequest{})
	if err != nil {
		return nil, err
	}
	if health == nil || health.GetStatus() != scenev1.Status_STATUS_OK {
		return nil, errors.New("scene health check failed")
	}
	return &gamev1.SceneRoomsResponse{Rooms: []*gamev1.SceneRoom{{RoomId: "default", Name: "默认房间", MemberCount: health.GetMemberCount()}}}, nil
}

func (s *sceneRuntime) discoveredRooms(ctx context.Context, rooms []sceneregistry.Room) (*gamev1.SceneRoomsResponse, error) {
	response := &gamev1.SceneRoomsResponse{Rooms: make([]*gamev1.SceneRoom, 0, len(rooms))}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("scene room refresh canceled or timed out: %w", err)
	}
	if len(rooms) == 0 {
		return response, nil
	}
	if s.roomHealth == nil {
		return nil, errors.New("scene health checker is unavailable")
	}
	type result struct {
		index   int
		members uint32
		err     error
	}
	results := make(chan result, len(rooms))
	jobs := make(chan int)
	workerCount := len(rooms)
	if workerCount > roomHealthWorkersPerRequest {
		workerCount = roomHealthWorkersPerRequest
	}
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for i := 0; i < workerCount; i++ {
		go func() {
			defer workers.Done()
			for index := range jobs {
				var count uint32
				var err error
				select {
				case roomHealthAdmission <- struct{}{}:
					call, cancel := context.WithTimeout(ctx, roomHealthTimeout)
					count, err = s.roomHealth(call, rooms[index].Address)
					cancel()
					<-roomHealthAdmission
				case <-ctx.Done():
					err = ctx.Err()
				default:
					err = errRoomHealthBusy
				}
				results <- result{index: index, members: count, err: err}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for i := range rooms {
			select {
			case jobs <- i:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { workers.Wait(); close(results) }()
	counts, healthy := make([]uint32, len(rooms)), make([]bool, len(rooms))
	completed := 0
	var admissionBusy bool
	for result := range results {
		completed++
		if errors.Is(result.err, errRoomHealthBusy) {
			admissionBusy = true
			continue
		}
		if result.err == nil {
			counts[result.index], healthy[result.index] = result.members, true
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("scene room refresh canceled or timed out: %w", err)
	}
	if completed != len(rooms) {
		return nil, errors.New("scene room refresh ended before all health checks completed")
	}
	if admissionBusy {
		return nil, errRoomHealthBusy
	}
	for i, room := range rooms {
		if healthy[i] {
			response.Rooms = append(response.Rooms, &gamev1.SceneRoom{RoomId: room.RoomID, Name: room.Name, MemberCount: counts[i]})
		}
	}
	return response, nil
}

func (s *sceneRuntime) lookup(id player.RequestIdentity, credential string) (sceneSubscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subscriptions[sceneIdentityOf(id)]
	if !ok || credential == "" || sub.membership != credential {
		return sceneSubscription{}, errors.New("scene membership is stale")
	}
	if sub.client == nil {
		sub.client = s.client
	}
	return sub, nil
}

func (s *sceneRuntime) removeIfMatches(id player.RequestIdentity, credential string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := sceneIdentityOf(id)
	sub, ok := s.subscriptions[key]
	if !ok || credential == "" || sub.membership != credential {
		return false
	}
	delete(s.subscriptions, key)
	s.realmRevision[id.Key.RealmID]++
	return true
}

// start 先验证服务可用，再启动快照与结算两个后台循环；失败时关闭连接，避免半启动资源残留。
func (s *sceneRuntime) start() error {
	var startErr error
	s.startOnce.Do(func() {
		if s.discovery {
			ctx, cancel := s.callContext(s.life)
			if s.realmID == 0 {
				startErr = errors.New("scene discovery requires the demo realm ID")
				s.cancel()
				_ = s.closeClient()
				cancel()
				return
			}
			_, err := sceneregistry.List(ctx, s.registry, s.namespace, s.realmID)
			cancel()
			if err != nil {
				startErr = err
				s.cancel()
				_ = s.closeClient()
				return
			}
			s.ready.Store(true)
			s.started.Store(true)
			s.wg.Add(2)
			go s.run()
			go s.runSettlement()
			return
		}
		ctx, cancel := s.callContext(s.life)
		defer cancel()
		health, err := s.client.Health(ctx, &scenev1.HealthRequest{})
		if err != nil {
			startErr = err
			s.cancel()
			_ = s.closeClient()
			return
		}
		if health == nil || health.GetStatus() != scenev1.Status_STATUS_OK {
			startErr = errors.New("scene health check failed")
			s.cancel()
			_ = s.closeClient()
			return
		}
		s.ready.Store(true)
		s.started.Store(true)
		s.wg.Add(2)
		go s.run()
		go s.runSettlement()
	})
	if !s.started.Load() && startErr == nil {
		return errors.New("scene runtime cannot be restarted")
	}
	return startErr
}

func (s *sceneRuntime) run() {
	defer s.wg.Done()
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	lastHealth := time.Now()
	for {
		select {
		case <-s.life.Done():
			return
		case <-ticker.C:
			if s.discovery && time.Since(lastHealth) >= time.Second {
				checkCtx, cancel := s.callContext(s.life)
				_, err := sceneregistry.List(checkCtx, s.registry, s.namespace, s.realmID)
				cancel()
				s.ready.Store(err == nil)
				if err != nil {
					s.failures.Add(1)
				}
				lastHealth = time.Now()
			}
			if !s.discovery && time.Since(lastHealth) >= time.Second {
				ctx, cancel := s.callContext(s.life)
				health, err := s.client.Health(ctx, &scenev1.HealthRequest{})
				cancel()
				s.ready.Store(err == nil && health != nil && health.GetStatus() == scenev1.Status_STATUS_OK)
				if err != nil || health == nil || health.GetStatus() != scenev1.Status_STATUS_OK {
					s.failures.Add(1)
				}
				lastHealth = time.Now()
			}
			s.pollOnce(s.life)
		}
	}
}

// runSettlement 独立轮询待确认战果，避免快照或推送延迟阻塞结算。
func (s *sceneRuntime) runSettlement() {
	defer s.wg.Done()
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.life.Done():
			return
		case <-ticker.C:
			s.settlePendingResults(s.life)
		}
	}
}

func (s *sceneRuntime) pollOnce(ctx context.Context) {
	s.pollAOIViews(ctx)
}

// pollAOIViews 按房间与区服收集有效成员，批量取回有变化的成员补丁并逐成员校验后转发。
// 推送失败只计入背压，不释放成员；心跳序号让客户端发现漏掉的末尾补丁并请求重同步。
func (s *sceneRuntime) pollAOIViews(ctx context.Context) {
	type groupKey struct {
		realm       uint32
		room        string
		incarnation string
		instance    string
	}
	groups := make(map[groupKey][]sceneSubscription)
	s.mu.Lock()
	for _, sub := range s.subscriptions {
		if sub.client == nil {
			sub.client = s.client
		}
		key := groupKey{realm: sub.identity.Key.RealmID, room: sub.roomID, incarnation: sub.incarnation, instance: sub.instanceID}
		groups[key] = append(groups[key], sub)
	}
	s.mu.Unlock()
	keys := make([]groupKey, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].realm != keys[j].realm {
			return keys[i].realm < keys[j].realm
		}
		if keys[i].room != keys[j].room {
			return keys[i].room < keys[j].room
		}
		if keys[i].incarnation != keys[j].incarnation {
			return keys[i].incarnation < keys[j].incarnation
		}
		return keys[i].instance < keys[j].instance
	})
	s.mu.Lock()
	reconcile := time.Since(s.lastMembershipCheck) >= membershipReconcileInterval
	if reconcile {
		s.lastMembershipCheck = time.Now()
	}
	s.mu.Unlock()
	if reconcile {
		for _, key := range keys {
			s.reconcileMemberships(ctx, groups[key])
		}
	}
	for _, key := range keys {
		subs := groups[key]
		sort.Slice(subs, func(i, j int) bool {
			if subs[i].identity.Key.PlayerID != subs[j].identity.Key.PlayerID {
				return subs[i].identity.Key.PlayerID < subs[j].identity.Key.PlayerID
			}
			return subs[i].identity.Generation < subs[j].identity.Generation
		})
		if s.discovery {
			if err := s.validateSubscriptionRoom(ctx, subs[0].identity, subs[0]); err != nil {
				s.failures.Add(1)
				continue
			}
		}
		for _, batch := range s.viewBatches(subs) {
			if len(batch) == 0 {
				continue
			}
			refs := make([]*scenev1.ViewRef, 0, len(batch))
			byMember := make(map[sceneProtoIdentityKey]sceneSubscription, len(batch))
			for _, sub := range batch {
				identity := sceneProtoIdentity(sub.identity)
				refs = append(refs, &scenev1.ViewRef{Identity: identity, Membership: sub.membership})
				byMember[sceneProtoKey(identity)] = sub
			}
			call, cancel := s.callContext(ctx)
			resp, err := batch[0].client.PollViews(call, &scenev1.PollViewsRequest{Views: refs})
			cancel()
			if err != nil {
				s.failures.Add(1)
				s.markUnavailable(err)
				continue
			}
			if resp == nil || resp.GetStatus() != scenev1.Status_STATUS_OK {
				s.failures.Add(1)
				continue
			}
			if s.discovery {
				if err := s.validateSubscriptionRoom(ctx, batch[0].identity, batch[0]); err != nil {
					s.failures.Add(1)
					continue
				}
			}
			for _, update := range resp.GetUpdates() {
				if update == nil || update.GetIdentity() == nil || update.GetPatch() == nil || !hasScenePatchChanges(update.GetPatch()) {
					continue
				}
				identity := update.GetIdentity()
				key := sceneProtoKey(identity)
				sub, ok := byMember[key]
				if !ok || update.GetMembership() != sub.membership || !proto.Equal(identity, sceneProtoIdentity(sub.identity)) || update.GetPatch().GetInstanceId() != sub.instanceID || update.GetPatch().GetStreamSeq() <= update.GetPatch().GetBaseSeq() || !s.isCurrentSubscription(sub) {
					continue
				}
				push := &gamev1.ScenePatchPush{Membership: sub.membership, Patch: proto.Clone(update.GetPatch()).(*gamev1.ScenePatch)}
				sendCtx, sendCancel := s.callContext(ctx)
				err := s.send(sendCtx, sub.identity.Key, uint32(gamev1.PushCommand_PUSH_SCENE_PATCH), push)
				sendCancel()
				if err != nil {
					s.failures.Add(1)
					s.backpressure.Add(1)
				}
			}
		}
	}
}

// reconcileMemberships 每五秒以内用一次管理快照回收已过期成员；该快照只用于身份清理，不进入客户端推送路径。
func (s *sceneRuntime) reconcileMemberships(ctx context.Context, subs []sceneSubscription) {
	if len(subs) == 0 {
		return
	}
	observed := subs[0]
	if s.discovery {
		if err := s.validateSubscriptionRoom(ctx, observed.identity, observed); err != nil {
			s.failures.Add(1)
			return
		}
	}
	call, cancel := s.callContext(ctx)
	resp, err := observed.client.Snapshot(call, &scenev1.SnapshotRequest{RealmId: observed.identity.Key.RealmID})
	cancel()
	if err != nil {
		s.failures.Add(1)
		s.markUnavailable(err)
		if !s.discovery && status.Code(err) == codes.NotFound {
			for _, sub := range subs {
				s.removeObservedSubscription(sub)
			}
		}
		return
	}
	if resp == nil || resp.GetStatus() != scenev1.Status_STATUS_OK || resp.GetSnapshot() == nil {
		s.failures.Add(1)
		return
	}
	if s.discovery {
		if err := s.validateSubscriptionRoom(ctx, observed.identity, observed); err != nil {
			s.failures.Add(1)
			return
		}
	}
	snapshot := resp.GetSnapshot()
	if snapshot.GetInstanceId() == "" || snapshot.GetInstanceId() != observed.instanceID {
		for _, sub := range subs {
			s.removeObservedSubscription(sub)
		}
		s.mu.Lock()
		s.instances[observed.identity.Key.RealmID] = snapshot.GetInstanceId()
		s.mu.Unlock()
		return
	}
	present := make(map[struct {
		player     int64
		generation uint64
	}]struct{}, len(snapshot.GetPlayers()))
	for _, member := range snapshot.GetPlayers() {
		if member != nil {
			present[struct {
				player     int64
				generation uint64
			}{member.GetPlayerId(), member.GetGeneration()}] = struct{}{}
		}
	}
	for _, sub := range subs {
		if _, ok := present[struct {
			player     int64
			generation uint64
		}{sub.identity.Key.PlayerID, sub.identity.Generation}]; !ok {
			s.removeObservedSubscription(sub)
		}
	}
}

func (s *sceneRuntime) removeObservedSubscription(observed sceneSubscription) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := sceneIdentityOf(observed.identity)
	current, ok := s.subscriptions[key]
	if ok && current.membership == observed.membership && current.instanceID == observed.instanceID && current.roomID == observed.roomID && current.incarnation == observed.incarnation {
		delete(s.subscriptions, key)
		s.realmRevision[observed.identity.Key.RealmID]++
	}
}

// viewBatches 按 MaxBytes 上限贪心拆分 PollViews 请求，单个身份引用超限时跳过且保留成员订阅。
func (s *sceneRuntime) viewBatches(subs []sceneSubscription) [][]sceneSubscription {
	limit := s.maxBytes
	if limit <= 0 {
		limit = 256 << 10
	}
	batches := make([][]sceneSubscription, 0, 1)
	current := make([]sceneSubscription, 0)
	for _, sub := range subs {
		candidate := append(append([]sceneSubscription(nil), current...), sub)
		request := &scenev1.PollViewsRequest{Views: make([]*scenev1.ViewRef, 0, len(candidate))}
		for _, item := range candidate {
			request.Views = append(request.Views, &scenev1.ViewRef{Identity: sceneProtoIdentity(item.identity), Membership: item.membership})
		}
		if proto.Size(request) > limit {
			if len(current) == 0 {
				s.failures.Add(1)
				continue
			}
			batches = append(batches, current)
			current = []sceneSubscription{sub}
			request.Views = []*scenev1.ViewRef{{Identity: sceneProtoIdentity(sub.identity), Membership: sub.membership}}
			if proto.Size(request) > limit {
				s.failures.Add(1)
				current = nil
			}
			continue
		}
		current = candidate
	}
	if len(current) > 0 {
		batches = append(batches, current)
	}
	return batches
}

func hasScenePatchChanges(patch *gamev1.ScenePatch) bool {
	return patch != nil && (len(patch.ChunksEntered) != 0 || len(patch.ChunksLeft) != 0 || len(patch.TileChanges) != 0 || len(patch.PlayersEntered) != 0 || len(patch.PlayersChanged) != 0 || len(patch.PlayersLeft) != 0 || len(patch.BombsEntered) != 0 || len(patch.BombsLeft) != 0 || len(patch.BlastChunksChanged) != 0 || patch.Battle != nil)
}

// pollDiscoveredRooms 保留既有显式测试入口，实际工作复用统一的成员 AOI 批量轮询。
func (s *sceneRuntime) pollDiscoveredRooms(ctx context.Context) {
	s.pollAOIViews(ctx)
}

func (s *sceneRuntime) isCurrentSubscription(observed sceneSubscription) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.subscriptions[sceneIdentityOf(observed.identity)]
	return ok && current.membership == observed.membership && current.roomID == observed.roomID && current.incarnation == observed.incarnation && current.instanceID == observed.instanceID && current.client == observed.client
}

func (s *sceneRuntime) clearRealmLocked(realm uint32) {
	for key := range s.subscriptions {
		if key.key.RealmID == realm {
			delete(s.subscriptions, key)
		}
	}
}
func (s *sceneRuntime) clearRealm(realm uint32) {
	s.mu.Lock()
	s.clearRealmLocked(realm)
	s.mu.Unlock()
}

func (s *sceneRuntime) stats() map[string]any {
	s.mu.Lock()
	members := len(s.subscriptions)
	s.mu.Unlock()
	return map[string]any{"ready": s.ready.Load(), "members": members, "failures": s.failures.Load(), "backpressure": s.backpressure.Load()}
}

// shutdown 取消唯一轮询循环并等待所有限时 RPC 与发送完成后再关闭共享连接。
func (s *sceneRuntime) shutdown() error {
	if s == nil {
		return nil
	}
	s.stopOnce.Do(func() {
		s.ready.Store(false)
		s.cancel()
		s.wg.Wait()
		s.mu.Lock()
		clear(s.subscriptions)
		clear(s.instances)
		s.mu.Unlock()
	})
	return s.closeClient()
}

func (s *sceneRuntime) closeClient() error {
	s.clientCloseOnce.Do(func() {
		if s.client != nil {
			s.clientCloseErr = errors.Join(s.clientCloseErr, s.client.Close())
		}
		s.mu.Lock()
		clients := s.roomClients
		s.roomClients = nil
		s.mu.Unlock()
		for _, client := range clients {
			s.clientCloseErr = errors.Join(s.clientCloseErr, client.Close())
		}
		if closer, ok := s.registry.(interface{ Close() error }); ok {
			s.clientCloseErr = errors.Join(s.clientCloseErr, closer.Close())
		}
	})
	return s.clientCloseErr
}

var _ gameScene.Gateway = (*sceneRuntime)(nil)
