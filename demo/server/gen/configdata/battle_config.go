package configdata

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	AttrMaxHealth int32 = iota + 1
	AttrAttack
	AttrMoveSpeed
	AttrFireIntervalMs
	AttrPickupRange
	AttrArmor
)

const BattleProgressionID = 1

var attributeCodes = [...]string{"maxHealth", "attack", "moveSpeed", "fireIntervalMs", "pickupRange", "armor"}

func IsEquipmentSlot(slot string) bool {
	return slot == "weapon" || slot == "shield" || slot == "armor"
}

// InitialBattleAttributes 将等级属性与当前有效装备相加。超过配置表等级时沿用最后一档。
func (s *Snapshot) InitialBattleAttributes(level int32, equipped map[string]int32) map[int32]int32 {
	return s.BattleAttributesWithEquipment(level, equipped, func(string) (int32, int32) { return 1, 1 })
}

func (s *Snapshot) BattleAttributesWithEquipment(level int32, equipped map[string]int32, growth func(string) (int32, int32)) map[int32]int32 {
	tier := s.tablePlayerLevel[min(max(1, level), int32(len(s.tablePlayerLevel)))]
	stats := maps.Clone(tier.Attributes)
	for slot, id := range equipped {
		if item, ok := s.tableEquipment[id]; ok && item.Slot == slot {
			gearLevel, quality := growth(slot)
			for key, value := range EquipmentAttributes(item, gearLevel, quality) {
				stats[key] += value
			}
		}
	}
	stats[AttrFireIntervalMs] = max(1, stats[AttrFireIntervalMs])
	return stats
}

func (s *Snapshot) BattleSkills() []BattleSkill {
	out := make([]BattleSkill, 0, len(s.tableBattleSkill))
	for _, id := range slices.Sorted(maps.Keys(s.tableBattleSkill)) {
		out = append(out, cloneSnapshotValue(s.tableBattleSkill[id]))
	}
	return out
}

func (s *Snapshot) BattleMonsters() []BattleMonster {
	out := make([]BattleMonster, 0, len(s.tableBattleMonster))
	for _, id := range slices.Sorted(maps.Keys(s.tableBattleMonster)) {
		out = append(out, s.tableBattleMonster[id])
	}
	return out
}

func (s *Snapshot) BattleTalents() []BattleTalent {
	out := make([]BattleTalent, 0, len(s.tableBattleTalent))
	for _, id := range slices.Sorted(maps.Keys(s.tableBattleTalent)) {
		out = append(out, cloneSnapshotValue(s.tableBattleTalent[id]))
	}
	return out
}

func (s *Snapshot) validateAttributes(attrs map[int32]int32, delta bool) error {
	for id, value := range attrs {
		if _, ok := s.tableBattleAttribute[id]; !ok || value < -1000000 || value > 1000000 ||
			(value < 0 && (!delta || id != AttrFireIntervalMs)) {
			return fmt.Errorf("属性 %d 的编号或数值 %d 无效", id, value)
		}
	}
	if !delta {
		for _, id := range []int32{AttrMaxHealth, AttrAttack, AttrMoveSpeed, AttrFireIntervalMs, AttrPickupRange} {
			if attrs[id] <= 0 {
				return fmt.Errorf("基础属性 %d 必须大于 0", id)
			}
		}
	}
	return nil
}

