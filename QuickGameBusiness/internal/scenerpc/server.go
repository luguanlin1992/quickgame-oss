// Package scenerpc 提供仅供本机 demo 使用的共享场景 gRPC 服务和客户端。
package scenerpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	scenev1 "example.local/demo/gen/scene/v1"
	"example.local/demo/internal/scene"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	defaultTimeout  = time.Second
	defaultInFlight = 64
	defaultMaxBytes = 256 << 10
)

// ServerOptions 限制内部服务的身份凭据、调用时长、并发和单条消息大小。
type ServerOptions struct {
	Key         string        // 所有 RPC 必须提供的独立 Bearer 密钥。
	Timeout     time.Duration // 无论客户端 deadline 如何，服务端处理时间都不超过此值。
	MaxInFlight int           // 达到上限后立即拒绝新的请求，不把无限队列转移到服务端。
	MaxBytes    int           // protobuf 请求和响应的最大编码字节数。
	RealmID     uint32        // 非零时，只处理该区服请求；零值保留旧的多区服兼容行为。
}

// ClientOptions 描述 demo 到本机场景服务的共享连接参数。
type ClientOptions struct {
	Address  string        // loopback 场景服务地址。
	Key      string        // 与服务端配置相同的内部 Bearer 密钥。
	Timeout  time.Duration // 调用方未设置更短 deadline 时采用的请求时限。
	MaxBytes int           // 客户端接收和发送的 protobuf 字节上限。
}

// NewServer 创建注册了认证、请求上限和 SceneService 的 gRPC 服务；调用方负责 Serve、Tick 和关闭。
func NewServer(world *scene.World, opts ServerOptions) (*grpc.Server, error) {
	if world == nil || len(opts.Key) < 32 {
		return nil, errors.New("scene RPC requires a world and key of at least 32 bytes")
	}
	if opts.Timeout == 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.MaxInFlight == 0 {
		opts.MaxInFlight = defaultInFlight
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = defaultMaxBytes
	}
	if opts.Timeout < 0 || opts.MaxInFlight < 1 || opts.MaxBytes < 1 {
		return nil, errors.New("invalid scene RPC limits")
	}
	if opts.MaxBytes < world.MinimumAOIMessageBytes() {
		return nil, fmt.Errorf("scene RPC MaxBytes %d is below AOI minimum %d", opts.MaxBytes, world.MinimumAOIMessageBytes())
	}
	s := grpc.NewServer(grpc.UnaryInterceptor(newUnaryInterceptor(opts)), grpc.MaxRecvMsgSize(opts.MaxBytes), grpc.MaxSendMsgSize(opts.MaxBytes))
	scenev1.RegisterSceneServiceServer(s, &service{world: world, maxBytes: opts.MaxBytes})
	return s, nil
}

// unaryGate 在鉴权后施加每请求 deadline、并发准入和 protobuf 编码大小上限。
type unaryGate struct {
	opts  ServerOptions
	slots chan struct{}
}

func newUnaryInterceptor(opts ServerOptions) grpc.UnaryServerInterceptor {
	g := &unaryGate{opts: opts, slots: make(chan struct{}, opts.MaxInFlight)}
	return g.intercept
}

func (g *unaryGate) intercept(parent context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if !loopbackPeer(parent) {
		return nil, status.Error(codes.PermissionDenied, "scene RPC accepts loopback peers only")
	}
	md, _ := metadata.FromIncomingContext(parent)
	auth := md.Get("authorization")
	if len(auth) != 1 || auth[0] != "Bearer "+g.opts.Key {
		return nil, status.Error(codes.Unauthenticated, "invalid scene RPC credentials")
	}
	if g.opts.RealmID != 0 {
		if message, ok := req.(proto.Message); ok && realmMismatch(message.ProtoReflect(), g.opts.RealmID) {
			return nil, status.Error(codes.PermissionDenied, "scene RPC realm does not match this room")
		}
	}
	if message, ok := req.(proto.Message); ok && proto.Size(message) > g.opts.MaxBytes {
		return nil, status.Error(codes.ResourceExhausted, "scene RPC message exceeds limit")
	}
	ctx, cancel := context.WithTimeout(parent, g.opts.Timeout)
	defer cancel()
	select {
	case g.slots <- struct{}{}:
		defer func() { <-g.slots }()
	case <-ctx.Done():
		return nil, status.FromContextError(ctx.Err()).Err()
	default:
		return nil, status.Error(codes.ResourceExhausted, "scene RPC concurrency limit reached")
	}
	out, err := handler(ctx, req)
	if errors.Is(err, context.DeadlineExceeded) {
		return nil, status.Error(codes.DeadlineExceeded, "scene RPC deadline exceeded")
	}
	if errors.Is(err, context.Canceled) {
		return nil, status.Error(codes.Canceled, "scene RPC canceled")
	}
	if err == nil {
		if message, ok := out.(proto.Message); ok && proto.Size(message) > g.opts.MaxBytes {
			return nil, status.Error(codes.ResourceExhausted, "scene RPC response exceeds limit")
		}
	}
	return out, err
}

