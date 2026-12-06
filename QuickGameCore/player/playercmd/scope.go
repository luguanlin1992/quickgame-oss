package playercmd

import (
	"context"
	"sync"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"google.golang.org/protobuf/proto"
)

type scopeContextKey struct{}
type sourceContextKey struct{}

// Scope 收集单个客户端 handler 请求产生的内部命令，并在 handler 结束时封存。
// 锁保护添加与封存的竞态；封存后所有追加都会被拒绝。
type Scope struct {
	mu           sync.Mutex
	source       ownership.Key
	maxBodyBytes int
	sealed       bool
	message      *Message
}

// NewScope 为框架创建一次性命令收集器，并返回只对该 handler 生效的 context。
func NewScope(ctx context.Context, source ownership.Key, maxBodyBytes int) (context.Context, *Scope) {
	if ctx == nil {
		ctx = context.Background()
	}
	scope := &Scope{source: source, maxBodyBytes: maxBodyBytes}
	ctx = WithSource(ctx, source)
	return context.WithValue(ctx, scopeContextKey{}, scope), scope
}

// WithSource 将认证边界确认的玩家身份放入 context；仅框架应在认证后调用。
func WithSource(ctx context.Context, source ownership.Key) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sourceContextKey{}, source)
}

// Seal 一次性结束收集；仅 handler 成功时交出命令，失败时丢弃所有已收集效果。
func (s *Scope) Seal(success bool) []Message {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sealed {
		return nil
	}
	s.sealed = true
	if !success || s.message == nil {
		s.message = nil
		return nil
	}
	message := *s.message
	message.Body = append([]byte(nil), s.message.Body...)
	s.message = nil
	return []Message{message}
}

// Source 返回由认证边界注入的可信玩家身份；身份可单独存在而不授予提交能力。
func Source(ctx context.Context) (ownership.Key, bool) {
	if ctx == nil {
		return ownership.Key{}, false
	}
	source, ok := ctx.Value(sourceContextKey{}).(ownership.Key)
	if !ok || !validKey(source) {
		return ownership.Key{}, false
	}
	return source, true
}

// DeferSubmit 将 protobuf 编码后收集到当前 handler 的一次性 scope，等待所属玩家 actor 释放后统一入队。
//
// 调用前提：ctx 必须来自 NewScope 返回的 context，且只在同一 handler 的同步调用链内使用。
// 本函数不产生任何 I/O，既不投递也不落库，真正的投递由调用方在 actor 释放之后完成；
// 这样 handler 返回错误并 Seal(false) 时消息会被整体丢弃，不会出现"业务失败但命令已发出"。
// 每个请求最多收集一条，重复调用返回 ErrInvalid。
//
// target 决定命令最终投递到哪个玩家的串行队列，可与当前玩家不同，用于跨玩家写入。
// command 必须落在内部保留区间 InternalCommandMin..InternalCommandMax，客户端协议号一律拒绝。
// operationID 是客户端提供的幂等键，与来源、目标、命令号共同派生存储键，重试时必须保持一致。
// 返回 ErrInvalid 表示上下文或参数不满足提交条件；该结论与 operationID 无关，调用方不得换用新 ID 重试。
func DeferSubmit(ctx context.Context, target ownership.Key, command uint32, operationID string, body proto.Message) error {
	if ctx == nil {
		return ErrInvalid
	}
	// scope 与 source 必须同时由框架注入，且可信身份必须与创建 scope 时的身份一致：
	// 仅带 WithSource 而没有 scope 的 context 不授予提交能力，来源因此无法由调用方自报。
	scope, ok := ctx.Value(scopeContextKey{}).(*Scope)
	source, sourceOK := Source(ctx)
	if !ok || scope == nil || !sourceOK || source != scope.source || !validKey(scope.source) || !validKey(target) || command < InternalCommandMin || command > InternalCommandMax || !validOperationID(operationID) || nilProto(body) {
		return ErrInvalid
	}
	// 先用 Deterministic 编码再整体深拷贝：调用方此后修改 body 不会影响已收集的消息，
	// 且同一内容总是得到相同字节，执行侧的内容摘要才稳定可比。
	encoded, err := (proto.MarshalOptions{Deterministic: true}).Marshal(body)
	if err != nil {
		return ErrInvalid
	}
	if scope.maxBodyBytes <= 0 || len(encoded) > scope.maxBodyBytes {
		return ErrInvalid
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.sealed || scope.message != nil {
		return ErrInvalid
	}
	scope.message = &Message{
		Version: Version,
		// Source 取 scope 创建时记录的身份而非入参，保证信封来源就是已认证的当前玩家。
		Source:      scope.source,
		Target:      target,
		Command:     command,
		OperationID: operationID,
		// CreatedAt 只是服务端接收时间，不参与幂等键派生，因此重试携带新的时间戳不会改变操作身份。
		CreatedAt: time.Now().UTC(),
		Body:      append([]byte(nil), encoded...),
	}
	return nil
}

func validOperationID(id string) bool {
	return id != "" && len(id) <= 128 && persistence.ValidOperationID(id)
}
