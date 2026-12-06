package backpack

import (
	"maps"
	"testing"

	"pj0.local/server/gen/configdata"
	"pj0.local/server/models"
)

func TestOrganizeSlotsPreservesLegacyStacks(t *testing.T) {
	bag := models.Backpack{Capacity: 8, Slots: map[string]models.BackpackStack{
		"1": {ItemID: 10, Quantity: 3},
		"2": {ItemID: 20, Quantity: 2},
		"3": {ItemID: 99, Quantity: 7},
		"5": {ItemID: 10, Quantity: 4},
		"6": {ItemID: 30, Quantity: 1},
		"7": {ItemID: 20, Quantity: 2},
		"8": {ItemID: 10, Quantity: 9},
	}}
	items := map[int32]configdata.Item{
		10: {SortOrder: 20, MaxStack: 5, Active: true},
		20: {SortOrder: 10, MaxStack: 5, Active: true},
		30: {SortOrder: 10, MaxStack: 1, Active: true},
	}
	lookup := func(id int32) (configdata.Item, bool) {
		item, ok := items[id]
		return item, ok
	}
	want := map[string]models.BackpackStack{
		"1": {ItemID: 20, Quantity: 4},
		"2": {ItemID: 30, Quantity: 1},
		"3": {ItemID: 10, Quantity: 9},
		"4": {ItemID: 10, Quantity: 5},
		"5": {ItemID: 10, Quantity: 2},
		"6": {ItemID: 99, Quantity: 7},
	}
	for range 2 {
		organizeSlots(&bag, lookup)
		if !maps.Equal(bag.Slots, want) || bag.Capacity != 8 {
			t.Fatalf("整理后背包为 %+v，预期格子 %v", bag, want)
		}
	}
}

func TestAddAndConsumeStacks(t *testing.T) {
	bag := models.Backpack{Capacity: 3, Slots: map[string]models.BackpackStack{
		"2": {ItemID: 1003, Quantity: 4},
		"3": {ItemID: 1001, Quantity: 1},
	}}
	if !addItems(&bag, 1003, 6, 5) {
		t.Fatal("应先补满已有堆叠，再占用空格")
	}
	want := map[string]models.BackpackStack{
		"1": {ItemID: 1003, Quantity: 5},
		"2": {ItemID: 1003, Quantity: 5},
		"3": {ItemID: 1001, Quantity: 1},
	}
	if !maps.Equal(bag.Slots, want) {
		t.Fatalf("发放后格子为 %v，预期 %v", bag.Slots, want)
	}
	if addItems(&bag, 1003, 1, 5) || consumeItems(&bag, map[int32]int32{1003: 1, 1001: 2}) || !maps.Equal(bag.Slots, want) {
		t.Fatalf("空间或材料不足时格子发生变化: %v", bag.Slots)
	}
	if !consumeItems(&bag, map[int32]int32{1003: 7, 1001: 1}) {
		t.Fatal("应从多个格子扣除材料")
	}
	delete(want, "1")
	delete(want, "3")
	want["2"] = models.BackpackStack{ItemID: 1003, Quantity: 3}
	if !maps.Equal(bag.Slots, want) {
		t.Fatalf("扣除后格子为 %v，预期 %v", bag.Slots, want)
	}
}

func TestAddRewardsIsAtomicAcrossItems(t *testing.T) {
	bag := models.Backpack{Capacity: 2, Slots: map[string]models.BackpackStack{
		"1": {ItemID: 1001, Quantity: 4},
	}}
	stacks := map[int32]int32{1001: 5, 1003: 5}
	want := maps.Clone(bag.Slots)
	if addRewards(&bag, map[int32]int32{1001: 1, 1003: 6}, stacks) || !maps.Equal(bag.Slots, want) {
		t.Fatalf("整批放不下时已有堆叠发生变化: %v", bag.Slots)
	}
	if !addRewards(&bag, map[int32]int32{1001: 1, 1003: 5}, stacks) {
		t.Fatal("整批奖励应放得下")
	}
	want["1"] = models.BackpackStack{ItemID: 1001, Quantity: 5}
	want["2"] = models.BackpackStack{ItemID: 1003, Quantity: 5}
	if !maps.Equal(bag.Slots, want) {
		t.Fatalf("批量发放后格子为 %v，预期 %v", bag.Slots, want)
	}
}
