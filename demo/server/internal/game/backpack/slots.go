package backpack

import (
	"cmp"
	"maps"
	"slices"
	"strconv"

	"pj0.local/server/gen/configdata"
	"pj0.local/server/models"
)

func slotKey(slot int32) string {
	return strconv.Itoa(int(slot))
}

// organizeSlots 从第一格开始填充。缺少配置或超过当前上限的旧堆叠保留原数量。
func organizeSlots(bag *models.Backpack, lookup func(int32) (configdata.Item, bool)) {
	type itemStacks struct {
		id      int32
		order   int32
		limit   int32
		missing bool
		total   int64
		fixed   []models.BackpackStack
	}
	groups := make(map[int32]*itemStacks)
	for slot := int32(1); slot <= bag.Capacity; slot++ {
		stack, occupied := bag.Slots[slotKey(slot)]
		if !occupied {
			continue
		}
		group := groups[stack.ItemID]
		if group == nil {
			item, found := lookup(stack.ItemID)
			group = &itemStacks{id: stack.ItemID, order: item.SortOrder, limit: item.MaxStack, missing: !found}
			groups[stack.ItemID] = group
		}
		if group.missing || stack.Quantity > group.limit || stack.Growth != (models.EquipmentProgress{}) {
			group.fixed = append(group.fixed, stack)
		} else {
			group.total += int64(stack.Quantity)
		}
	}
	ordered := slices.Collect(maps.Values(groups))
	slices.SortFunc(ordered, func(a, b *itemStacks) int {
		if a.missing != b.missing {
			if a.missing {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(a.order, b.order), cmp.Compare(a.id, b.id))
	})

	slots := make(map[string]models.BackpackStack, len(bag.Slots))
	for _, group := range ordered {
		for _, stack := range group.fixed {
			slots[slotKey(int32(len(slots)+1))] = stack
		}
		for remaining := group.total; remaining > 0; {
			quantity := min(remaining, int64(group.limit))
			slots[slotKey(int32(len(slots)+1))] = models.BackpackStack{ItemID: group.id, Quantity: int32(quantity)}
			remaining -= quantity
		}
	}
	bag.Slots = slots
}

// addRewards 按道具编号处理奖励，整批发放成功后才替换格子数据。
func addRewards(bag *models.Backpack, rewards, limits map[int32]int32) bool {
	working := *bag
	working.Slots = maps.Clone(bag.Slots)
	for _, id := range slices.Sorted(maps.Keys(rewards)) {
		if !addItems(&working, id, rewards[id], limits[id]) {
			return false
		}
	}
	bag.Slots = working.Slots
	return true
}

// addItems 先检查所有道具是否放得下，再按格号补堆叠并分配空格。
func addItems(bag *models.Backpack, itemID, quantity, maxStack int32) bool {
	space := int64(bag.Capacity-int32(len(bag.Slots))) * int64(maxStack)
	for _, stack := range bag.Slots {
		if stack.ItemID == itemID {
			space += int64(max(0, maxStack-stack.Quantity))
		}
	}
	if space < int64(quantity) {
		return false
	}
	for slot := int32(1); slot <= bag.Capacity && quantity > 0; slot++ {
		key := slotKey(slot)
		stack := bag.Slots[key]
		if stack.ItemID == itemID && stack.Quantity < maxStack {
			add := min(quantity, maxStack-stack.Quantity)
			stack.Quantity += add
			bag.Slots[key] = stack
			quantity -= add
		}
	}
	if bag.Slots == nil {
		bag.Slots = make(map[string]models.BackpackStack)
	}
	for slot := int32(1); slot <= bag.Capacity && quantity > 0; slot++ {
		key := slotKey(slot)
		if _, occupied := bag.Slots[key]; !occupied {
			add := min(quantity, maxStack)
			bag.Slots[key] = models.BackpackStack{ItemID: itemID, Quantity: add}
			quantity -= add
		}
	}
	return true
}

// consumeItems 确认每种材料都足够后按格号扣除，扣空时释放格子。
func consumeItems(bag *models.Backpack, costs map[int32]int32) bool {
	available := make(map[int32]int64, len(costs))
	for _, stack := range bag.Slots {
		if costs[stack.ItemID] > 0 {
			available[stack.ItemID] += int64(stack.Quantity)
		}
	}
	for id, quantity := range costs {
		if available[id] < int64(quantity) {
			return false
		}
	}

	remaining := maps.Clone(costs)
	for slot := int32(1); slot <= bag.Capacity && len(remaining) > 0; slot++ {
		key := slotKey(slot)
		stack := bag.Slots[key]
		quantity := remaining[stack.ItemID]
		if quantity == 0 {
			continue
		}
		take := min(quantity, stack.Quantity)
		if quantity == take {
			delete(remaining, stack.ItemID)
		} else {
			remaining[stack.ItemID] -= take
		}
		stack.Quantity -= take
		if stack.Quantity == 0 {
			delete(bag.Slots, key)
		} else {
			bag.Slots[key] = stack
		}
	}
	return true
}

// putEquipment 将带成长数据的旧装备放回第一个空格。
func putEquipment(bag *models.Backpack, stack models.BackpackStack) bool {
	for slot := int32(1); slot <= bag.Capacity; slot++ {
		key := slotKey(slot)
		if _, occupied := bag.Slots[key]; !occupied {
			if bag.Slots == nil {
				bag.Slots = make(map[string]models.BackpackStack)
			}
			bag.Slots[key] = stack
			return true
		}
	}
	return false
}