func realmMismatch(message protoreflect.Message, realm uint32) bool {
	found, mismatch := false, false
	var inspect func(protoreflect.Message)
	inspect = func(current protoreflect.Message) {
		fields := current.Descriptor().Fields()
		for i := 0; i < fields.Len() && !mismatch; i++ {
			fd := fields.Get(i)
			if fd.Name() == "realm_id" {
				found = true
				if !current.Has(fd) || uint32(current.Get(fd).Uint()) != realm {
					mismatch = true
				}
				continue
			}
			if fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.GroupKind {
				continue
			}
			if !descriptorHasRealm(fd.Message(), make(map[protoreflect.FullName]bool)) {
				continue
			}
			if fd.IsList() {
				list := current.Get(fd).List()
				for j := 0; j < list.Len() && !mismatch; j++ {
					inspect(list.Get(j).Message())
				}
			} else if fd.IsMap() {
				current.Get(fd).Map().Range(func(_ protoreflect.MapKey, item protoreflect.Value) bool { inspect(item.Message()); return !mismatch })
			} else if !current.Has(fd) {
				found, mismatch = true, true
			} else {
				inspect(current.Get(fd).Message())
			}
		}
	}
	inspect(message)
	return found && mismatch
}

func descriptorHasRealm(desc protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) bool {
	if seen[desc.FullName()] {
		return false
	}
	seen[desc.FullName()] = true
	fields := desc.Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if fd.Name() == "realm_id" {
			return true
		}
		if (fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind) && descriptorHasRealm(fd.Message(), seen) {
			return true
		}
	}
	return false
}

func loopbackPeer(ctx context.Context) bool {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return false
	}
	if p.Addr.Network() == "bufconn" {
		return true
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

type service struct {
	scenev1.UnimplementedSceneServiceServer
	world    *scene.World
	maxBytes int
}

func (s *service) Enter(ctx context.Context, req *scenev1.EnterRequest) (*scenev1.EnterResponse, error) {
	r, err := s.world.EnterContext(ctx, req, time.Now())
	if err != nil {
		return nil, worldError(err)
	}
	if err = statusFor(r.Status); err != nil {
		return nil, err
	}
	return r, nil
}
func (s *service) Move(ctx context.Context, req *scenev1.MoveRequest) (*scenev1.MoveResponse, error) {
	r, err := s.world.MoveContext(ctx, req, time.Now())
	if err != nil {
		return nil, worldError(err)
	}
	if err = statusFor(r.Status); err != nil {
		return nil, err
	}
	return r, nil
}

// PlaceBomb 将通过内部 Bearer 门禁的放弹请求交给 World；成员或战局不符合规则时返回对应 gRPC 状态，取消和超时沿用请求上下文。
func (s *service) PlaceBomb(ctx context.Context, req *scenev1.PlaceBombRequest) (*scenev1.PlaceBombResponse, error) {
	r, err := s.world.PlaceBombContext(ctx, req, time.Now())
	if err != nil {
		return nil, worldError(err)
	}
	if err = statusFor(r.Status); err != nil {
		return nil, err
	}
	return r, nil
}
func (s *service) Heartbeat(ctx context.Context, req *scenev1.HeartbeatRequest) (*scenev1.HeartbeatResponse, error) {
	r, err := s.world.HeartbeatContext(ctx, req, time.Now())
	if err != nil {
		return nil, worldError(err)
	}
	if err = statusFor(r.Status); err != nil {
		return nil, err
	}
	return r, nil
}
func (s *service) Leave(ctx context.Context, req *scenev1.LeaveRequest) (*scenev1.LeaveResponse, error) {
	r, err := s.world.LeaveContext(ctx, req, time.Now())
	if err != nil {
		return nil, worldError(err)
	}
	if err = statusFor(r.Status); err != nil {
		return nil, err
	}
	return r, nil
}
func (s *service) Snapshot(ctx context.Context, req *scenev1.SnapshotRequest) (*scenev1.SnapshotResponse, error) {
	snapshot, err := s.world.SnapshotContext(ctx, req.GetRealmId())
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, worldError(err)
		}
		return &scenev1.SnapshotResponse{Status: scenev1.Status_STATUS_UNAVAILABLE}, status.Error(codes.NotFound, "scene does not exist")
	}
	return &scenev1.SnapshotResponse{Status: scenev1.Status_STATUS_OK, Snapshot: snapshot}, nil
}
func (s *service) ViewSnapshot(ctx context.Context, req *scenev1.ViewSnapshotRequest) (*scenev1.ViewSnapshotResponse, error) {
	view, err := s.world.ViewSnapshotLimitContext(ctx, req.GetIdentity(), req.GetMembership(), s.maxBytes)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, worldError(err)
		}
		return nil, status.Error(codes.FailedPrecondition, "stale scene membership")
	}
	resp := &scenev1.ViewSnapshotResponse{Status: scenev1.Status_STATUS_OK, Identity: req.GetIdentity(), Membership: req.GetMembership(), Snapshot: view}
	return resp, nil
}
func (s *service) PollViews(ctx context.Context, req *scenev1.PollViewsRequest) (*scenev1.PollViewsResponse, error) {
	refs := make([]scene.ViewRef, 0, len(req.GetViews()))
	for _, ref := range req.GetViews() {
		if ref != nil {
			refs = append(refs, scene.ViewRef{Identity: ref.GetIdentity(), Membership: ref.GetMembership()})
		}
	}
	updates, err := s.world.PollViewsLimitContext(ctx, refs, s.maxBytes)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, worldError(err)
		}
		return nil, status.Error(codes.ResourceExhausted, "scene view patch exceeds RPC message limit")
	}
	resp := &scenev1.PollViewsResponse{Status: scenev1.Status_STATUS_OK}
	for _, update := range updates {
		resp.Updates = append(resp.Updates, &scenev1.ViewUpdate{Identity: update.Identity, Membership: update.Membership, Patch: update.Patch})
	}
	return resp, nil
}
func (s *service) Health(ctx context.Context, _ *scenev1.HealthRequest) (*scenev1.HealthResponse, error) {
	stats, err := s.world.StatsContext(ctx)
	if err != nil {
		return nil, worldError(err)
	}
	return &scenev1.HealthResponse{Status: scenev1.Status_STATUS_OK, SceneCount: uint32(stats.SceneCount), MemberCount: uint32(stats.MemberCount)}, nil
}

