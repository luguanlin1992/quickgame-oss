// Package persistence 定义事务和幂等边界，不依赖游戏业务或数据库驱动。
package persistence

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"regexp"
)

var (
	// ErrUnavailable 表示存储当前不可用。
	ErrUnavailable = errors.New("persistent storage unavailable")
	// ErrConflict 表示相同操作 ID 被用于不同请求内容。
	ErrConflict = errors.New("operation id reused with different request")
	// ErrResultUnknown 表示提交结果无法判定，调用者应以相同 ID 重试。
	ErrResultUnknown = errors.New("transaction outcome unknown")
	// ErrResponseTooLarge 表示成功响应超过存储允许的大小。
	ErrResponseTooLarge = errors.New("persistent response exceeds limit")
)

// Key 是持久化层使用的区服和玩家键。
type Key = ownership.Key

// Operation 描述一次读写事务及其幂等、响应和配置版本约束。
type Operation struct {
	Owner            ownership.Token // 持久化写入时验证的玩家归属代次。
	Command          uint32          // 与 operation ID 共同组成幂等记录键。
	ID               string          // 同一次业务操作重试时必须保持不变。
	Digest           [32]byte        // 用于拒绝相同 ID 携带不同请求内容。
	ReadOnly         bool            // 为 true 时执行 handler 但不保存状态或操作记录。
	MaxResponseBytes int             // 限制需要与状态一同保存的成功响应。
	ConfigVersion    string          // 记录写操作使用的配置快照版本。
}

var operationID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// ValidOperationID 检查操作 ID 是否满足幂等记录的长度和字符集限制。
func ValidOperationID(id string) bool { return operationID.MatchString(id) }

// Store 向 callback 提供独立工作状态；成功返回前持久提交状态与编码结果。
// callback 不能直接执行外部副作用，失败不保证会记录失败结果。
// 提交结果未知必须返回 ErrResultUnknown，不能声称已经回滚。
type Store[S any] interface {
	Execute(context.Context, Key, Operation, func(*S) ([]byte, error)) ([]byte, error)
}
