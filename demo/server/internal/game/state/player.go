// Package state 定义账号认证状态和玩家持久化工作状态。
package state

import "github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"

// RealmID 是当前单区服部署的固定区服 ID。
const RealmID = 1

// Player 在登录 handler 中持有临时认证数据；玩家命令只使用框架提供的实体会话。
type Player struct {
	Accounts *Accounts       `json:"-" db:"-"` // 仅登录入口注入账号认证服务。
	PlayerID int64           `json:"-" db:"-"` // 仅登录入口设置已验证的账号 ID。
	Entities *entity.Session `json:"-" db:"-"` // 每条玩家命令独占的实体工作副本。
}
