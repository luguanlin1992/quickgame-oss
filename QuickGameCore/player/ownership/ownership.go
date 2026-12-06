// Package ownership 定义玩家归属能力，token 只在服务内部流转。
package ownership

import (
	"context"
	"errors"
)

var ErrLost = errors.New("player ownership lost or lease expired")

// Key 使用区服和玩家 ID 唯一标识持久化玩家。
type Key struct {
	RealmID  uint32
	PlayerID int64
}

// Token 标识一次跨实例归属代次；调用者应将其视为不透明凭据。
type Token struct {
	NodeID string // 当前持有归属的服务实例标识。
	Epoch  int64  // 每次接管递增，用于使旧实例 token 失效。
}
type Coordinator interface {
	// ReleasePlayer 按 key 和 token 条件释放；旧 epoch 不得影响新归属，重复释放幂等。
	ReleasePlayer(context.Context, Key, Token) error
	// Claim 仅在通过认证的新登录中调用，代表授权接管。
	// 提交结果不确定时可同时返回候选 token 和错误；候选仅供条件清理，不代表登录成功。
	Claim(context.Context, Key) (Token, error)
	// Touch 在业务前提交请求级续租，避免繁忙行一直被后台 SKIP LOCKED 跳过。
	Touch(context.Context, Key, Token) error
	// Guard 用于非持久命令，持锁期间执行；不能在 callback 再开启本玩家事务。
	Guard(context.Context, Key, Token, func() ([]byte, error)) ([]byte, error)
}
