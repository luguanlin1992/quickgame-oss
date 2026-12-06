package app

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"

	"pj0.local/server/gen/configdata"
	api "pj0.local/server/gen/game/v1"
)

func TestWebSocketTalentsAffectSoloBattle(t *testing.T) {
	send := testWebSocket(t, testWebSocketServer(t))
	var seq uint64
	request := func(command uint32, in, out proto.Message) []byte {
		t.Helper()
		body, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		seq++
		reply := send(seq, command, body)
		if reply.Code != 0 {
			t.Fatal(reply)
		}
		if err := proto.Unmarshal(reply.Body, out); err != nil {
			t.Fatal(err)
		}
		return reply.Body
	}
	get := func() *api.GetTalentsResponse {
		t.Helper()
		out := new(api.GetTalentsResponse)
		request(api.CommandGetTalents, new(api.GetTalentsRequest), out)
		return out
	}
	if got := get().Result; got != api.TalentResult_TALENT_RESULT_LOGIN_REQUIRED {
		t.Fatalf("游客天赋响应: %v", got)
	}
	request(api.CommandQuickLogin, &api.QuickLoginRequest{Username: "天赋测试"}, new(api.QuickLoginResponse))
	request(api.CommandCreateRole, &api.CreateRoleRequest{OperationId: "role", Name: "特工"}, new(api.CreateRoleResponse))
	if out := get(); out.GetState().GetAvailablePoints() != 0 || len(out.GetState().GetNodes()) != 3 {
		t.Fatal(out)
	}
	cleared := new(api.ClearCampaignStageResponse)
	request(api.CommandClearCampaignStage, &api.ClearCampaignStageRequest{OperationId: "first", StageId: 1}, cleared)
	if cleared.Result != api.CampaignResult_CAMPAIGN_RESULT_OK || get().GetState().GetAvailablePoints() != 1 {
		t.Fatalf("首通未获得天赋点: %v", cleared)
	}

	alloc := &api.AllocateTalentRequest{OperationId: "train", TalentId: "health"}
	out := new(api.AllocateTalentResponse)
	first := request(api.CommandAllocateTalent, alloc, out)
	replay := request(api.CommandAllocateTalent, alloc, out)
	if out.Result != api.TalentResult_TALENT_RESULT_OK || !bytes.Equal(first, replay) {
		t.Fatalf("天赋分配未幂等重放: %v", out)
	}
	state := get().GetState()
	if state.GetAvailablePoints() != 0 || state.GetNodes()[0].GetRank() != 1 {
		t.Fatal(state)
	}

	for _, tc := range []struct {
		stage int32
		op    string
		hp    int32
	}{{1, "solo", 112}, {1001, "coop", 100}} {
		out := new(api.StartCampaignBattleResponse)
		request(api.CommandStartCampaignBattle, &api.StartCampaignBattleRequest{OperationId: tc.op, StageId: tc.stage}, out)
		if got := out.GetSetup().GetInitialAttributes()[configdata.AttrMaxHealth]; got != tc.hp {
			t.Fatalf("第 %d 关的开战生命 %d，期望 %d: %v", tc.stage, got, tc.hp, out.Result)
		}
	}
}