func (s *Snapshot) validateBattleTables() error {
	codes := make(map[string]bool, len(s.tableBattleAttribute))
	for id, row := range s.tableBattleAttribute {
		code := strings.TrimSpace(row.Code)
		if id <= 0 || row.ID != id || code == "" || code != row.Code || codes[code] ||
			strings.TrimSpace(row.Name) == "" || strings.TrimSpace(row.Unit) == "" {
			return fmt.Errorf("BattleAttribute[%d]: 属性编号、代码、名称或单位无效", id)
		}
		codes[code] = true
	}
	for i, code := range attributeCodes {
		id := int32(i + 1)
		if s.tableBattleAttribute[id].Code != code {
			return fmt.Errorf("BattleAttribute[%d]: 需要内置属性 %s", id, code)
		}
	}
	talentCodes := make(map[string]bool, len(s.tableBattleTalent))
	for id, row := range s.tableBattleTalent {
		if id <= 0 || row.ID != id || strings.TrimSpace(row.Code) == "" ||
			strings.TrimSpace(row.Code) != row.Code || talentCodes[row.Code] ||
			strings.TrimSpace(row.Name) == "" || strings.TrimSpace(row.Description) == "" ||
			row.MaxRank <= 0 || row.MaxRank > 20 || len(row.Attributes) == 0 {
			return fmt.Errorf("BattleTalent[%d]: 天赋定义无效", id)
		}
		talentCodes[row.Code] = true
		if err := s.validateAttributes(row.Attributes, true); err != nil {
			return fmt.Errorf("BattleTalent[%d]: %w", id, err)
		}
	}
	if len(s.tablePlayerLevel) == 0 {
		return fmt.Errorf("PlayerLevel: 至少配置 1 级")
	}
	for level := int32(1); int(level) <= len(s.tablePlayerLevel); level++ {
		row := s.tablePlayerLevel[level]
		if row.Level != level {
			return fmt.Errorf("PlayerLevel[%d]: 等级必须从 1 连续配置", level)
		}
		if err := s.validateAttributes(row.Attributes, false); err != nil {
			return fmt.Errorf("PlayerLevel[%d]: %w", level, err)
		}
	}
	for id, row := range s.tableEquipment {
		item, ok := s.tableItem[id]
		if !ok || !item.Active || item.MaxStack != 1 || !slices.Contains(item.Tags, "equipment") ||
			row.ID != id || !IsEquipmentSlot(row.Slot) {
			return fmt.Errorf("Equipment[%d]: 必须对应启用且不可堆叠的装备道具，并指定有效部位", id)
		}
		if (row.Slot != "weapon" && row.WeaponMode != "") ||
			(row.WeaponMode != "" && row.WeaponMode != "single" && row.WeaponMode != "scatter" && row.WeaponMode != "pierce") {
			return fmt.Errorf("Equipment[%d]: 无效的主武器模式 %q", id, row.WeaponMode)
		}
		if !validWeaponParams(row) {
			return fmt.Errorf("Equipment[%d]: 主武器参数无效", id)
		}
		for _, attrs := range []map[int32]int32{row.Attributes, row.LevelAttributes, row.QualityAttributes} {
			if err := s.validateAttributes(attrs, true); err != nil {
				return fmt.Errorf("Equipment[%d]: %w", id, err)
			}
		}
	}
	for id, item := range s.tableItem {
		if _, ok := s.tableEquipment[id]; !ok && item.Active && slices.Contains(item.Tags, "equipment") {
			return fmt.Errorf("Equipment[%d]: 缺少已启用装备道具对应的配置", id)
		}
	}
	p := s.tableBattleProgression[BattleProgressionID]
	if len(s.tableBattleProgression) != 1 || p.ID != BattleProgressionID || p.InitialXp <= 0 || p.XpPerLevel < 0 {
		return fmt.Errorf("BattleProgression: 需要编号 1，初始经验需求为正，后续增量非负")
	}
	if p.CoopSkillChoiceInterval < 0 {
		return fmt.Errorf("BattleProgression: 双人合作选技能的等级间隔不能为负")
	}
	if err := s.validateAttributes(p.Attributes, true); err != nil {
		return fmt.Errorf("BattleProgression: %w", err)
	}
	if len(p.Modifiers) > 0 {
		limits := map[string][2]int32{
			"bombDamage": {0, 1000000}, "bombRadius": {1, 1000},
			"eliteHealthBps": {1, 100000}, "challengeHealthBps": {1, 100000},
			"challengeBossHealthBps": {1, 100000}, "challengeDamageBps": {0, 100000},
			"challengeBossRecoveryBps": {1, 100000}, "challengeWaveExtra": {0, 100},
		}
		for key, value := range p.Modifiers {
			if limit, ok := limits[key]; !ok || value < limit[0] || value > limit[1] {
				return fmt.Errorf("BattleProgression: 战斗修正参数 %s 无效", key)
			}
		}
	}
	hasSplitter, hasRunner := false, false
	for id, row := range s.tableBattleMonster {
		switch row.Kind {
		case "walker", "runner", "brute", "boss", "spitter", "charger", "splitter":
		default:
			return fmt.Errorf("BattleMonster[%d]: 未知怪种 %q", id, row.Kind)
		}
		boss := row.Kind == "boss"
		hasSplitter = hasSplitter || row.Kind == "splitter"
		hasRunner = hasRunner || row.Kind == "runner"
		if id <= 0 || row.ID != id || row.Health <= 0 ||
			row.Speed <= 0 || row.Radius <= 0 || row.Radius > 100 || row.Damage < 0 || row.Xp < 0 ||
			row.WindupMs <= 0 || row.RecoveryMs <= 0 || row.ChilledSpeedBps < 0 || row.ChilledSpeedBps > 10000 ||
			(boss && (row.SlamDamage < 0 || row.SlamDamagePerStage < 0 || row.SlamRadius <= 0 || row.SlamRadiusPerStage < 0)) {
			return fmt.Errorf("BattleMonster[%d]: 战斗参数无效", id)
		}
	}
	if hasSplitter && !hasRunner {
		return fmt.Errorf("BattleMonster: 裂殖体需要至少一条 runner 配置")
	}
	return s.validateBattleSkills()
}

