package rpc

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"sync"
	"time"

	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// ServerOptions 配置命令接收器；Key 必须与共享内部 server 的 Push 配置相同。
type ServerOptions struct {
	Key                   string
	Receiver              playercmd.Receiver
	MaxBytes, MaxInFlight int
	Timeout               time.Duration
}

// Handler 验证内部凭据并有限并发调用玩家串行运行时；Drain 等待已接纳的真实回调退出。
type Handler struct {
	fw.UnimplementedPlayerCommandServiceServer
	mu         sync.Mutex // 线性化停止接纳与 WaitGroup.Add，确保 Drain 不提前完成。
	wg         sync.WaitGroup
	done       chan struct{}
	receiver   playercmd.Receiver
	opts       ServerOptions
	keyHash    [32]byte
	slots      chan struct{}
	stopped    bool
	registered bool
}

// NewHandler 校验内部命令服务配置；Key 应与共享内部 server 的 Push 凭据一致。
func NewHandler(opts ServerOptions) (*Handler, error) {
	if opts.Receiver == nil || len(opts.Key) < 32 || opts.MaxBytes <= 0 || opts.MaxInFlight <= 0 || opts.Timeout <= 0 {
		return nil, errors.New("invalid player command RPC options")
	}
	return &Handler{receiver: opts.Receiver, opts: opts, keyHash: sha256.Sum256([]byte("Bearer " + opts.Key)), slots: make(chan struct{}, opts.MaxInFlight), done: make(chan struct{})}, nil
}

// Register 将服务注册到既有 gRPC server；Handler 关闭接纳后不能再注册。
func (h *Handler) Register(server *grpc.Server) error {
	if h == nil || server == nil {
		return errors.New("nil player command RPC handler or server")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopped || h.registered {
		return errors.New("player command RPC handler is stopped or registered")
	}
	fw.RegisterPlayerCommandServiceServer(server, h)
	h.registered = true
	return nil
}

// Register 在既有 gRPC server 注册短生命周期命令服务；需要停机排空时应持有 NewHandler 返回值。
func Register(server *grpc.Server, opts ServerOptions) error {
	h, err := NewHandler(opts)
	if err != nil {
		return err
	}
	return h.Register(server)
}

// StopAdmission 原子停止接纳新执行；已有回调继续运行到实际返回。
func (h *Handler) StopAdmission() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if !h.stopped {
		h.stopped = true
		go func() { h.wg.Wait(); close(h.done) }()
	}
	h.mu.Unlock()
}

// Drain 停止接纳并等待所有已接纳的 Receiver 调用实际退出；超时后可再次调用继续等待。
func (h *Handler) Drain(ctx context.Context) error {
	if h == nil || ctx == nil {
		return errors.New("nil player command RPC handler or drain context")
	}
	h.StopAdmission()
	select {
	case <-h.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Handler) Execute(ctx context.Context, req *fw.PlayerCommandRequest) (reply *fw.PlayerCommandResponse, err error) {
	defer func() {
		if recover() != nil {
			reply = commandReply(playercmd.ErrResultUnknown)
			err = nil
		}
	}()
	md, _ := metadata.FromIncomingContext(ctx)
	if !h.authorized(md.Get("authorization")) {
		return nil, status.Error(codes.Unauthenticated, "unauthorized")
	}
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return commandReply(playercmd.ErrBusy), nil
	}
	select {
	case h.slots <- struct{}{}:
		h.wg.Add(1)
		h.mu.Unlock()
		defer func() { <-h.slots; h.wg.Done() }()
	default:
		h.mu.Unlock()
		return commandReply(playercmd.ErrBusy), nil
	}
	if req == nil || proto.Size(req) > h.opts.MaxBytes || req.Version != playercmd.Version {
		return commandReply(playercmd.ErrInvalid), nil
	}
	delivery := playercmd.Delivery{
		Message: playercmd.Message{
			Version: req.Version,
			Source:  ownership.Key{RealmID: req.SourceRealmId, PlayerID: req.SourcePlayerId},
			Target:  ownership.Key{RealmID: req.TargetRealmId, PlayerID: req.TargetPlayerId},
			Command: req.Command, OperationID: req.OperationId,
			CreatedAt: time.Unix(0, req.CreatedAtUnixNano).UTC(), Body: append([]byte(nil), req.Body...),
		},
		Owner: ownership.Token{NodeID: req.OwnerNodeId, Epoch: req.OwnerEpoch},
	}
	if err := playercmd.ValidateMessage(delivery.Message, h.opts.MaxBytes); err != nil || !validNodeID(delivery.Owner.NodeID) || delivery.Owner.Epoch <= 0 {
		return commandReply(playercmd.ErrInvalid), nil
	}
	ctx, cancel := context.WithTimeout(ctx, h.opts.Timeout)
	defer cancel()
	if ctx.Err() != nil {
		return commandReply(playercmd.ErrUnavailable), nil
	}
	return commandReply(h.receiver.ExecuteInternal(ctx, delivery)), nil
}

func (h *Handler) authorized(values []string) bool {
	if len(values) != 1 {
		return false
	}
	got := sha256.Sum256([]byte(values[0]))
	return subtle.ConstantTimeCompare(got[:], h.keyHash[:]) == 1
}

func commandReply(err error) *fw.PlayerCommandResponse {
	return &fw.PlayerCommandResponse{Version: playercmd.Version, Status: statusForError(err)}
}
