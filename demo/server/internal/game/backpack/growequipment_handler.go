package backpack

import (
	"context"
	"fmt"
	"maps"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"

	"pj0.local/server/gen/configdata"
	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/models"
)

// GrowEquipment 在同一个玩家写事务中扣材料并保存强化或合成结果。
func GrowEquipment(ctx context.Context, p *state.Player, req *api.GrowEquipmentRequest) (*api.GrowEquipmentResponse, error) {
	snapshot, stored, err := loadBackpack(ctx, p)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return &api.GrowEquipmentResponse{Result: api.BackpackResult_BACKPACK_RESULT_ROLE_REQUIRED}, nil
	}
	equipment, err := entity.Get[models.Equipment](p.Entities)
	if err != nil {
		return nil, err
	}
	bag := initializedBackpack(snapshot, *stored)
	result := growEquipment(snapshot, &bag, equipment, req)
	if result == api.BackpackResult_BACKPACK_RESULT_OK {
		*stored = bag
	}
	return &api.GrowEquipmentResponse{Result: result, Backpack: describeBackpack(snapshot, bag, nextExpansion(snapshot, bag)),
		Equipment: describeEquipment(snapshot, bag, equipment)}, nil
}

func growEquipment(snapshot *configdata.Snapshot, bag *models.Backpack, equipment *models.Equipment, req *api.GrowEquipmentRequest) api.BackpackResult {
	var stack models.BackpackStack
	var bagSlot int32
	var wornSlot string
	switch target := req.GetTarget().(type) {
	case *api.GrowEquipmentRequest_Source:
		bagSlot = target.Source.GetSlot()
		if bagSlot < 1 || bagSlot > bag.Capacity {
			return api.BackpackResult_BACKPACK_RESULT_INVALID_SLOT
		}
		stack = bag.Slots[slotKey(bagSlot)]
		if !matchesSlot(stack, target.Source) {
			return api.BackpackResult_BACKPACK_RESULT_SLOT_CHANGED
		}
	case *api.GrowEquipmentRequest_Equipped:
		wornSlot = target.Equipped.GetEquipmentSlot()
		stack = models.BackpackStack{ItemID: equipment.Slots[wornSlot], Quantity: 1, Growth: equipment.Growth[wornSlot]}
		if stack.ItemID == 0 || stack.ItemID != target.Equipped.GetItemId() || !matchesGrowth(stack.Growth, target.Equipped.GetGrowth()) {
			return api.BackpackResult_BACKPACK_RESULT_EQUIPMENT_CHANGED
		}
	default:
		return api.BackpackResult_BACKPACK_RESULT_INVALID_GROWTH
	}

	row, ok := snapshot.LookupEquipment(stack.ItemID)
	if !ok || stack.Quantity != 1 || (bagSlot == 0 && row.Slot != wornSlot) {
		return api.BackpackResult_BACKPACK_RESULT_NOT_EQUIPMENT
	}
	growth := stack.Growth.Normalized()
	working := *bag
	working.Slots = maps.Clone(bag.Slots)
	switch req.GetAction() {
	case api.EquipmentGrowthAction_EQUIPMENT_GROWTH_ACTION_UPGRADE:
		if growth.Level >= configdata.EquipmentLevelCap(growth.Quality) {
			return api.BackpackResult_BACKPACK_RESULT_MAX_LEVEL
		}
		if !consumeItems(&working, upgradeCosts(growth.Level)) {
			return api.BackpackResult_BACKPACK_RESULT_INSUFFICIENT_ITEMS
		}
		growth.Level++
	case api.EquipmentGrowthAction_EQUIPMENT_GROWTH_ACTION_MERGE:
		if growth.Quality >= configdata.MaxEquipmentQuality {
			return api.BackpackResult_BACKPACK_RESULT_MAX_QUALITY
		}
		copies := mergeCopies(*bag, stack.ItemID, bagSlot)
		if len(copies) < configdata.EquipmentMergeCopies {
			return api.BackpackResult_BACKPACK_RESULT_INSUFFICIENT_ITEMS
		}
		for _, key := range copies[:configdata.EquipmentMergeCopies] {
			delete(working.Slots, key)
		}
		growth.Quality++
	default:
		return api.BackpackResult_BACKPACK_RESULT_INVALID_GROWTH
	}
	if bagSlot != 0 {
		stack.Growth = growth
		working.Slots[slotKey(bagSlot)] = stack
	} else {
		equipment.Growth = maps.Clone(equipment.Growth)
		if equipment.Growth == nil {
			equipment.Growth = make(map[string]models.EquipmentProgress)
		}
		equipment.Growth[wornSlot] = growth
	}
	*bag = working
	return api.BackpackResult_BACKPACK_RESULT_OK
}

