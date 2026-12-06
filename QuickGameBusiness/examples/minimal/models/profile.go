// Package models 定义最小游戏项目的玩家实体。
package models

// Profile 保存可写入数据库的玩家资料。
//
//entity:player table=player_profiles
type Profile struct {
	Nickname string `json:"nickname"`
}
