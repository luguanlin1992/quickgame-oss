package player

import (
	"context"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
)

// RequestIdentity 是已通过会话校验的客户端请求身份快照；handler 只能读取，不能借请求体改写。
type RequestIdentity struct {
	Key        ownership.Key
	Owner      ownership.Token
	SessionID  uint64
	Generation uint64
}

type requestIdentityContextKey struct{}

// IdentityFromContext 返回当前客户端请求的可信身份值拷贝；内部命令上下文没有此身份。
func IdentityFromContext(ctx context.Context) (RequestIdentity, bool) {
	if ctx == nil {
		return RequestIdentity{}, false
	}
	identity, ok := ctx.Value(requestIdentityContextKey{}).(RequestIdentity)
	return identity, ok
}

// withRequestIdentity 只在 actor 已校验会话 ID 与 generation 后调用，并保留父上下文的取消语义。
func withRequestIdentity(ctx context.Context, identity RequestIdentity) context.Context {
	return context.WithValue(ctx, requestIdentityContextKey{}, identity)
}

// withoutRequestIdentity 供内部命令边界剥离调用方可能携带的客户端身份，同时透传取消和其他上下文值。
func withoutRequestIdentity(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	return requestIdentityFilteredContext{Context: ctx}
}

type requestIdentityFilteredContext struct{ context.Context }

func (ctx requestIdentityFilteredContext) Value(key any) any {
	if _, ok := key.(requestIdentityContextKey); ok {
		return nil
	}
	return ctx.Context.Value(key)
}
