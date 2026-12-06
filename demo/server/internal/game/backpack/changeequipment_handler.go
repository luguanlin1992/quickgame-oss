package backpack

import (
	"context"
	"maps"
	"slices"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"

	"pj0.local/server/gen/configdata"
	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/models"
)

// ChangeEquipment 在一次写事务中把装备在背包和穿戴部位之间移动。
func ChangeEquipment(ctx context.Context, p *state.Player, req *api.ChangeEquipmentRequest) (*api.ChangeEquipmentResponse, error) {
	snapshot, stored, err := loadBackpack(ctx, p)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return &api.ChangeEquipmentResponse{Result: api.BackpackResult_BACKPACK_RESULT_ROLE_REQUIRED}, nil
	}
	equipment, err := entity.Get[models.Equipment](p.Entities)
	if err != nil {
		return nil, err
	}
	bag := initializedBackpack(snapshot, *stored)
	result := changeEquipment(snapshot, &bag, equipment, req)
	if result == api.BackpackResult_BACKPACK_RESULT_OK {
		*stored = bag
	}
	return &api.ChangeEquipmentResponse{
		Result: result, Backpack: describeBackpack(snapshot, bag, nextExpansion(snapshot, bag)),
		Equipment: describeEquipment(snapshot, bag, equipment),
	}, nil
}

func changeEquipment(snapshot *configdata.Snapshot, bag *models.Backpack, equipment *models.Equipment, req *api.ChangeEquipmentRequest) api.BackpackResult {
	slot := req.GetEquipmentSlot()
	if !configdata.IsEquipmentSlot(slot) {
		return api.BackpackResult_BACKPACK_RESULT_NOT_EQUIPMENT
	}
	old := equipment.Slots[slot]
	previousGrowth := equipment.Growth[slot]
	if old != req.GetExpectedEquippedItemId() || (old != 0 && !matchesGrowth(previousGrowth, &api.EquipmentGrowth{
		Level: req.GetExpectedLevel(), Quality: req.GetExpectedQuality(),
	})) {
		return api.BackpackResult_BACKPACK_RESULT_EQUIPMENT_CHANGED
	}
	source := req.GetSource()
	if source == nil {
		if old == 0 {
			return api.BackpackResult_BACKPACK_RESULT_EQUIPMENT_CHANGED
		}
		// 即使旧配置已移除，也允许把原装备退回背包。
		if !putEquipment(bag, models.BackpackStack{ItemID: old, Quantity: 1, Growth: previousGrowth}) {
			return api.BackpackResult_BACKPACK_RESULT_FULL
		}
		equipment.Slots = maps.Clone(equipment.Slots)
		delete(equipment.Slots, slot)
		equipment.Growth = maps.Clone(equipment.Growth)
		delete(equipment.Growth, slot)
		return api.BackpackResult_BACKPACK_RESULT_OK
	}
	if source.Slot < 1 || source.Slot > bag.Capacity {
		return api.BackpackResult_BACKPACK_RESULT_INVALID_SLOT
	}
	key := slotKey(source.Slot)
	stack := bag.Slots[key]
	if !matchesSlot(stack, source) {
		return api.BackpackResult_BACKPACK_RESULT_SLOT_CHANGED
	}
	row, ok := snapshot.LookupEquipment(stack.ItemID)
	if !ok || row.Slot != slot || stack.Quantity != 1 {
		return api.BackpackResult_BACKPACK_RESULT_NOT_EQUIPMENT
	}

	bag.Slots = maps.Clone(bag.Slots)
	if old == 0 {
		delete(bag.Slots, key)
	} else {
		bag.Slots[key] = models.BackpackStack{ItemID: old, Quantity: 1, Growth: previousGrowth}
	}
	equipment.Slots = maps.Clone(equipment.Slots)
	if equipment.Slots == nil {
		equipment.Slots = make(map[string]int32)
	}
	equipment.Slots[slot] = stack.ItemID
	equipment.Growth = maps.Clone(equipment.Growth)
	if equipment.Growth == nil {
		equipment.Growth = make(map[string]models.EquipmentProgress)
	}
	equipment.Growth[slot] = stack.Growth
	return api.BackpackResult_BACKPACK_RESULT_OK
}

func describeEquipment(snapshot *configdata.Snapshot, bag models.Backpack, equipment *models.Equipment) []*api.EquippedItem {
	out := make([]*api.EquippedItem, 0, len(equipment.Slots))
	mergeCounts := countMergeMaterials(bag)
	for _, slot := range slices.Sorted(maps.Keys(equipment.Slots)) {
		id := equipment.Slots[slot]
		item, _ := snapshot.LookupItem(id)
		entry := &api.EquippedItem{EquipmentSlot: slot, ItemId: id, Name: item.Name}
		if row, ok := snapshot.LookupEquipment(id); ok {
			entry.Growth = describeGrowth(snapshot, row, mergeCounts[id], equipment.Growth[slot])
			entry.Detail = describeItem(snapshot, item, row)
		} else {
			entry.Growth = describeUnavailableGrowth(equipment.Growth[slot])
		}
		out = append(out, entry)
	}
	return out
}
