// Package models 定义业务实体；框架根据 Go 声明生成列映射并自动保存。
package models

import (
	"fmt"
	"unicode/utf8"
)

// Profile 保存玩家资料；持久字段名独立于 Go 名称，改名时保持 json 标签稳定。
//
//entity:player table=player_profiles
type Profile struct {
	Nickname     string `json:"nickname"`
	Level        int64  `json:"level"`
	TutorialDone bool   `json:"tutorial_done"`
}

// Validate 检查资料不变量；昵称上限沿用旧模型的 UTF-8 字节数。
func (p *Profile) Validate() error {
	if len(p.Nickname) > 48 || !utf8.ValidString(p.Nickname) {
		return fmt.Errorf("invalid profile nickname")
	}
	if p.Level < 0 || p.Level > 1000 {
		return fmt.Errorf("profile level outside 0..1000")
	}
	return nil
}
