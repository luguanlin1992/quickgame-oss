package app

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"pj0.local/server/gen/configdata"
	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/platform/config"
)

func TestWebSocketCampaignProgress(t *testing.T) {
	const configDir = "../../../config/json"
	stageConfig, err := configdata.LoadCampaignStage(configDir)
	if err != nil {
		t.Fatal(err)
	}
	stageIDs := slices.Sorted(maps.Keys(stageConfig))
	monsterConfig, err := configdata.LoadBattleMonster(configDir)
	if err != nil {
		t.Fatal(err)
	}
	progressionConfig, err := configdata.LoadBattleProgression(configDir)
	if err != nil {
		t.Fatal(err)
	}
	application, err := Open(t.Context(), config.Config{ConfigDir: configDir, GMEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Shutdown(context.Background()) })
	url := "ws://" + application.WebSocketAddr().String() + "/ws"
	var requestID uint64
	client := testWebSocket(t, url)
	request := func(cmd uint32, in, out proto.Message) []byte {
		t.Helper()
		body, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		requestID++
		reply := client(requestID, cmd, body)
		if reply.Code != 0 {
			t.Fatalf("命令 %d: %v", cmd, reply)
		}
		if err := proto.Unmarshal(reply.Body, out); err != nil {
			t.Fatal(err)
		}
		return reply.Body
	}
	get := func(result api.CampaignResult, cleared int32) {
		t.Helper()
		out := new(api.GetCampaignProgressResponse)
		request(api.CommandGetCampaignProgress, new(api.GetCampaignProgressRequest), out)
		if out.Result != result || out.HighestCleared != cleared {
			t.Fatalf("主线进度: %v", out)
		}
		if result == api.CampaignResult_CAMPAIGN_RESULT_OK {
			stages := out.GetStages()
			if len(stages) != len(stageConfig) {
				t.Fatalf("关卡配置数量错误: %v", stages)
			}
			for i, got := range stages {
				want := stageConfig[stageIDs[i]]
				if got.Id != want.ID || got.GetMapType() != want.MapType || got.Name != want.Name || got.DurationMs != want.DurationMs || got.BossMonsterId != want.BossMonsterId ||
					got.BossFirstWarningMs != want.BossFirstWarningMs || got.BossWarningMs != want.BossWarningMs ||
					got.BossRecoveryMs != want.BossRecoveryMs || len(got.Waves) != len(want.Waves) {
					t.Fatalf("关卡 %d 的战斗配置错误: %v", want.ID, got)
				}
				for j, wave := range got.Waves {
					expected := want.Waves[j]
					if wave.AtMs != expected.AtMs || wave.IntervalMs != expected.IntervalMs || wave.Amount != expected.Amount || wave.MonsterId != expected.MonsterId {
						t.Fatalf("关卡 %d 的第 %d 段刷怪配置错误: %v", want.ID, j+1, wave)
					}
				}
			}
		}
	}
	clear := func(id string, stage int32, result api.CampaignResult, cleared int32) []byte {
		t.Helper()
		out := new(api.ClearCampaignStageResponse)
		body := request(api.CommandClearCampaignStage, &api.ClearCampaignStageRequest{OperationId: id, StageId: stage}, out)
		if out.Result != result || out.HighestCleared != cleared {
			t.Fatalf("关卡 %d 结算: %v", stage, out)
		}
		return body
	}
	checkBag := func(want map[int32]int32) {
		t.Helper()
		out := new(api.GetBackpackResponse)
		request(api.CommandGetBackpack, new(api.GetBackpackRequest), out)
		got := make(map[int32]int32)
		for _, slot := range out.GetBackpack().GetSlots() {
			got[slot.ItemId] += slot.Quantity
		}
		if !maps.Equal(got, want) {
			t.Fatalf("背包道具 %v，预期 %v", got, want)
		}
	}
	gm := func(operation, action, params string) {
		t.Helper()
		out := new(api.GMExecuteResponse)
		request(api.CommandGMExecute, &api.GMExecuteRequest{OperationId: operation, Action: action, Params: params}, out)
		if out.Result != api.GMResult_GM_RESULT_OK {
			t.Fatal(out)
		}
	}
	get(api.CampaignResult_CAMPAIGN_RESULT_LOGIN_REQUIRED, 0)
	clear("guest", 1, api.CampaignResult_CAMPAIGN_RESULT_LOGIN_REQUIRED, 0)
	login := &api.QuickLoginRequest{Username: "主线测试"}
	request(api.CommandQuickLogin, login, new(api.QuickLoginResponse))
	get(api.CampaignResult_CAMPAIGN_RESULT_ROLE_REQUIRED, 0)
	clear("no-role", 1, api.CampaignResult_CAMPAIGN_RESULT_ROLE_REQUIRED, 0)
	request(api.CommandCreateRole, &api.CreateRoleRequest{OperationId: "role", Name: "特工"}, new(api.CreateRoleResponse))
	get(api.CampaignResult_CAMPAIGN_RESULT_OK, 0)
	clear("invalid", 99, api.CampaignResult_CAMPAIGN_RESULT_INVALID_STAGE, 0)
	clear("locked", 2, api.CampaignResult_CAMPAIGN_RESULT_LOCKED_STAGE, 0)
	coop := new(api.StartCampaignBattleResponse)
	request(api.CommandStartCampaignBattle, &api.StartCampaignBattleRequest{OperationId: "start-coop", StageId: 1001}, coop)
	if coop.Result != api.CampaignResult_CAMPAIGN_RESULT_OK || coop.GetStage().GetId() != 1001 || coop.GetStage().GetMapType() != "coop" || coop.GetSetup().GetInitialAttributes()[2] != 24 {
		t.Fatalf("合作关应从独立入口直接开战: %v", coop)
	}
	if interval, want := coop.GetSetup().GetProgression().GetCoopSkillChoiceInterval(),
		progressionConfig[configdata.BattleProgressionID].CoopSkillChoiceInterval; interval != want {
		t.Fatalf("合作开战快照的技能选择间隔 = %d，期望 %d", interval, want)
	}
	monsters := make(map[int32]*api.BattleMonsterDefinition)
	for _, monster := range coop.GetSetup().GetMonsters() {
		monsters[monster.GetId()] = monster
	}
	if len(monsters) != len(monsterConfig) {
		t.Fatalf("开战快照应按配置 ID 下发所有怪物记录: %v", monsters)
	}
	for id, want := range monsterConfig {
		got := monsters[id]
		if got.GetKind() != want.Kind || got.GetHealth() != want.Health || got.GetXp() != want.Xp {
			t.Fatalf("怪物 %d 的开战配置错误: %v", id, got)
		}
	}
	weapons := make(map[string]*api.BattleSkillDefinition)
	for _, skill := range coop.GetSetup().GetSkills() {
		weapons[skill.GetCode()] = skill
	}
	for _, code := range []string{"rail", "fire", "returnBlade"} {
		skill := weapons[code]
		if skill.GetCategory() != "weapon" || skill.GetMaxRank() != 4 || skill.GetParams()["cooldownMs"] <= 0 {
			t.Fatalf("开战快照缺少新武器 %s 的参数: %v", code, skill)
		}
	}
	clear("coop", 1001, api.CampaignResult_CAMPAIGN_RESULT_INVALID_STAGE, 0)

	start := func(wantAttack int32) {
		t.Helper()
		out := new(api.StartCampaignBattleResponse)
		request(api.CommandStartCampaignBattle, &api.StartCampaignBattleRequest{OperationId: "start-" + strconv.FormatUint(requestID, 10), StageId: 1}, out)
		if out.Result != api.CampaignResult_CAMPAIGN_RESULT_OK || out.GetSetup().GetPlayerLevel() != 1 ||
			out.GetSetup().GetInitialAttributes()[2] != wantAttack || len(out.GetSetup().GetSkills()) == 0 {
			t.Fatalf("开战属性: %v", out)
		}
	}
	start(24)
	gm("grant-sword", "backpack.addItem", "1004 1")
	start(24)
	bag := new(api.GetBackpackResponse)
	request(api.CommandGetBackpack, new(api.GetBackpackRequest), bag)
	var sword *api.BackpackSlot
	for _, slot := range bag.GetBackpack().GetSlots() {
		if slot.ItemId == 1004 {
			sword = slot
		}
	}
	if sword == nil || sword.EquipmentSlot != "weapon" {
		t.Fatalf("木剑应可穿戴：%v", bag)
	}
	attributes := bag.GetBackpack().GetItemDetails()[1004].GetAttributes()
	if len(attributes) != 1 || attributes[0].GetName() != "攻击力" || attributes[0].GetValue() != 6 {
		t.Fatalf("木剑详情缺少实战装备属性：%v", attributes)
	}
	equip := new(api.ChangeEquipmentResponse)
	request(api.CommandChangeEquipment, &api.ChangeEquipmentRequest{OperationId: "equip", EquipmentSlot: "weapon", Source: sword}, equip)
	if equip.Result != api.BackpackResult_BACKPACK_RESULT_OK || len(equip.Equipment) != 1 || equip.Equipment[0].ItemId != 1004 {
		t.Fatalf("穿戴木剑: %v", equip)
	}
	start(30)
	checkBag(map[int32]int32{1003: 3})
	gm("fill-while-equipped", "backpack.addItem", "1004 19")
	request(api.CommandChangeEquipment, &api.ChangeEquipmentRequest{OperationId: "full-unequip", EquipmentSlot: "weapon", ExpectedEquippedItemId: 1004}, equip)
	if equip.Result != api.BackpackResult_BACKPACK_RESULT_FULL || len(equip.Equipment) != 1 {
		t.Fatalf("满背包时应保留装备: %v", equip)
	}
	start(30)
	gm("free-while-equipped", "backpack.removeItem", "1004 19")
	request(api.CommandChangeEquipment, &api.ChangeEquipmentRequest{OperationId: "unequip", EquipmentSlot: "weapon", ExpectedEquippedItemId: 1004}, equip)
	if equip.Result != api.BackpackResult_BACKPACK_RESULT_OK || len(equip.Equipment) != 0 {
		t.Fatalf("卸下木剑: %v", equip)
	}
	start(24)
	checkBag(map[int32]int32{1003: 3, 1004: 1})
	gm("remove-sword", "backpack.removeItem", "1004 1")

	gm("fill-bag", "backpack.addItem", "1004 18")
	clear("full", 1, api.CampaignResult_CAMPAIGN_RESULT_BACKPACK_FULL, 0)
	get(api.CampaignResult_CAMPAIGN_RESULT_OK, 0)
	checkBag(map[int32]int32{1003: 3, 1004: 18})
	gm("free-slots", "backpack.removeItem", "1004 18")
	clear("full", 1, api.CampaignResult_CAMPAIGN_RESULT_BACKPACK_FULL, 0)
	first := clear("first", 1, api.CampaignResult_CAMPAIGN_RESULT_OK, 1)
	checkBag(map[int32]int32{1001: 2, 1002: 100, 1003: 3, 1004: 5, 1009: 8})
	clear("second", 2, api.CampaignResult_CAMPAIGN_RESULT_OK, 2)
	if !bytes.Equal(first, clear("first", 1, api.CampaignResult_CAMPAIGN_RESULT_OK, 1)) {
		t.Fatal("幂等响应变化")
	}
	repeat := clear("repeat", 1, api.CampaignResult_CAMPAIGN_RESULT_OK, 2)
	for _, result := range []struct {
		data []byte
		want map[int32]int32
	}{{first, map[int32]int32{1001: 2, 1002: 100, 1004: 5, 1009: 8}}, {repeat, nil}} {
		out := new(api.ClearCampaignStageResponse)
		if err := proto.Unmarshal(result.data, out); err != nil {
			t.Fatal(err)
		}
		got := make(map[int32]int32)
		for _, reward := range out.GetRewards() {
			if reward.Name == "" {
				t.Fatal("奖励缺少道具名称")
			}
			got[reward.ItemId] = reward.Quantity
		}
		if !maps.Equal(got, result.want) {
			t.Fatalf("结算奖励 %v，预期 %v", got, result.want)
		}
	}
	checkBag(map[int32]int32{1001: 2, 1002: 300, 1003: 4, 1004: 5, 1005: 5, 1007: 5, 1009: 20})
	client = testWebSocket(t, url)
	request(api.CommandQuickLogin, login, new(api.QuickLoginResponse))
	get(api.CampaignResult_CAMPAIGN_RESULT_OK, 2)

	clear("skip-4", 4, api.CampaignResult_CAMPAIGN_RESULT_LOCKED_STAGE, 2)
	expand := func(level int32) {
		expanded := new(api.ExpandBackpackResponse)
		request(api.CommandExpandBackpack, &api.ExpandBackpackRequest{
			OperationId: "expand-" + strconv.Itoa(int(level)), ExpectedLevel: level,
		}, expanded)
		if expanded.GetResult() != api.BackpackResult_BACKPACK_RESULT_OK {
			t.Fatal(expanded)
		}
	}
	expand(0)
	expand(1)
	clear("third", 3, api.CampaignResult_CAMPAIGN_RESULT_OK, 3)
	for id := int32(4); id <= 10; id++ {
		out := new(api.StartCampaignBattleResponse)
		op := strconv.Itoa(int(id))
		request(api.CommandStartCampaignBattle, &api.StartCampaignBattleRequest{OperationId: "start-" + op, StageId: id}, out)
		if out.GetResult() != api.CampaignResult_CAMPAIGN_RESULT_OK || out.GetStage().GetMapType() != "solo" ||
			out.GetStage().GetDurationMs() != 165_000 || out.GetRunId() == "" {
			t.Fatalf("主线 %d 无法按顺序开战: %v", id, out)
		}
		clear("clear-"+op, id, api.CampaignResult_CAMPAIGN_RESULT_OK, id)
		if id == 5 {
			expand(2)
		}
	}
	get(api.CampaignResult_CAMPAIGN_RESULT_OK, 10)
	client = testWebSocket(t, url)
	request(api.CommandQuickLogin, &api.QuickLoginRequest{Username: "另一名特工"}, new(api.QuickLoginResponse))
	request(api.CommandCreateRole, &api.CreateRoleRequest{OperationId: "role", Name: "特工"}, new(api.CreateRoleResponse))
	get(api.CampaignResult_CAMPAIGN_RESULT_OK, 0)
}

