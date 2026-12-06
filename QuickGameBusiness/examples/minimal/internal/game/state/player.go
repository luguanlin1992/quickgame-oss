// Package state 定义本项目玩家的进程内状态。
package state

import "github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"

// State 只在所属玩家串行范围内使用；Session 每条业务命令由实体工作单元重新提供。
type State struct {
	Score   int64
	Session *entity.Session
}