func matchesGrowth(progress models.EquipmentProgress, expected *api.EquipmentGrowth) bool {
	// 老客户端未提供字段，只能操作未成长的装备。
	return progress.Normalized().Level == max(1, expected.GetLevel()) &&
		progress.Normalized().Quality == max(1, expected.GetQuality())
}

func mergeCopies(bag models.Backpack, itemID, exclude int32) []string {
	var keys []string
	for slot := int32(1); slot <= bag.Capacity; slot++ {
		key := slotKey(slot)
		stack := bag.Slots[key]
		if slot != exclude && stack.ItemID == itemID && isMergeMaterial(stack) {
			keys = append(keys, key)
		}
	}
	return keys
}

func isMergeMaterial(stack models.BackpackStack) bool {
	growth := stack.Growth.Normalized()
	return stack.Quantity == 1 && growth.Level == 1 && growth.Quality == 1
}

func countMergeMaterials(bag models.Backpack) map[int32]int32 {
	counts := make(map[int32]int32)
	for _, stack := range bag.Slots {
		if isMergeMaterial(stack) {
			counts[stack.ItemID]++
		}
	}
	return counts
}

func upgradeCosts(level int32) map[int32]int32 {
	return map[int32]int32{configdata.EquipmentGoldID: level * 10, configdata.EquipmentPartID: 1}
}

// 旧配置删除后仍回传身份快照，允许客户端移动或卸下这件装备。
func describeUnavailableGrowth(progress models.EquipmentProgress) *api.EquipmentGrowth {
	if progress == (models.EquipmentProgress{}) {
		return nil
	}
	progress = progress.Normalized()
	return &api.EquipmentGrowth{Level: progress.Level, Quality: progress.Quality}
}

func describeGrowth(snapshot *configdata.Snapshot, row configdata.Equipment, mergeAvailable int32, progress models.EquipmentProgress) *api.EquipmentGrowth {
	progress = progress.Normalized()
	out := &api.EquipmentGrowth{
		Level: progress.Level, Quality: progress.Quality, LevelCap: configdata.EquipmentLevelCap(progress.Quality),
		Attributes: describeAttributes(snapshot, configdata.EquipmentAttributes(row, progress.Level, progress.Quality)),
	}
	if progress.Level < out.LevelCap {
		out.UpgradeCosts = upgradeCosts(progress.Level)
	}
	if progress.Quality < configdata.MaxEquipmentQuality {
		out.MergeRequired = configdata.EquipmentMergeCopies
		out.MergeAvailable = mergeAvailable
	}
	attack := configdata.EquipmentWeaponAttack(row, progress.Quality)
	switch row.WeaponMode {
	case "scatter":
		out.Trait = fmt.Sprintf("近程扇射 · 每轮 %d 枚弹丸", attack.ProjectileCount)
	case "pierce":
		out.Trait = fmt.Sprintf("优先打击成列目标 · 每发最多贯穿 %d 个敌人", attack.HitLimit)
	case "single":
		out.Trait = "快速单发 · 优先瞄准最近敌人"
	default:
		if row.Slot == "shield" {
			out.Trait = "护甲减伤 · 强化提高护甲"
		} else if row.Slot == "armor" {
			out.Trait = "生存防护 · 强化提高生命上限"
		}
	}
	return out
}
