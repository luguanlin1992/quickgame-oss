package notification

import "errors"

// 可判定的在线通知结果；ResultUnknown 表示可能已入队，不能自动重试。
var (
	ErrOffline        = errors.New("player offline")
	ErrStaleOwner     = errors.New("player ownership changed")
	ErrBackpressure   = errors.New("notification queue full")
	ErrDraining       = errors.New("notification service draining")
	ErrUnavailable    = errors.New("notification route unavailable")
	ErrResultUnknown  = errors.New("notification result unknown")
	ErrInvalidMessage = errors.New("invalid notification")
	ErrUnauthorized   = errors.New("unauthorized notification")
	ErrUnsupported    = errors.New("session does not support push")
	ErrDisabled       = errors.New("notification service disabled")
	ErrInHandler      = errors.New("use notification.Defer inside handler")
	ErrEffectLimit    = errors.New("deferred notification limit exceeded")
	ErrNotReady       = errors.New("session login response not queued")
)
