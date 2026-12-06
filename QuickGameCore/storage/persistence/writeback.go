package persistence

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
)

// Durability 区分成功响应代表内存提交还是可靠持久化；零值保持旧契约。
type Durability uint8

const (
	// Durable 在状态和幂等响应持久提交后才允许返回成功。
	Durable Durability = iota
	// Deferred 只承诺内存提交，异常退出或强制接管可能丢失尚未保存的成功操作。
	Deferred
)

// ErrWritebackUnsupported 表示存储未实现延迟保存，禁止静默改变提交语义。
var ErrWritebackUnsupported = errors.New("store does not support deferred writes")

// ErrCapacity 表示玩家缓存或待保存记录超过限额，本次修改未发布。
var ErrCapacity = errors.New("player persistence cache capacity exceeded")

// WritebackStore 维护跨请求状态；Execute 仍然等价于 Durable。
// Flush 与玩家命令串行调用；提交未知时必须先确认结果再继续操作。
// Evict 只允许删除已保存状态；旧 token 不得删除新归属缓存。
type WritebackStore[S any] interface {
	Store[S]
	ExecuteWithPolicy(context.Context, Key, Operation, Durability, func(*S) ([]byte, error)) ([]byte, error)
	Flush(context.Context, Key, ownership.Token) error
	Evict(Key, ownership.Token) error
}
