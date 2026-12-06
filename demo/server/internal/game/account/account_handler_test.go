package account

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"testing"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/models"
)

type memoryEntity struct {
	raw   []byte
	found bool
}

func (m *memoryEntity) Load(context.Context, entity.Schema) ([]byte, bool, error) {
	return append([]byte(nil), m.raw...), m.found, nil
}
func (m *memoryEntity) Save(_ context.Context, _ entity.Schema, data []byte) error {
	m.raw = append([]byte(nil), data...)
	m.found = true
	return nil
}

func TestAccountLogsAndStagesRoleLogOnce(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	ctx := t.Context()
	store := state.NewMemoryAccounts()
	accounts := state.NewAccounts(store)
	transient := &state.Player{Accounts: accounts}
	if _, err := QuickLogin(ctx, transient, &api.QuickLoginRequest{Username: " 测试用户 "}); err != nil {
		t.Fatal(err)
	}

	registry := new(entity.Registry)
	if err := models.RegisterEntities(registry); err != nil {
		t.Fatal(err)
	}
	backend := new(memoryEntity)
	effects := notification.NewRegistry(1024)
	if err := effects.Register(RoleCreatedNotification, wrapperspb.String("")); err != nil {
		t.Fatal(err)
	}
	effects.Freeze()
	playerKey := ownership.Key{RealmID: state.RealmID, PlayerID: transient.PlayerID}
	firstCtx, firstScope := notification.NewScope(ctx, effects, 2, 1024)
	firstCtx = notification.WithPlayer(firstCtx, playerKey)
	session := entity.NewSession(firstCtx, registry, backend, false)
	p := &state.Player{Entities: session}
	response, err := CreateRole(firstCtx, p, &api.CreateRoleRequest{Name: " 小鹿 ", OperationId: "role-1"})
	if err != nil {
		t.Fatal(err)
	}
	if response.RoleName != "小鹿" || session.Flush() != nil {
		t.Fatalf("角色实体未更新: %+v", response)
	}
	deferred := firstScope.Seal(true)
	if len(deferred) != 1 || deferred[0].Message.Command != RoleCreatedNotification {
		t.Fatalf("新角色通知未暂存: %+v", deferred)
	}
	name := new(wrapperspb.StringValue)
	if err := proto.Unmarshal(deferred[0].Message.Body, name); err != nil || name.Value != "小鹿" {
		t.Fatalf("通知正文 = %+v, err=%v", name, err)
	}

	replayCtx, replayScope := notification.NewScope(ctx, effects, 2, 1024)
	replayCtx = notification.WithPlayer(replayCtx, playerKey)
	replaySession := entity.NewSession(replayCtx, registry, backend, false)
	replayed, err := CreateRole(replayCtx, &state.Player{Entities: replaySession}, &api.CreateRoleRequest{Name: "另一个角色", OperationId: "role-2"})
	if err != nil {
		t.Fatal(err)
	}
	if replayed.Result != api.AccountResult_ACCOUNT_RESULT_ROLE_EXISTS || replayed.RoleName != "小鹿" || len(replayScope.Seal(true)) != 0 {
		t.Fatalf("已有角色不应再暂存日志: %+v", replayed)
	}

	for _, password := range []string{"test-secret", "wrong-secret", "test-secret"} {
		loginPlayer := &state.Player{Accounts: accounts}
		if _, err := PasswordLogin(ctx, loginPlayer, &api.PasswordLoginRequest{Username: "测试用户", Password: password}); err != nil {
			t.Fatal(err)
		}
	}
	type event struct {
		Message        string `json:"msg"`
		Level          string `json:"level"`
		Username       string `json:"username"`
		LoginMethod    string `json:"login_method"`
		AccountCreated bool   `json:"account_created"`
	}
	var got []event
	decoder := json.NewDecoder(&output)
	for decoder.More() {
		var entry event
		if err := decoder.Decode(&entry); err != nil {
			t.Fatal(err)
		}
		got = append(got, entry)
	}
	want := []event{
		{Message: "账号登录成功", Level: "INFO", Username: "测试用户", LoginMethod: "quick", AccountCreated: true},
		{Message: "账号登录成功", Level: "INFO", Username: "测试用户", LoginMethod: "password", AccountCreated: true},
		{Message: "账号登录成功", Level: "INFO", Username: "测试用户", LoginMethod: "password"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("业务日志 = %+v，预期 %+v", got, want)
	}
}
