package app

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/platform/config"
)

func TestWebSocketBackpackGM(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "disabled"
		if enabled {
			name = "enabled"
		}
		t.Run(name, func(t *testing.T) {
			application, err := Open(t.Context(), config.Config{ConfigDir: "../../../config/json", GMEnabled: enabled})
			if err != nil {
				t.Fatal(err)
			}
			if err := application.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = application.Shutdown(context.Background()) })
			send := testWebSocket(t, "ws://"+application.WebSocketAddr().String()+"/ws")

			var requestID uint64
			request := func(command uint32, in, out proto.Message) uint32 {
				t.Helper()
				body, err := proto.Marshal(in)
				if err != nil {
					t.Fatal(err)
				}
				requestID++
				reply := send(requestID, command, body)
				if reply.Code == 0 && out != nil {
					if err := proto.Unmarshal(reply.Body, out); err != nil {
						t.Fatal(err)
					}
				}
				return reply.Code
			}
			gm := func(operation, action, params string, want api.GMResult) {
				t.Helper()
				out := new(api.GMExecuteResponse)
				code := request(api.CommandGMExecute, &api.GMExecuteRequest{OperationId: operation, Action: action, Params: params}, out)
				if code != 0 || out.Result != want {
					t.Fatalf("GM %s %q 返回 code=%d response=%v，预期 %v", action, params, code, out, want)
				}
			}
			count := func(id, want int32) {
				t.Helper()
				out := new(api.GetBackpackResponse)
				if code := request(api.CommandGetBackpack, new(api.GetBackpackRequest), out); code != 0 || out.Backpack == nil {
					t.Fatalf("查询背包返回 code=%d response=%v", code, out)
				}
				var total int32
				for _, slot := range out.Backpack.Slots {
					if slot.ItemId == id {
						total += slot.Quantity
					}
				}
				if total != want {
					t.Fatalf("道具 %d 数量为 %d，预期 %d", id, total, want)
				}
			}

			if enabled {
				gm("guest", "backpack.addItem", "1001 1", api.GMResult_GM_RESULT_LOGIN_REQUIRED)
			}
			login := new(api.QuickLoginResponse)
			if code := request(api.CommandQuickLogin, &api.QuickLoginRequest{Username: "gm-test"}, login); code != 0 || login.Result != api.AccountResult_ACCOUNT_RESULT_OK {
				t.Fatalf("登录返回 code=%d response=%v", code, login)
			}
			if enabled {
				gm("no-role", "backpack.addItem", "1001 1", api.GMResult_GM_RESULT_REJECTED)
			}
			role := new(api.CreateRoleResponse)
			if code := request(api.CommandCreateRole, &api.CreateRoleRequest{Name: "测试员", OperationId: "role"}, role); code != 0 || role.Result != api.AccountResult_ACCOUNT_RESULT_OK {
				t.Fatalf("建角返回 code=%d response=%v", code, role)
			}
			if !enabled {
				gm("add", "backpack.addItem", "1001 100", api.GMResult_GM_RESULT_DISABLED)
				count(1001, 0)
				return
			}

			gm("unknown", "backpack.unknown", "", api.GMResult_GM_RESULT_UNKNOWN_ACTION)
			gm("bad", "backpack.removeItem", "1003 -1", api.GMResult_GM_RESULT_INVALID_ARGUMENT)
			gm("missing", "backpack.addItem", "999999 1", api.GMResult_GM_RESULT_REJECTED)
			gm("full", "backpack.addItem", "1004 20", api.GMResult_GM_RESULT_REJECTED)
			count(1004, 0)
			count(1003, 3)
			gm("add", "backpack.addItem", "1001 100", api.GMResult_GM_RESULT_OK)
			gm("add", "backpack.addItem", "1001 100", api.GMResult_GM_RESULT_OK)
			count(1001, 100)
			if code := request(api.CommandGMExecute, &api.GMExecuteRequest{OperationId: "add", Action: "backpack.addItem", Params: "1001 2"}, nil); code != 13 {
				t.Fatalf("操作 ID 冲突返回 %d，预期 13", code)
			}
			gm("too-many", "backpack.removeItem", "1001 101", api.GMResult_GM_RESULT_REJECTED)
			count(1001, 100)
			gm("remove", "backpack.removeItem", "1001 99", api.GMResult_GM_RESULT_OK)
			gm("remove", "backpack.removeItem", "1001 99", api.GMResult_GM_RESULT_OK)
			count(1001, 1)
			gm("remove-last", "backpack.removeItem", "1001 1", api.GMResult_GM_RESULT_OK)
			count(1001, 0)
		})
	}
}