// PendingResults 返回区服轮转的待确认战果，单批最多 256 条；没有待确认结果时返回空列表，取消或超时不修改战果状态。
func (s *service) PendingResults(ctx context.Context, req *scenev1.PendingResultsRequest) (*scenev1.PendingResultsResponse, error) {
	limit := int(req.GetLimit())
	if limit > 256 {
		limit = 256
	}
	results, err := s.world.PendingResultsContext(ctx, limit)
	if err != nil {
		return nil, worldError(err)
	}
	return &scenev1.PendingResultsResponse{Status: scenev1.Status_STATUS_OK, Results: results}, nil
}

// AckResult 仅确认 realm_id 与 battle_id 同时匹配的持久化战果，无效或过期标识返回失败；新确认前检查请求取消，若确认已提交但响应丢失，相同 battle_id 重试会幂等成功且不延长展示期。
func (s *service) AckResult(ctx context.Context, req *scenev1.AckResultRequest) (*scenev1.AckResultResponse, error) {
	if req == nil || req.GetRealmId() == 0 || req.GetBattleId() == "" {
		return &scenev1.AckResultResponse{Status: scenev1.Status_STATUS_INVALID}, status.Error(codes.InvalidArgument, "invalid result acknowledgement")
	}
	code, err := s.world.AckResultContext(ctx, req.GetRealmId(), req.GetBattleId(), time.Now())
	if err != nil {
		return nil, worldError(err)
	}
	if err = statusFor(code); err != nil {
		return nil, err
	}
	return &scenev1.AckResultResponse{Status: code}, nil
}

func worldError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	return status.Error(codes.Unavailable, "scene unavailable")
}

func statusFor(code scenev1.Status) error {
	switch code {
	case scenev1.Status_STATUS_OK:
		return nil
	case scenev1.Status_STATUS_INVALID:
		return status.Error(codes.InvalidArgument, "invalid scene request")
	case scenev1.Status_STATUS_STALE_MEMBERSHIP:
		return status.Error(codes.FailedPrecondition, "stale scene membership")
	case scenev1.Status_STATUS_CAPACITY:
		return status.Error(codes.ResourceExhausted, "scene capacity reached")
	case scenev1.Status_STATUS_UNAVAILABLE:
		return status.Error(codes.Unavailable, "scene unavailable")
	default:
		return status.Error(codes.Internal, fmt.Sprintf("unexpected scene status %s", strconv.Itoa(int(code))))
	}
}

