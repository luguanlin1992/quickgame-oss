// Package gm 注册并分发本地调试用的玩家写命令。
package gm

import (
	"context"
	"errors"
	"fmt"
	"strings"

	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
)

// Handler 在当前玩家的同步写事务中执行，由所属模块校验参数和业务规则。
type Handler func(context.Context, *state.Player, string) error

// Rejection 是可公开的业务拒绝原因。返回前须保证玩家数据未被修改。
type Rejection string

func (r Rejection) Error() string { return string(r) }

// ErrInvalidArgument 表示动作参数格式或取值有误。
var ErrInvalidArgument = errors.New("GM 命令参数无效")

// Registry 收集各模块的 GM 动作。只在启动时注册，服务运行期间只读。
type Registry struct {
	actions map[string]Handler
}

// Register 用带模块前缀的名字注册动作，重复注册会导致启动失败。
func (r *Registry) Register(action string, handler Handler) error {
	module, name, ok := strings.Cut(action, ".")
	if !ok || module == "" || name == "" || handler == nil {
		return fmt.Errorf("无效的 GM 动作注册 %q", action)
	}
	if _, exists := r.actions[action]; exists {
		return fmt.Errorf("重复的 GM 动作 %q", action)
	}
	if r.actions == nil {
		r.actions = make(map[string]Handler)
	}
	r.actions[action] = handler
	return nil
}

type registryKey struct{}

// WithRegistry 由应用启动时装配的玩家上下文钩子调用。
func WithRegistry(ctx context.Context, r *Registry) context.Context {
	return context.WithValue(ctx, registryKey{}, r)
}

// GMExecute 只分发到当前应用实例已启用的动作。玩家身份及幂等由框架校验。
func GMExecute(ctx context.Context, p *state.Player, req *api.GMExecuteRequest) (*api.GMExecuteResponse, error) {
	r, _ := ctx.Value(registryKey{}).(*Registry)
	if r == nil {
		return &api.GMExecuteResponse{Result: api.GMResult_GM_RESULT_DISABLED}, nil
	}
	handler := r.actions[req.GetAction()]
	if handler == nil {
		return &api.GMExecuteResponse{Result: api.GMResult_GM_RESULT_UNKNOWN_ACTION}, nil
	}
	err := handler(ctx, p, req.GetParams())
	if err == nil {
		return &api.GMExecuteResponse{Result: api.GMResult_GM_RESULT_OK}, nil
	}
	if errors.Is(err, ErrInvalidArgument) {
		return &api.GMExecuteResponse{Result: api.GMResult_GM_RESULT_INVALID_ARGUMENT}, nil
	}
	var rejection Rejection
	if errors.As(err, &rejection) {
		return &api.GMExecuteResponse{Result: api.GMResult_GM_RESULT_REJECTED, Message: rejection.Error()}, nil
	}
	return nil, err
}