func campaignConfigWithShortFirstStage(t *testing.T, duration time.Duration) string {
	t.Helper()
	configDir := t.TempDir()
	if err := os.CopyFS(configDir, os.DirFS("../../../config/json")); err != nil {
		t.Fatal(err)
	}
	// 使用同一套生产配置，只缩短第一关的首领登场时间。
	stagePath := filepath.Join(configDir, "CampaignStage.json")
	stageJSON, err := os.ReadFile(stagePath)
	if err != nil {
		t.Fatal(err)
	}
	var stages map[string]map[string]any
	if err := json.Unmarshal(stageJSON, &stages); err != nil {
		t.Fatal(err)
	}
	stages["1"]["durationMs"] = duration.Milliseconds()
	stages["1"]["waves"] = stages["1"]["waves"].([]any)[:1]
	stageJSON, err = json.Marshal(stages)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stagePath, stageJSON, 0600); err != nil {
		t.Fatal(err)
	}
	return configDir
}

func TestWebSocketCampaignRunRewards(t *testing.T) {
	const minimumRunTime = 500 * time.Millisecond
	configDir := campaignConfigWithShortFirstStage(t, minimumRunTime)
	application, err := Open(t.Context(), config.Config{ConfigDir: configDir, GMEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Shutdown(context.Background()) })
	url := "ws://" + application.WebSocketAddr().String() + "/ws"
	var seq uint64
	connect := func() func(uint32, proto.Message, proto.Message) {
		client := testWebSocket(t, url)
		return func(cmd uint32, in, out proto.Message) {
			t.Helper()
			body, err := proto.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			seq++
			reply := client(seq, cmd, body)
			if reply.Code != 0 {
				t.Fatalf("命令 %d: %v", cmd, reply)
			}
			if err := proto.Unmarshal(reply.Body, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	request := connect()
	login := &api.QuickLoginRequest{Username: "战斗凭证"}
	request(api.CommandQuickLogin, login, new(api.QuickLoginResponse))
	request(api.CommandCreateRole, &api.CreateRoleRequest{OperationId: "role", Name: "特工"}, new(api.CreateRoleResponse))
	start := func(op string, stage int32, challenge bool, want api.CampaignResult) string {
		t.Helper()
		out := new(api.StartCampaignBattleResponse)
		request(api.CommandStartCampaignBattle, &api.StartCampaignBattleRequest{
			OperationId: op, StageId: stage, Challenge: challenge,
		}, out)
		if out.GetResult() != want {
			t.Fatalf("开战结果 %v，预期 %v", out.GetResult(), want)
		}
		wantRun := want == api.CampaignResult_CAMPAIGN_RESULT_OK && stage != 1001
		if (out.GetRunId() != "") != wantRun {
			t.Fatalf("开战应分配单人凭证：%t，收到 %q", wantRun, out.GetRunId())
		}
		return out.GetRunId()
	}
	clear := func(op, run string, stage int32, want api.CampaignResult, rewards map[int32]int32) *api.ClearCampaignStageResponse {
		t.Helper()
		out := new(api.ClearCampaignStageResponse)
		request(api.CommandClearCampaignStage, &api.ClearCampaignStageRequest{
			OperationId: op, StageId: stage, RunId: run,
		}, out)
		got := make(map[int32]int32)
		for _, reward := range out.GetRewards() {
			got[reward.GetItemId()] = reward.GetQuantity()
		}
		if out.GetResult() != want || !maps.Equal(got, rewards) {
			t.Fatalf("结算结果 %v，预期 %v，奖励 %v", out, want, rewards)
		}
		return out
	}
	gm := func(op, action, params string) {
		t.Helper()
		out := new(api.GMExecuteResponse)
		request(api.CommandGMExecute, &api.GMExecuteRequest{OperationId: op, Action: action, Params: params}, out)
		if out.Result != api.GMResult_GM_RESULT_OK {
			t.Fatal(out)
		}
	}

	ok := api.CampaignResult_CAMPAIGN_RESULT_OK
	invalidRun := api.CampaignResult_CAMPAIGN_RESULT_INVALID_RUN
	start("challenge-locked", 1, true, api.CampaignResult_CAMPAIGN_RESULT_CHALLENGE_LOCKED)
	first := start("first-start", 1, false, ok)
	if replay := start("first-start", 1, false, ok); replay != first {
		t.Fatal("重试开战替换了有效凭证")
	}
	start("coop", 1001, false, ok)
	clear("early", first, 1, api.CampaignResult_CAMPAIGN_RESULT_RUN_NOT_READY, nil)
	gm("fill-bag", "backpack.addItem", "1004 18")
	time.Sleep(minimumRunTime)
	full := api.CampaignResult_CAMPAIGN_RESULT_BACKPACK_FULL
	if out := clear("full", first, 1, full, nil); out.HighestCleared != 0 {
		t.Fatalf("背包满时不应推进主线进度: %v", out)
	}
	gm("free-bag", "backpack.removeItem", "1004 18")
	clear("full", first, 1, full, nil)
	if out := clear("first-clear", first, 1, ok, map[int32]int32{1001: 2, 1002: 100, 1004: 5, 1009: 8}); out.HighestCleared != 1 {
		t.Fatalf("首通未解锁下一关: %v", out)
	}

	superseded := start("abandoned-start", 1, false, ok)
	repeat := start("repeat-start", 1, false, ok)
	clear("abandoned-clear", superseded, 1, invalidRun, nil)
	clear("wrong-stage", repeat, 2, invalidRun, nil)
	clear("fabricated", "arbitrary-run", 1, invalidRun, nil)
	otherRequest := connect()
	otherRequest(api.CommandQuickLogin, &api.QuickLoginRequest{Username: "其他特工"}, new(api.QuickLoginResponse))
	otherRequest(api.CommandCreateRole, &api.CreateRoleRequest{OperationId: "role", Name: "其他特工"}, new(api.CreateRoleResponse))
	originalRequest := request
	request = otherRequest
	clear("wrong-owner", repeat, 1, invalidRun, nil)
	request = originalRequest
	time.Sleep(minimumRunTime)
	wantRepeat := map[int32]int32{1002: 30, 1009: 2}
	settled := clear("repeat-clear", repeat, 1, ok, wantRepeat)
	request = connect()
	request(api.CommandQuickLogin, login, new(api.QuickLoginResponse))
	if retry := clear("repeat-clear", repeat, 1, ok, wantRepeat); !proto.Equal(retry, settled) {
		t.Fatalf("重连后结算重试响应有变化: %v", retry)
	}
	clear("repeat-clear-again", repeat, 1, invalidRun, nil)
	clear("without-run", "", 1, ok, nil)

	challenge := start("challenge-start", 1, true, ok)
	time.Sleep(minimumRunTime)
	clear("challenge-clear", challenge, 1, ok, map[int32]int32{1002: 60, 1009: 4})
	bag := new(api.GetBackpackResponse)
	request(api.CommandGetBackpack, new(api.GetBackpackRequest), bag)
	amounts := make(map[int32]int32)
	for _, slot := range bag.GetBackpack().GetSlots() {
		amounts[slot.GetItemId()] += slot.GetQuantity()
	}
	if want := map[int32]int32{1001: 2, 1002: 190, 1003: 3, 1004: 5, 1009: 14}; !maps.Equal(amounts, want) {
		t.Fatalf("背包道具 %v，预期 %v", amounts, want)
	}
}
