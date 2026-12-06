// Package playercmd 定义经可信来源验证的玩家间内部命令契约。
package playercmd

import "errors"

var (
	// ErrDisabled 表示内部命令功能当前未启用。
	ErrDisabled = errors.New("player commands disabled")
	// ErrInvalid 表示信封、来源、目标、操作 ID 或载荷不符合契约。
	ErrInvalid = errors.New("invalid player command")
	// ErrConflict 表示相同派生操作 ID 对应不同请求内容。
	ErrConflict = errors.New("player command operation conflict")
	// ErrNotFound 表示目标玩家或命令注册项不存在。
	ErrNotFound = errors.New("player command not found")
	// ErrStaleOwner 表示投递携带的玩家归属代次已过期。
	ErrStaleOwner = errors.New("player command owner is stale")
	// ErrBusy 表示队列或玩家运行时容量暂时不足。
	ErrBusy = errors.New("player command service busy")
	// ErrDraining 表示服务正在停止接纳新命令。
	ErrDraining = errors.New("player command service draining")
	// ErrUnavailable 表示依赖当前不可用且结果尚未确认。
	ErrUnavailable = errors.New("player command service unavailable")
	// ErrResultUnknown 表示操作结果无法判定，调用者应以相同原始操作 ID 重试。
	ErrResultUnknown = errors.New("player command result unknown")
	// ErrBusinessRejected 表示目标业务逻辑明确且永久地拒绝命令；handler 必须显式包装此错误。
	// 未包装该 sentinel 的未知错误会按可重试错误处理，因为其中可能包含暂时性基础设施故障。
	ErrBusinessRejected = errors.New("player command rejected by business logic")
	// ErrUnauthorized 表示内部 RPC 身份未通过认证。
	ErrUnauthorized = errors.New("player command RPC unauthorized")
)
