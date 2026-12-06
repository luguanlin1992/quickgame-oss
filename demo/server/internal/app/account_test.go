package app

import (
	"bytes"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	gamev1 "pj0.local/server/gen/game/v1"
)

func TestWebSocketLoginAndCreateRole(t *testing.T) {
	url := testWebSocketServer(t)
	quick := testWebSocket(t, url)
	password := testWebSocket(t, url)
	retry := testWebSocket(t, url)
	reconnect := testWebSocket(t, url)

	type response interface {
		proto.Message
		GetResult() gamev1.AccountResult
		GetRoleName() string
	}
	check := func(res *gamev1.Envelope, body response, wantResult gamev1.AccountResult, wantRole string) {
		t.Helper()
		if res.Code != 0 {
			t.Fatalf("预期业务响应，收到信封错误码 %d", res.Code)
		}
		if err := proto.Unmarshal(res.Body, body); err != nil {
			t.Fatal(err)
		}
		if got := body.GetResult(); got != wantResult {
			t.Fatalf("业务结果 = %d，预期 %v", got, wantResult)
		}
		if got := body.GetRoleName(); got != wantRole {
			t.Fatalf("角色名 = %q，预期 %q", got, wantRole)
		}
	}
	encode := func(body proto.Message) []byte {
		t.Helper()
		b, err := proto.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	quickRequest := encode(&gamev1.QuickLoginRequest{Username: " 测试用户 "})
	passwordRequest := encode(&gamev1.PasswordLoginRequest{Username: "测试用户", Password: "secret"})
	roleRequest := encode(&gamev1.CreateRoleRequest{Name: " 小鹿 ", OperationId: "role-1"})
	check(quick(1, gamev1.CommandCreateRole, roleRequest), new(gamev1.CreateRoleResponse), gamev1.AccountResult_ACCOUNT_RESULT_LOGIN_REQUIRED, "")
	check(quick(2, gamev1.CommandQuickLogin, nil), new(gamev1.QuickLoginResponse), gamev1.AccountResult_ACCOUNT_RESULT_INVALID_USERNAME, "")
	check(quick(3, gamev1.CommandQuickLogin, quickRequest), new(gamev1.QuickLoginResponse), gamev1.AccountResult_ACCOUNT_RESULT_OK, "")
	check(quick(4, gamev1.CommandCreateRole, encode(&gamev1.CreateRoleRequest{OperationId: "invalid-name"})), new(gamev1.CreateRoleResponse), gamev1.AccountResult_ACCOUNT_RESULT_INVALID_ROLE_NAME, "")
	check(quick(5, gamev1.CommandCreateRole, roleRequest), new(gamev1.CreateRoleResponse), gamev1.AccountResult_ACCOUNT_RESULT_OK, "小鹿")
	check(quick(6, gamev1.CommandCreateRole, encode(&gamev1.CreateRoleRequest{Name: "另一个角色", OperationId: "role-2"})), new(gamev1.CreateRoleResponse), gamev1.AccountResult_ACCOUNT_RESULT_ROLE_EXISTS, "小鹿")
	check(quick(7, gamev1.CommandPasswordLogin, passwordRequest), new(gamev1.PasswordLoginResponse), gamev1.AccountResult_ACCOUNT_RESULT_ALREADY_LOGGED_IN, "")

	check(password(1, gamev1.CommandPasswordLogin, encode(&gamev1.PasswordLoginRequest{Username: "测试用户", Password: strings.Repeat("密", 25)})), new(gamev1.PasswordLoginResponse), gamev1.AccountResult_ACCOUNT_RESULT_INVALID_PASSWORD, "")
	check(password(2, gamev1.CommandPasswordLogin, passwordRequest), new(gamev1.PasswordLoginResponse), gamev1.AccountResult_ACCOUNT_RESULT_OK, "")
	check(password(3, gamev1.CommandCreateRole, encode(&gamev1.CreateRoleRequest{Name: "旅人", OperationId: "role-1"})), new(gamev1.CreateRoleResponse), gamev1.AccountResult_ACCOUNT_RESULT_OK, "旅人")

	check(retry(1, gamev1.CommandPasswordLogin, encode(&gamev1.PasswordLoginRequest{Username: "测试用户", Password: "incorrect"})), new(gamev1.PasswordLoginResponse), gamev1.AccountResult_ACCOUNT_RESULT_WRONG_PASSWORD, "")
	check(retry(2, gamev1.CommandCreateRole, roleRequest), new(gamev1.CreateRoleResponse), gamev1.AccountResult_ACCOUNT_RESULT_LOGIN_REQUIRED, "")
	check(retry(3, gamev1.CommandPasswordLogin, passwordRequest), new(gamev1.PasswordLoginResponse), gamev1.AccountResult_ACCOUNT_RESULT_OK, "旅人")
	check(reconnect(1, gamev1.CommandQuickLogin, quickRequest), new(gamev1.QuickLoginResponse), gamev1.AccountResult_ACCOUNT_RESULT_OK, "小鹿")
}

func TestCreateRoleOperationReplay(t *testing.T) {
	send := testWebSocket(t, testWebSocketServer(t))
	login, err := proto.Marshal(&gamev1.QuickLoginRequest{Username: "幂等测试"})
	if err != nil {
		t.Fatal(err)
	}
	if reply := send(1, gamev1.CommandQuickLogin, login); reply.Code != 0 {
		t.Fatal(reply)
	}
	request := func(name string) []byte {
		t.Helper()
		body, err := proto.Marshal(&gamev1.CreateRoleRequest{Name: name, OperationId: "role-1"})
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	if reply := send(2, gamev1.CommandCreateRole, nil); reply.Code != 1 {
		t.Fatalf("已登录的建角请求必须包含有效操作 ID，收到 %v", reply)
	}
	first := send(3, gamev1.CommandCreateRole, request("小鹿"))
	replay := send(4, gamev1.CommandCreateRole, request("小鹿"))
	if first.Code != 0 || replay.Code != 0 || !bytes.Equal(first.Body, replay.Body) {
		t.Fatalf("建角重试应重放原响应，首次 %v，重试 %v", first, replay)
	}
	if conflict := send(5, gamev1.CommandCreateRole, request("旅人")); conflict.Code != 13 {
		t.Fatalf("同一操作 ID 携带不同请求应返回 OPERATION_CONFLICT，收到 %v", conflict)
	}
}
