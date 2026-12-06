package ownership

import (
	"context"
	"errors"
	"fmt"
)

var (
	// ErrOccupied 表示玩家仍有有效归属；详情可通过 OccupiedError 读取。
	ErrOccupied = errors.New("player is owned by another active lease")
	// ErrPlayerNotFound 表示离线激活目标不存在；获取空闲归属不得创建玩家。
	ErrPlayerNotFound = errors.New("player not found")
)

// OccupiedError 携带行锁检查时观察到的有效归属 token。
type OccupiedError struct {
	Token Token
}

func (e *OccupiedError) Error() string {
	return fmt.Sprintf("%v: node=%s epoch=%d", ErrOccupied, e.Token.NodeID, e.Token.Epoch)
}

// Unwrap 使占用错误可用 errors.Is 与 ErrOccupied 匹配。
func (e *OccupiedError) Unwrap() error { return ErrOccupied }

// IdleAcquirer 仅为已存在且当前无有效归属的玩家获取一个新归属代次。
type IdleAcquirer interface {
	// TryAcquireIdle 在权威存储中原子获取空闲玩家；提交结果未知时返回的 token 仅用于条件清理。
	TryAcquireIdle(context.Context, Key) (Token, error)
}