// Client 持有并共享一条 gRPC 连接；Close 由创建者显式结束连接。
type Client struct {
	conn    *grpc.ClientConn
	rpc     scenev1.SceneServiceClient
	key     string
	timeout time.Duration
}

// NewClient 建立复用连接并禁用策略重试；每次 unary 调用沿用上层更短的 deadline。
func NewClient(opts ClientOptions) (*Client, error) {
	if !loopbackAddress(opts.Address) || len(opts.Key) < 32 {
		return nil, errors.New("scene RPC client requires address and key of at least 32 bytes")
	}
	if opts.Timeout == 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = defaultMaxBytes
	}
	if opts.Timeout < 0 || opts.MaxBytes < 1 {
		return nil, errors.New("invalid scene RPC client limits")
	}
	conn, err := grpc.NewClient(opts.Address, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDisableRetry(), grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(opts.MaxBytes), grpc.MaxCallSendMsgSize(opts.MaxBytes)))
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, rpc: scenev1.NewSceneServiceClient(conn), key: opts.Key, timeout: opts.Timeout}, nil
}

func loopbackAddress(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	p, err := strconv.Atoi(port)
	return err == nil && p > 0 && p <= 65535 && ip != nil && ip.IsLoopback()
}

// Close 释放 Client 持有的共享连接。
func (c *Client) Close() error { return c.conn.Close() }

func (c *Client) callContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(parent, c.timeout)
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+c.key), cancel
}
func checkStatus(code scenev1.Status) error { return statusFor(code) }

// Enter 调用幂等入场 RPC；重试时调用方必须复用相同的 enter_sequence。
func (c *Client) Enter(ctx context.Context, req *scenev1.EnterRequest) (*scenev1.EnterResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	// Enter 的 sequence 在 World 内幂等；等待 gRPC 重连比把短暂进程切换暴露为立即拨号失败更安全。
	r, err := c.rpc.Enter(ctx, req, grpc.WaitForReady(true))
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}

// Move 提交严格递增的场景移动输入序号。
func (c *Client) Move(ctx context.Context, req *scenev1.MoveRequest) (*scenev1.MoveResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	r, err := c.rpc.Move(ctx, req)
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}

// PlaceBomb 将经认证的成员放弹请求提交给场景 World。
func (c *Client) PlaceBomb(ctx context.Context, req *scenev1.PlaceBombRequest) (*scenev1.PlaceBombResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	r, err := c.rpc.PlaceBomb(ctx, req)
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}

// Heartbeat 续租当前场景成员。
func (c *Client) Heartbeat(ctx context.Context, req *scenev1.HeartbeatRequest) (*scenev1.HeartbeatResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	r, err := c.rpc.Heartbeat(ctx, req)
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}

// Leave 离开当前场景成员。
func (c *Client) Leave(ctx context.Context, req *scenev1.LeaveRequest) (*scenev1.LeaveResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	r, err := c.rpc.Leave(ctx, req)
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}

// Snapshot 查询已存在的区服场景快照。
func (c *Client) Snapshot(ctx context.Context, req *scenev1.SnapshotRequest) (*scenev1.SnapshotResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	r, err := c.rpc.Snapshot(ctx, req)
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}

// ViewSnapshot 请求绑定当前身份凭据的完整局部 AOI。
func (c *Client) ViewSnapshot(ctx context.Context, req *scenev1.ViewSnapshotRequest) (*scenev1.ViewSnapshotResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	r, err := c.rpc.ViewSnapshot(ctx, req)
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}

// PollViews 批量获取当前成员订阅的待发补丁；空响应表示本轮无状态变化。
func (c *Client) PollViews(ctx context.Context, req *scenev1.PollViewsRequest) (*scenev1.PollViewsResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	r, err := c.rpc.PollViews(ctx, req)
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}

// Health 读取内存场景和成员计数。
func (c *Client) Health(ctx context.Context, req *scenev1.HealthRequest) (*scenev1.HealthResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	r, err := c.rpc.Health(ctx, req)
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}

// PendingResults 查询有界批次的待确认战果；请求须经内部 Bearer 门禁。
func (c *Client) PendingResults(ctx context.Context, req *scenev1.PendingResultsRequest) (*scenev1.PendingResultsResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	r, err := c.rpc.PendingResults(ctx, req)
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}

// AckResult 确认已持久化的区服战果。
func (c *Client) AckResult(ctx context.Context, req *scenev1.AckResultRequest) (*scenev1.AckResultResponse, error) {
	ctx, cancel := c.callContext(ctx)
	defer cancel()
	r, err := c.rpc.AckResult(ctx, req)
	if err != nil {
		return nil, err
	}
	if err = checkStatus(r.GetStatus()); err != nil {
		return nil, err
	}
	return r, nil
}
