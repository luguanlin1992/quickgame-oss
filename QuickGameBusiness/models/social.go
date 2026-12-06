// Package models 定义业务实体；框架根据 Go 声明生成列映射并自动保存。
package models

// Social 保存玩家可查询的社交计数。
//
//entity:player table=player_social
type Social struct {
	Likes int64 `json:"likes"`
}
