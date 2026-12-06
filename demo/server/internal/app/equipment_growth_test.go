package app

import (
	"bytes"
	"strconv"
	"testing"

	"google.golang.org/protobuf/proto"
	api "pj0.local/server/gen/game/v1"
)

func TestWebSocketEquipmentGrowth(t *testing.T) {
	url := testWebSocketServer(t)
	send := testWebSocket(t, url)
	var seq uint64
	request := func(cmd uint32, in, out proto.Message) []byte {
		t.Helper()
		body, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		seq++
		reply := send(seq, cmd, body)
		if reply.Code != 0 {
			t.Fatal(reply)
		}
		if err := proto.Unmarshal(reply.Body, out); err != nil {
			t.Fatal(err)
		}
		return reply.Body
	}
	login := &api.QuickLoginRequest{Username: "装备工坊测试"}
	request(api.CommandQuickLogin, login, new(api.QuickLoginResponse))
	request(api.CommandCreateRole, &api.CreateRoleRequest{OperationId: "role", Name: "工匠"}, new(api.CreateRoleResponse))
	clear := func(op string) *api.ClearCampaignStageResponse {
		out := new(api.ClearCampaignStageResponse)
		request(api.CommandClearCampaignStage, &api.ClearCampaignStageRequest{OperationId: op, StageId: 1}, out)
		return out
	}
	if out := clear("first"); out.Result != api.CampaignResult_CAMPAIGN_RESULT_OK {
		t.Fatal(out)
	}
	if out := clear("repeat"); len(out.Rewards) != 0 {
		t.Fatalf("补给重复发放: %v", out)
	}
	get := func() *api.GetBackpackResponse {
		out := new(api.GetBackpackResponse)
		request(api.CommandGetBackpack, new(api.GetBackpackRequest), out)
		return out
	}
	var swords []*api.BackpackSlot
	for _, slot := range get().GetBackpack().Slots {
		if slot.ItemId == 1004 {
			swords = append(swords, slot)
		}
	}
	if len(swords) != 5 {
		t.Fatalf("缺少合成材料: %v", swords)
	}
	grow := func(req *api.GrowEquipmentRequest, want api.BackpackResult) (*api.GrowEquipmentResponse, []byte) {
		t.Helper()
		out := new(api.GrowEquipmentResponse)
		body := request(api.CommandGrowEquipment, req, out)
		if out.Result != want {
			t.Fatalf("成长: %v，期望 %v", out, want)
		}
		return out, body
	}
	upgrade := &api.GrowEquipmentRequest{OperationId: "upgrade", Target: &api.GrowEquipmentRequest_Source{Source: swords[0]}, Action: api.EquipmentGrowthAction_EQUIPMENT_GROWTH_ACTION_UPGRADE}
	upgraded, body := grow(upgrade, api.BackpackResult_BACKPACK_RESULT_OK)
	_, replay := grow(upgrade, api.BackpackResult_BACKPACK_RESULT_OK)
	if !bytes.Equal(replay, body) || !proto.Equal(upgraded.Backpack, get().Backpack) {
		t.Fatal("升级重试必须幂等")
	}
	stale := proto.CloneOf(upgrade)
	stale.OperationId = "stale"
	grow(stale, api.BackpackResult_BACKPACK_RESULT_SLOT_CHANGED)
	var target *api.BackpackSlot
	for _, slot := range upgraded.Backpack.Slots {
		if slot.ItemId == 1004 && slot.GetGrowth().GetLevel() == 2 {
			target = slot
		}
	}
	if target == nil {
		t.Fatal(upgraded)
	}
	equip := new(api.ChangeEquipmentResponse)
	request(api.CommandChangeEquipment, &api.ChangeEquipmentRequest{OperationId: "equip", Source: target, EquipmentSlot: "weapon"}, equip)
	if equip.Result != api.BackpackResult_BACKPACK_RESULT_OK || len(equip.Equipment) != 1 || equip.Equipment[0].GetGrowth().GetLevel() != 2 {
		t.Fatal(equip)
	}
	merged, _ := grow(&api.GrowEquipmentRequest{OperationId: "merge", Target: &api.GrowEquipmentRequest_Equipped{Equipped: equip.Equipment[0]}, Action: api.EquipmentGrowthAction_EQUIPMENT_GROWTH_ACTION_MERGE}, api.BackpackResult_BACKPACK_RESULT_OK)
	if got := merged.Equipment[0].GetGrowth(); got.GetQuality() != 2 || got.GetLevel() != 2 {
		t.Fatal(got)
	}
	setup := func(stage int32) *api.CampaignBattleSetup {
		out := new(api.StartCampaignBattleResponse)
		request(api.CommandStartCampaignBattle, &api.StartCampaignBattleRequest{OperationId: "start-" + strconv.FormatInt(int64(stage), 10), StageId: stage}, out)
		return out.GetSetup()
	}
	if solo := setup(1); solo.InitialAttributes[2] <= 30 || solo.GetWeaponAttack().GetProjectileCount() != 1 {
		t.Fatal(solo)
	}
	if coop := setup(1001); coop.GetWeaponAttack() != nil || coop.InitialAttributes[2] != 24 {
		t.Fatal(coop)
	}
	request(api.CommandChangeEquipment, &api.ChangeEquipmentRequest{OperationId: "unequip", EquipmentSlot: "weapon", ExpectedEquippedItemId: 1004, ExpectedLevel: 2, ExpectedQuality: 2}, equip)
	if equip.Result != api.BackpackResult_BACKPACK_RESULT_OK {
		t.Fatal(equip)
	}
	organized := new(api.OrganizeBackpackResponse)
	request(api.CommandOrganizeBackpack, &api.OrganizeBackpackRequest{OperationId: "organize"}, organized)
	send = testWebSocket(t, url)
	request(api.CommandQuickLogin, login, new(api.QuickLoginResponse))
	var count int
	for _, slot := range get().Backpack.Slots {
		if slot.ItemId == 1004 && slot.GetGrowth().GetQuality() == 2 && slot.GetGrowth().GetLevel() == 2 {
			count++
		}
	}
	if count != 1 {
		t.Fatal("换装、整理或重连丢失成长数据")
	}
}
