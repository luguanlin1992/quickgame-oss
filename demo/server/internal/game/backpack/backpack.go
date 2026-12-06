// Package backpack 管理玩家背包和服务端道具发放。
package backpack

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/bootstrap"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"

	"pj0.local/server/gen/configdata"
	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/models"
)

var (
	ErrRoleRequired = errors.New("发放道具前必须创建角色")
	ErrInvalidItem  = errors.New("道具不存在、未启用或发放数量无效")
	ErrBackpackFull = errors.New("背包空间不足")
)

// Grant 在玩家写命令的实体会话中发放道具。调用方通过框架提交本次写操作。
func Grant(ctx context.Context, p *state.Player, rewards map[int32]int32) error {
	snapshot, stored, err := loadBackpack(ctx, p)
	if err != nil {
		return err
	}
	if stored == nil {
		return ErrRoleRequired
	}
	if len(rewards) == 0 {
		return nil
	}
	limits, ok := itemStackLimits(snapshot, rewards)
	if !ok {
		return ErrInvalidItem
	}
	bag := initializedBackpack(snapshot, *stored)
	if !addRewards(&bag, rewards, limits) {
		return ErrBackpackFull
	}
	*stored = bag
	return nil
}

func loadBackpack(ctx context.Context, p *state.Player) (*configdata.Snapshot, *models.Backpack, error) {
	role, err := entity.Get[models.Role](p.Entities)
	if err != nil || role.RoleName == "" {
		return nil, nil, err
	}
	snapshot, ok := bootstrap.SnapshotFromContext[*configdata.Snapshot](ctx)
	if !ok {
		return nil, nil, errors.New("请求缺少配置快照")
	}
	stored, err := entity.Get[models.Backpack](p.Entities)
	return snapshot, stored, err
}

// initializedBackpack 为还没有背包数据的角色生成初始值。首次成功写入时保存。
func initializedBackpack(snapshot *configdata.Snapshot, bag models.Backpack) models.Backpack {
	if bag.Capacity == 0 {
		base, _ := snapshot.LookupBackpack(configdata.BackpackConfigID)
		bag.Capacity = base.InitialSlots
		limits, _ := itemStackLimits(snapshot, base.Rewards)
		addRewards(&bag, base.Rewards, limits)
	}
	return bag
}

func nextExpansion(snapshot *configdata.Snapshot, bag models.Backpack) *api.BackpackExpansionCost {
	tier, ok := snapshot.LookupBackpackExpansion(bag.ExpansionLevel + 1)
	if !ok || tier.ExtraSlots > configdata.MaxBackpackSlots-bag.Capacity {
		return nil
	}
	return &api.BackpackExpansionCost{ExtraSlots: tier.ExtraSlots, Costs: tier.Costs}
}

func describeBackpack(snapshot *configdata.Snapshot, bag models.Backpack, next *api.BackpackExpansionCost) *api.BackpackState {
	out := &api.BackpackState{
		Capacity: bag.Capacity, ExpansionLevel: bag.ExpansionLevel,
		Slots: make([]*api.BackpackSlot, 0, len(bag.Slots)), NextExpansion: next,
		ItemNames:   make(map[int32]string),
		ItemDetails: make(map[int32]*api.BackpackItemDetail),
	}
	addItemName := func(id int32) {
		if _, exists := out.ItemNames[id]; !exists {
			if item, ok := snapshot.LookupItem(id); ok {
				out.ItemNames[id] = item.Name
			}
		}
	}
	mergeCounts := countMergeMaterials(bag)
	for slot := int32(1); slot <= bag.Capacity; slot++ {
		if stack, ok := bag.Slots[slotKey(slot)]; ok {
			equipment, _ := snapshot.LookupEquipment(stack.ItemID)
			entry := &api.BackpackSlot{Slot: slot, ItemId: stack.ItemID, Quantity: stack.Quantity, EquipmentSlot: equipment.Slot}
			if equipment.ID != 0 {
				count := mergeCounts[stack.ItemID]
				if isMergeMaterial(stack) {
					count--
				}
				entry.Growth = describeGrowth(snapshot, equipment, count, stack.Growth)
			} else {
				entry.Growth = describeUnavailableGrowth(stack.Growth)
			}
			out.Slots = append(out.Slots, entry)
			addItemName(stack.ItemID)
			if _, exists := out.ItemDetails[stack.ItemID]; !exists {
				if item, ok := snapshot.LookupItem(stack.ItemID); ok {
					out.ItemDetails[stack.ItemID] = describeItem(snapshot, item, equipment)
				}
			}
		}
	}
	for id := range next.GetCosts() {
		addItemName(id)
	}
	return out
}

func describeItem(snapshot *configdata.Snapshot, item configdata.Item, equipment configdata.Equipment) *api.BackpackItemDetail {
	detail := &api.BackpackItemDetail{Category: item.Category, Description: item.Description}
	detail.Attributes = describeAttributes(snapshot, equipment.Attributes)
	return detail
}

func describeAttributes(snapshot *configdata.Snapshot, values map[int32]int32) []*api.BackpackItemAttribute {
	var out []*api.BackpackItemAttribute
	for _, id := range slices.Sorted(maps.Keys(values)) {
		if values[id] == 0 {
			continue
		}
		if attribute, ok := snapshot.LookupBattleAttribute(id); ok {
			out = append(out, &api.BackpackItemAttribute{
				Name: attribute.Name, Value: values[id], Unit: attribute.Unit,
			})
		}
	}
	return out
}

func itemStackLimits(snapshot *configdata.Snapshot, items map[int32]int32) (map[int32]int32, bool) {
	limits := make(map[int32]int32, len(items))
	for id, quantity := range items {
		item, ok := snapshot.LookupItem(id)
		if !ok || !item.Active || quantity <= 0 {
			return nil, false
		}
		limits[id] = item.MaxStack
	}
	return limits, true
}