func (s *Snapshot) validateBattleSkills() error {
	type rule struct{ category, params string }
	rules := map[string]rule{
		"shot":        {"basic", "attackBps projectileSpeed lifetimeMs"},
		"chain":       {"weapon", "damage damagePerRank falloff minDamage cooldownMs range jumpRange extraCount"},
		"frost":       {"weapon", "damage damagePerRank cooldownMs range radius radiusPerRank durationMs durationPerRankMs"},
		"orbit":       {"weapon", "damage damagePerRank cooldownMs radius hitRadius extraCount rotationMilli"},
		"aura":        {"weapon", "damagePerRank cooldownMs radius radiusPerRank"},
		"meteor":      {"weapon", "damage damagePerRank cooldownMs radius radiusPerRank delayMs"},
		"split":       {"weapon", "attackBps attackPerRankBps angleMilli"},
		"rail":        {"weapon", "damage damagePerRank cooldownMs range radius radiusPerRank"},
		"fire":        {"weapon", "damage damagePerRank cooldownMs range radius radiusPerRank durationMs tickMs"},
		"returnBlade": {"weapon", "damage damagePerRank cooldownMs range radius radiusPerRank projectileSpeed"},
		"shield":      {"defense", "cooldownMs cooldownReductionMs"},
		"power":       {"passive", ""},
		"rate":        {"passive", "fireReductionBps"},
		"speed":       {"passive", ""},
		"vitality":    {"passive", "heal"},
		"magnet":      {"passive", ""},
	}
	for id, row := range s.tableBattleSkill {
		rule, ok := rules[row.Code]
		if id <= 0 || row.ID != id || !ok || row.Category != rule.category || strings.TrimSpace(row.Name) == "" ||
			strings.TrimSpace(row.Description) == "" || row.MaxRank < 0 || row.MaxRank > 20 || (row.Code == "shot" && row.MaxRank != 1) {
			return fmt.Errorf("BattleSkill[%d]: 技能代码重复或定义无效", id)
		}
		delete(rules, row.Code)
		for _, key := range strings.Fields(rule.params) {
			if _, ok := row.Params[key]; !ok {
				return fmt.Errorf("BattleSkill[%d]: 缺少参数 %s", id, key)
			}
		}
		for key, value := range row.Params {
			optional := (key == "attackBps" && row.Category == "weapon") || (key == "damage" && row.Code == "aura")
			if (!optional && !slices.Contains(strings.Fields(rule.params), key)) || value < 0 || value > 1000000 {
				return fmt.Errorf("BattleSkill[%d]: 参数 %s 无效", id, key)
			}
		}
		p := row.Params
		if ((row.Code == "rail" || row.Code == "fire" || row.Code == "returnBlade") &&
			(p["cooldownMs"] <= 0 || p["range"] <= 0 || p["radius"] <= 0)) ||
			(row.Code == "fire" && (p["tickMs"] <= 0 || p["durationMs"] < p["tickMs"])) ||
			(row.Code == "returnBlade" && p["projectileSpeed"] <= 0) ||
			(row.Code == "shield" && p["cooldownMs"] <= p["cooldownReductionMs"]*row.MaxRank) ||
			(row.Code == "shot" && (p["projectileSpeed"] <= 0 || p["lifetimeMs"] <= 0)) ||
			p["fireReductionBps"] >= 10000 || p["extraCount"] > 20 ||
			(row.Category != "passive" && len(row.Attributes) != 0) {
			return fmt.Errorf("BattleSkill[%d]: 技能参数超出有效范围", id)
		}
		if err := s.validateAttributes(row.Attributes, true); err != nil {
			return fmt.Errorf("BattleSkill[%d]: %w", id, err)
		}
	}
	if _, missing := rules["shot"]; missing {
		return fmt.Errorf("BattleSkill: 缺少主炮 shot")
	}
	return nil
}
