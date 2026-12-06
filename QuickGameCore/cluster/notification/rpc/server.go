package rpc

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"sync"
	"time"

	n "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/tap"
	"google.golang.org/protobuf/proto"
)

// ServerOptions 的 Key 为独立内部密钥，不能复用玩家票据密钥。
type ServerOptions struct {
	Key                   string
	MaxBytes, MaxInFlight int
	Timeout               time.Duration
}

// Handler 验证身份后以有限并发调用 Receiver；排空等待回调实际退出。
type Handler struct {
	fw.UnimplementedPushServiceServer
	mu       sync.Mutex // 串行化停止接纳和 wg.Add，确保 Drain 不提前完成。
	wg       sync.WaitGroup
	done     chan struct{}
	receiver n.Receiver
	opts     ServerOptions
	keyHash  [32]byte
	slots    chan struct{}
	stopped  bool
}

// NewHandler 构造服务实现；消息预算包括内部 Protobuf 元数据。
func NewHandler(receiver n.Receiver, o ServerOptions) (*Handler, error) {
	if receiver == nil || len(o.Key) < 32 || o.MaxBytes <= 0 || o.MaxInFlight <= 0 || o.Timeout <= 0 {
		return nil, errors.New("invalid internal RPC options")
	}
	return &Handler{receiver: receiver, opts: o, keyHash: sha256.Sum256([]byte("Bearer " + o.Key)), done: make(chan struct{}), slots: make(chan struct{}, o.MaxInFlight)}, nil
}

// NewServer 注册唯一推送服务并限制消息/头部大小；tlsConfig 为 nil 时仅应监听本机回环。
// 服务监听及 Stop/GracefulStop 由调用方拥有，关闭数据库前还必须等待 Handler.Drain。
func (h *Handler) NewServer(tlsConfig *tls.Config) *grpc.Server {
	server, _ := h.NewServerWithMethods(tlsConfig)
	return server
}

// NewServerWithMethods 在创建 server 时冻结额外允许的方法；未列入清单的方法仍在正文读取前拒绝。
// PushService.Deliver 始终允许，扩展只接受标准的 /package.Service/Method 全名。
func (h *Handler) NewServerWithMethods(tlsConfig *tls.Config, methods ...string) (*grpc.Server, error) {
	allowed := map[string]struct{}{fw.PushService_Deliver_FullMethodName: {}}
	for _, method := range methods {
		if !validFullMethodName(method) || method == fw.PushService_Deliver_FullMethodName {
			return nil, errors.New("invalid internal RPC method allowlist")
		}
		if _, exists := allowed[method]; exists {
			return nil, errors.New("duplicate internal RPC method allowlist entry")
		}
		allowed[method] = struct{}{}
	}
	options := []grpc.ServerOption{grpc.MaxRecvMsgSize(h.opts.MaxBytes), grpc.MaxSendMsgSize(1024), grpc.MaxHeaderListSize(8192), grpc.ConnectionTimeout(h.opts.Timeout), grpc.MaxConcurrentStreams(uint32(h.opts.MaxInFlight)), grpc.InTapHandle(h.beforeReadMethods(allowed))}
	if tlsConfig != nil {
		options = append(options, grpc.Creds(credentials.NewTLS(tlsConfig.Clone())))
	}
	server := grpc.NewServer(options...)
	fw.RegisterPushServiceServer(server, h)
	return server, nil
}

func validFullMethodName(method string) bool {
	if len(method) < 5 || method[0] != '/' {
		return false
	}
	separator := -1
	for i := 1; i < len(method); i++ {
		if method[i] == '/' {
			if separator != -1 || i == 1 || i == len(method)-1 {
				return false
			}
			separator = i
		}
	}
	return separator > 1 && separator < len(method)-1
}

// beforeReadMethods 在正文解码前认证、拒绝未列入清单的方法并设置读取/执行预算。
// tap 在连接 I/O goroutine 执行，只做本地计算；父 context 由 gRPC 在 stream 结束时取消，届时回收计时器。
// InTapHandle 是 grpc-go 的实验 API，升级依赖时必须运行半包读取测试。
func (h *Handler) beforeReadMethods(allowed map[string]struct{}) func(context.Context, *tap.Info) (context.Context, error) {
	return func(ctx context.Context, info *tap.Info) (context.Context, error) {
		if !h.authorized(info.Header.Get("authorization")) {
			return ctx, status.Error(codes.Unauthenticated, "unauthorized")
		}
		if _, ok := allowed[info.FullMethodName]; !ok {
			return ctx, status.Error(codes.Unimplemented, "unknown method")
		}
		bounded, cancel := context.WithTimeout(ctx, h.opts.Timeout)
		context.AfterFunc(ctx, cancel)
		return bounded, nil
	}
}

func (h *Handler) authorized(keys []string) bool {
	if len(keys) != 1 {
		return false
	}
	got := sha256.Sum256([]byte(keys[0]))
	return subtle.ConstantTimeCompare(got[:], h.keyHash[:]) == 1
}

// StopAdmission 拒绝新投递，不取消已接纳的回调。
func (h *Handler) StopAdmission() {
	h.mu.Lock()
	if !h.stopped {
		h.stopped = true
		go func() { h.wg.Wait(); close(h.done) }()
	}
	h.mu.Unlock()
}

// Drain 等待 Receiver 实际返回；RPC 取消或连接关闭不代表回调已释放数据库依赖。
func (h *Handler) Drain(ctx context.Context) error {
	h.StopAdmission()
	select {
	case <-h.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Deliver 仅认证失败使用 gRPC 状态；可确认的投递结果放入业务响应。
// panic 可能发生在入队之后，必须报告结果未知，不能引导发送端重复投递。
func (h *Handler) Deliver(ctx context.Context, req *fw.PushDeliveryRequest) (reply *fw.PushDeliveryResponse, err error) {
	md, _ := metadata.FromIncomingContext(ctx)
	if !h.authorized(md.Get("authorization")) {
		return nil, status.Error(codes.Unauthenticated, "unauthorized")
	}
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return deliveryReply(n.ErrDraining), nil
	}
	select {
	case h.slots <- struct{}{}:
		h.wg.Add(1)
		h.mu.Unlock()
		defer func() { <-h.slots; h.wg.Done() }()
	default:
		h.mu.Unlock()
		return deliveryReply(n.ErrBackpressure), nil
	}
	defer func() {
		if recover() != nil {
			reply = deliveryReply(n.ErrResultUnknown)
			err = nil
		}
	}()
	if req == nil || proto.Size(req) > h.opts.MaxBytes || req.Version != 1 || req.RealmId == 0 || req.PlayerId == 0 || req.NodeId == "" || len(req.NodeId) > 128 || req.Epoch <= 0 || req.Command <= 1 {
		return deliveryReply(n.ErrInvalidMessage), nil
	}
	ctx, cancel := context.WithTimeout(ctx, h.opts.Timeout)
	defer cancel()
	if ctx.Err() != nil {
		return deliveryReply(n.ErrUnavailable), nil
	}
	err = h.receiver.Accept(ctx, n.Delivery{Key: ownership.Key{RealmID: req.RealmId, PlayerID: req.PlayerId}, Owner: ownership.Token{NodeID: req.NodeId, Epoch: req.Epoch}, Message: n.Message{Command: req.Command, Body: req.Body}})
	return deliveryReply(err), nil
}
func deliveryReply(err error) *fw.PushDeliveryResponse {
	return &fw.PushDeliveryResponse{Version: 1, Status: statusFor(err)}
}
