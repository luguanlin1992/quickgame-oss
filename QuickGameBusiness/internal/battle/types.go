// Package battle 定义战斗结算及排行榜在应用边界间传递的值类型。
package battle

import "time"

// PlayerResult 保存单局参战者的最终状态；离场者即使 HP 大于零也不算存活。
type PlayerResult struct {
	PlayerID int64
	HP       int32
	Alive    bool
	Left     bool // 是否在本局结束前主动离场或失去场景成员资格。
}

// Result 是已由权威场景判定、等待持久化的完整战斗结果。
type Result struct {
	RealmID       uint32
	BattleID      string
	ConfigVersion string
	StartedAt     time.Time
	EndedAt       time.Time
	WinnerID      int64 // 0 表示平局；流局不应提交结果。
	Players       []PlayerResult
}

// WinEntry 是排行榜中的玩家胜场汇总。
type WinEntry struct {
	PlayerID int64
	Wins     int64
}
