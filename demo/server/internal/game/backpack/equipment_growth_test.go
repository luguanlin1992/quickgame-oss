package backpack

import (
	"maps"
	"os"
	"reflect"
	"testing"

	"pj0.local/server/gen/configdata"
	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/models"
)

func TestGrowthRejectionsLeaveInventoryUnchanged(t *testing.T) {
	snapshot, err := configdata.LoadGameSnapshot(os.DirFS("../../../../config/json"))
	if err != nil {
		t.Fatal(err)
	}
	upgrade := api.EquipmentGrowthAction_EQUIPMENT_GROWTH_ACTION_UPGRADE
	merge := api.EquipmentGrowthAction_EQUIPMENT_GROWTH_ACTION_MERGE
	for _, tc := range []struct {
		name     string
		action   api.EquipmentGrowthAction
		progress models.EquipmentProgress
		parts    int32
		want     api.BackpackResult
	}{
		{"普通满级", upgrade, models.EquipmentProgress{Level: 3, Quality: 1}, 8, api.BackpackResult_BACKPACK_RESULT_MAX_LEVEL},
		{"强化零件不足", upgrade, models.EquipmentProgress{Level: 1, Quality: 1}, 0, api.BackpackResult_BACKPACK_RESULT_INSUFFICIENT_ITEMS},
		{"强化过的同款不能充作备件", merge, models.EquipmentProgress{Level: 1, Quality: 1}, 8, api.BackpackResult_BACKPACK_RESULT_INSUFFICIENT_ITEMS},
		{"史诗满品质", merge, models.EquipmentProgress{Level: 2, Quality: 3}, 8, api.BackpackResult_BACKPACK_RESULT_MAX_QUALITY},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bag := models.Backpack{Capacity: 20, Slots: map[string]models.BackpackStack{
				"1": {ItemID: 1004, Quantity: 1, Growth: tc.progress},
				"2": {ItemID: 1004, Quantity: 1},
				"3": {ItemID: 1004, Quantity: 1, Growth: models.EquipmentProgress{Level: 2, Quality: 1}},
				"4": {ItemID: 1002, Quantity: 100},
			}}
			if tc.parts > 0 {
				bag.Slots["5"] = models.BackpackStack{ItemID: 1009, Quantity: tc.parts}
			}
			before := maps.Clone(bag.Slots)
			req := &api.GrowEquipmentRequest{
				Action: tc.action, Target: &api.GrowEquipmentRequest_Source{Source: &api.BackpackSlot{
					Slot: 1, ItemId: 1004, Quantity: 1, Growth: &api.EquipmentGrowth{Level: tc.progress.Level, Quality: tc.progress.Quality},
				}},
			}
			if got := growEquipment(snapshot, &bag, new(models.Equipment), req); got != tc.want {
				t.Fatalf("结果 %v，期望 %v", got, tc.want)
			}
			if !reflect.DeepEqual(before, bag.Slots) {
				t.Fatalf("失败操作改变了装备或材料：%v", bag.Slots)
			}
		})
	}
}
