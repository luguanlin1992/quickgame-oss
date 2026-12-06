package notification

import (
	"context"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/protobuf/proto"
	"sync"
)

// Effect 是成功业务结束后尝试投递的独立消息，不提供持久化交付承诺。
type Effect struct {
	Key     ownership.Key
	Message Message
}

// Scope 属于一条业务命令；Seal 与 Defer 互斥，禁止 handler 返回后继续追加。
type Scope struct {
	mu                           sync.Mutex
	registry                     *Registry
	maxMessages, maxBytes, bytes int
	sealed                       bool
	effects                      []Effect // 编码副本，封存后转交结果；失败封存释放引用。
}

// NewScope 为业务 context 增加发送边界和有界通知收集器。
func NewScope(ctx context.Context, r *Registry, maxMessages, maxBytes int) (context.Context, *Scope) {
	s := &Scope{registry: r, maxMessages: maxMessages, maxBytes: maxBytes}
	return context.WithValue(ctx, scopeKey{}, s), s
}

// Defer 只记录通知意图；必须在框架 handler 的 context 内使用，不执行 I/O。
func Defer(ctx context.Context, key ownership.Key, command uint32, p proto.Message) error {
	s, ok := ctx.Value(scopeKey{}).(*Scope)
	if !ok {
		return ErrInHandler
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sealed {
		return ErrInHandler
	}
	if s.registry == nil {
		return ErrDisabled
	}
	if key.RealmID == 0 || key.PlayerID == 0 {
		return ErrInvalidMessage
	}
	if len(s.effects) >= s.maxMessages {
		return ErrEffectLimit
	}
	m, err := s.registry.Encode(command, p)
	if err != nil {
		return err
	}
	// 将固定元数据也计入，空正文无法绕过条数/字节预算。
	cost := len(m.Body) + 32
	if cost > s.maxBytes-s.bytes {
		return ErrEffectLimit
	}
	s.bytes += cost
	s.effects = append(s.effects, Effect{Key: key, Message: m})
	return nil
}

// Seal 只能转交一次；success=false 或再次调用都不返回通知。
func (s *Scope) Seal(success bool) []Effect {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sealed {
		return nil
	}
	s.sealed = true
	effects := s.effects
	s.effects = nil
	if success {
		return effects
	}
	return nil
}

type playerKey struct{}

// WithPlayer 仅供可信框架装配，将已认证的玩家身份放入业务上下文。
func WithPlayer(ctx context.Context, key ownership.Key) context.Context {
	return context.WithValue(ctx, playerKey{}, key)
}

// Player 返回框架确认的调用玩家，不读取客户端请求中自报的身份。
func Player(ctx context.Context) (ownership.Key, bool) {
	key, ok := ctx.Value(playerKey{}).(ownership.Key)
	return key, ok
}
