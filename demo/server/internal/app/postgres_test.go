package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"maps"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/protobuf/proto"

	gamev1 "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/internal/platform/config"
	"pj0.local/server/internal/projectmigration"
	"pj0.local/server/internal/storage/postgres"
)

func TestPostgresAccountSurvivesRestart(t *testing.T) {
	databaseURL := os.Getenv("PJ0_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("设置 PJ0_TEST_DATABASE_URL 以使用独立的 PostgreSQL 测试库")
	}
	dsn, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal("PJ0_TEST_DATABASE_URL 无效")
	}
	admin, err := pgx.Connect(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"pj0_test_" + strings.ToLower(rand.Text())}.Sanitize()
	if _, err := admin.Exec(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		defer admin.Close(ctx)
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	q := dsn.Query()
	q.Set("search_path", schema)
	dsn.RawQuery = q.Encode()
	databaseURL = dsn.String()

	// 模拟升级前的表结构，校验迁移保留密码与角色。
	legacy, err := pgx.Connect(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close(context.Background())
	if _, err := legacy.Exec(t.Context(), `
		CREATE TABLE pj0_accounts (
			username text COLLATE "C" NOT NULL,
			password_login boolean NOT NULL,
			password_hash bytea,
			role_name text NOT NULL DEFAULT '',
			PRIMARY KEY (username, password_login)
		)`); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("legacy-secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(t.Context(), "INSERT INTO pj0_accounts VALUES ($1, true, $2, $3)", "旧账号", hash, "旧角色"); err != nil {
		t.Fatal(err)
	}
	legacyResponse, err := proto.Marshal(&gamev1.CreateRoleResponse{RoleName: "旧角色"})
	if err != nil {
		t.Fatal(err)
	}
	legacyRequest, err := proto.Marshal(&gamev1.CreateRoleRequest{Name: "旧角色", OperationId: "legacy-create"})
	if err != nil {
		t.Fatal(err)
	}
	legacyDigest := sha256.Sum256(legacyRequest)
	if err := postgres.Migrate(t.Context(), databaseURL); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(t.Context(), `INSERT INTO pj0_player_operations
		(player_id,command,operation_id,request_digest,response,config_version)
		SELECT player_id,$1,$2,$3,$4,$5 FROM pj0_accounts WHERE username=$6 AND password_login`,
		gamev1.CommandCreateRole, "legacy-create", legacyDigest[:], legacyResponse, "legacy-config", "旧账号"); err != nil {
		t.Fatal(err)
	}
	if application, err := Open(t.Context(), config.Config{DatabaseURL: databaseURL, ConfigDir: "../../../config/json"}); err == nil {
		_ = application.Shutdown(context.Background())
		t.Fatal("未迁移时启动应失败")
	} else if !strings.Contains(err.Error(), "migration") {
		t.Fatalf("预期迁移校验失败，实际错误：%v", err)
	}
	for range 2 {
		if err := postgres.Migrate(t.Context(), databaseURL); err != nil {
			t.Fatal(err)
		}
	}
	sharedPool, err := pgxpool.New(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := projectmigration.Migrate(t.Context(), sharedPool); err != nil {
		t.Fatal(err)
	}
	if err := projectmigration.Migrate(t.Context(), sharedPool); err != nil {
		t.Fatal(err)
	}
	var migratedName string
	if err := sharedPool.QueryRow(t.Context(), `SELECT p.role_name FROM player_profiles p JOIN pj0_accounts a USING (player_id) WHERE a.username=$1 AND a.password_login`, "旧账号").Scan(&migratedName); err != nil || migratedName != "旧角色" {
		t.Fatalf("角色回填不匹配: name=%q err=%v", migratedName, err)
	}
	var migratedDigest, migratedResponse []byte
	var migratedVersion string
	if err := sharedPool.QueryRow(t.Context(), `SELECT request_digest,response,config_version FROM game_operations WHERE player_id=(SELECT player_id FROM pj0_accounts WHERE username=$1 AND password_login) AND operation_id=$2`, "旧账号", "legacy-create").Scan(&migratedDigest, &migratedResponse, &migratedVersion); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(migratedDigest, legacyDigest[:]) || !bytes.Equal(migratedResponse, legacyResponse) || migratedVersion != "legacy-config" {
		t.Fatalf("历史幂等记录未逐字节保留")
	}
	// 用超过浮点精确整数范围的 ID 验证账号和实体共享同一个完整整数键。
	const firstNewPlayerID int64 = 9007199254740993
	if _, err := sharedPool.Exec(t.Context(), `SELECT setval(pg_get_serial_sequence('pj0_accounts','player_id'), $1, false)`, firstNewPlayerID); err != nil {
		t.Fatal(err)
	}
	sharedPool.Close()
	startWithConfig := func(t *testing.T, configDir string, configure ...func(*player.Options[state.Player])) func(uint64, uint32, []byte) *gamev1.Envelope {
		t.Helper()
		application, err := open(t.Context(), config.Config{DatabaseURL: databaseURL, ConfigDir: configDir, GMEnabled: true}, nil, configure...)
		if err != nil {
			t.Fatal(err)
		}
		if err := application.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = application.Shutdown(context.Background()) })
		return testWebSocket(t, "ws://"+application.WebSocketAddr().String()+"/ws")
	}
	start := func(t *testing.T, configure ...func(*player.Options[state.Player])) func(uint64, uint32, []byte) *gamev1.Envelope {
		t.Helper()
		return startWithConfig(t, "../../../config/json", configure...)
	}
	send := func(t *testing.T, client func(uint64, uint32, []byte) *gamev1.Envelope, id uint64, command uint32, req, res proto.Message) {
		t.Helper()
		body, err := proto.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		reply := client(id, command, body)
		if reply.Code != 0 {
			t.Fatalf("命令 %d 返回信封错误码 %d", command, reply.Code)
		}
		if err := proto.Unmarshal(reply.Body, res); err != nil {
			t.Fatal(err)
		}
	}
	username := rand.Text()
	login := &gamev1.PasswordLoginRequest{Username: username, Password: "secret"}
	expand := &gamev1.ExpandBackpackRequest{OperationId: "first-expansion"}
	var expanded gamev1.ExpandBackpackResponse
	t.Run("创建账号和角色", func(t *testing.T) {
		client := start(t)
		loginResponse := new(gamev1.PasswordLoginResponse)
		send(t, client, 1, gamev1.CommandPasswordLogin, login, loginResponse)
		if loginResponse.Result != gamev1.AccountResult_ACCOUNT_RESULT_OK || loginResponse.RoleName != "" {
			t.Fatal(loginResponse)
		}
		role := new(gamev1.CreateRoleResponse)
		send(t, client, 2, gamev1.CommandCreateRole, &gamev1.CreateRoleRequest{Name: "小鹿", OperationId: "create-role"}, role)
		if role.Result != gamev1.AccountResult_ACCOUNT_RESULT_OK || role.RoleName != "小鹿" {
			t.Fatal(role)
		}
		send(t, client, 3, gamev1.CommandExpandBackpack, expand, &expanded)
		if bag := expanded.GetBackpack(); expanded.Result != gamev1.BackpackResult_BACKPACK_RESULT_OK ||
			bag.GetCapacity() != 25 || bag.GetExpansionLevel() != 1 || len(bag.GetSlots()) != 1 || bag.Slots[0].Quantity != 2 {
			t.Fatalf("首次扩容未增加容量并扣除道具: %v", &expanded)
		}
		// 在服务仍运行时检查提交，避免关闭服务时的刷盘掩盖延迟提交。
		conn, err := pgx.Connect(t.Context(), databaseURL)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(context.Background())
		var playerID int64
		var capacity, level, quantity int32
		err = conn.QueryRow(t.Context(), `
			SELECT player_id, capacity, expansion_level, (slots->'1'->>'quantity')::integer
			FROM player_backpacks
			WHERE realm_id=1 AND player_id=(SELECT player_id FROM pj0_accounts WHERE username=$1 AND password_login)`,
			username).Scan(&playerID, &capacity, &level, &quantity)
		if err != nil || playerID != firstNewPlayerID || capacity != 25 || level != 1 || quantity != 2 {
			t.Fatalf("扩容响应发出前未提交背包: player_id=%d capacity=%d level=%d quantity=%d err=%v", playerID, capacity, level, quantity, err)
		}
	})
	t.Run("启动新服务后读取原角色", func(t *testing.T) {
		pool, err := pgxpool.New(t.Context(), databaseURL)
		if err != nil {
			t.Fatal(err)
		}
		if err := projectmigration.Migrate(t.Context(), pool); err != nil {
			t.Fatal(err)
		}
		var retained string
		if err := pool.QueryRow(t.Context(), `SELECT role_name FROM player_profiles WHERE realm_id=1 AND player_id=(SELECT player_id FROM pj0_accounts WHERE username=$1 AND password_login)`, username).Scan(&retained); err != nil || retained != "小鹿" {
			t.Fatalf("重复迁移覆盖或丢失了新角色: %q, err=%v", retained, err)
		}
		pool.Close()
		client := start(t)
		wrongPassword := new(gamev1.PasswordLoginResponse)
		send(t, client, 1, gamev1.CommandPasswordLogin, &gamev1.PasswordLoginRequest{
			Username: username, Password: "wrong",
		}, wrongPassword)
		if wrongPassword.Result != gamev1.AccountResult_ACCOUNT_RESULT_WRONG_PASSWORD {
			t.Fatal(wrongPassword)
		}
		recovered := new(gamev1.PasswordLoginResponse)
		send(t, client, 2, gamev1.CommandPasswordLogin, login, recovered)
		if recovered.Result != gamev1.AccountResult_ACCOUNT_RESULT_OK || recovered.RoleName != "小鹿" {
			t.Fatal(recovered)
		}
		replayed := new(gamev1.CreateRoleResponse)
		send(t, client, 3, gamev1.CommandCreateRole, &gamev1.CreateRoleRequest{Name: "小鹿", OperationId: "create-role"}, replayed)
		if replayed.Result != gamev1.AccountResult_ACCOUNT_RESULT_OK || replayed.RoleName != "小鹿" {
			t.Fatal(replayed)
		}
		conflicting, err := proto.Marshal(&gamev1.CreateRoleRequest{Name: "旅人", OperationId: "create-role"})
		if err != nil {
			t.Fatal(err)
		}
		if conflict := client(4, gamev1.CommandCreateRole, conflicting); conflict.Code != 13 {
			t.Fatal(conflict)
		}
		existing := new(gamev1.CreateRoleResponse)
		send(t, client, 5, gamev1.CommandCreateRole, &gamev1.CreateRoleRequest{Name: "旅人", OperationId: "another-role"}, existing)
		if existing.Result != gamev1.AccountResult_ACCOUNT_RESULT_ROLE_EXISTS || existing.RoleName != "小鹿" {
			t.Fatal(existing)
		}
		bag := new(gamev1.GetBackpackResponse)
		send(t, client, 6, gamev1.CommandGetBackpack, new(gamev1.GetBackpackRequest), bag)
		if bag.Result != gamev1.BackpackResult_BACKPACK_RESULT_OK || !proto.Equal(bag.Backpack, expanded.Backpack) {
			t.Fatalf("服务重启后背包状态不一致: %v", bag)
		}
		replayedExpansion := new(gamev1.ExpandBackpackResponse)
		send(t, client, 7, gamev1.CommandExpandBackpack, expand, replayedExpansion)
		if !proto.Equal(replayedExpansion, &expanded) {
			t.Fatalf("服务重启后未重放首次扩容结果: %v", replayedExpansion)
		}
		quick := start(t)
		quickLogin := new(gamev1.QuickLoginResponse)
		send(t, quick, 1, gamev1.CommandQuickLogin, &gamev1.QuickLoginRequest{Username: username}, quickLogin)
		if quickLogin.Result != gamev1.AccountResult_ACCOUNT_RESULT_OK || quickLogin.RoleName != "" {
			t.Fatal(quickLogin)
		}
	})
	t.Run("主线通关进度和装备跨重启保存", func(t *testing.T) {
		login := &gamev1.QuickLoginRequest{Username: rand.Text()}
		clear := &gamev1.ClearCampaignStageRequest{OperationId: "first-clear", StageId: 1}
		var original gamev1.ClearCampaignStageResponse
		var upgraded gamev1.GrowEquipmentResponse
		var upgrade *gamev1.GrowEquipmentRequest
		t.Run("通关首关并培养装备", func(t *testing.T) {
			client := start(t)
			send(t, client, 1, gamev1.CommandQuickLogin, login, new(gamev1.QuickLoginResponse))
			send(t, client, 2, gamev1.CommandCreateRole, &gamev1.CreateRoleRequest{Name: "主线测试", OperationId: "role"}, new(gamev1.CreateRoleResponse))
			send(t, client, 3, gamev1.CommandClearCampaignStage, clear, &original)
			if original.Result != gamev1.CampaignResult_CAMPAIGN_RESULT_OK || original.HighestCleared != 1 {
				t.Fatalf("通关响应: %v", &original)
			}
			bag := new(gamev1.GetBackpackResponse)
			send(t, client, 4, gamev1.CommandGetBackpack, new(gamev1.GetBackpackRequest), bag)
			var sword *gamev1.BackpackSlot
			for _, slot := range bag.GetBackpack().GetSlots() {
				if slot.ItemId == 1004 {
					sword = slot
				}
			}
			if sword == nil {
				t.Fatal("首关奖励缺少木剑")
			}
			equip := new(gamev1.ChangeEquipmentResponse)
			send(t, client, 5, gamev1.CommandChangeEquipment, &gamev1.ChangeEquipmentRequest{
				OperationId: "equip-first-sword", EquipmentSlot: "weapon", Source: sword,
			}, equip)
			if equip.Result != gamev1.BackpackResult_BACKPACK_RESULT_OK || len(equip.Equipment) != 1 {
				t.Fatalf("穿戴首关奖励失败: %v", equip)
			}
			merge := new(gamev1.GrowEquipmentResponse)
			send(t, client, 6, gamev1.CommandGrowEquipment, &gamev1.GrowEquipmentRequest{
				OperationId: "merge-sword", Action: gamev1.EquipmentGrowthAction_EQUIPMENT_GROWTH_ACTION_MERGE,
				Target: &gamev1.GrowEquipmentRequest_Equipped{Equipped: equip.Equipment[0]},
			}, merge)
			if merge.Result != gamev1.BackpackResult_BACKPACK_RESULT_OK || len(merge.Equipment) != 1 {
				t.Fatalf("合成失败: %v", merge)
			}
			upgrade = &gamev1.GrowEquipmentRequest{
				OperationId: "upgrade-sword", Action: gamev1.EquipmentGrowthAction_EQUIPMENT_GROWTH_ACTION_UPGRADE,
				Target: &gamev1.GrowEquipmentRequest_Equipped{Equipped: merge.Equipment[0]},
			}
			send(t, client, 7, gamev1.CommandGrowEquipment, upgrade, &upgraded)
			if upgraded.Result != gamev1.BackpackResult_BACKPACK_RESULT_OK {
				t.Fatalf("强化失败: %v", &upgraded)
			}
		})
		t.Run("重启后读取和重放", func(t *testing.T) {
			client := start(t)
			send(t, client, 1, gamev1.CommandQuickLogin, login, new(gamev1.QuickLoginResponse))
			progress := new(gamev1.GetCampaignProgressResponse)
			send(t, client, 2, gamev1.CommandGetCampaignProgress, new(gamev1.GetCampaignProgressRequest), progress)
			if progress.Result != gamev1.CampaignResult_CAMPAIGN_RESULT_OK || progress.HighestCleared != 1 {
				t.Fatalf("重启后的主线进度: %v", progress)
			}
			replay := new(gamev1.ClearCampaignStageResponse)
			send(t, client, 3, gamev1.CommandClearCampaignStage, clear, replay)
			if !proto.Equal(replay, &original) {
				t.Fatalf("重启后的通关重放: %v", replay)
			}
			bag := new(gamev1.GetBackpackResponse)
			send(t, client, 4, gamev1.CommandGetBackpack, new(gamev1.GetBackpackRequest), bag)
			if !proto.Equal(bag.Backpack, upgraded.Backpack) || len(bag.Equipment) != 1 ||
				!proto.Equal(bag.Equipment[0], upgraded.Equipment[0]) {
				t.Fatalf("重启后装备和材料应与强化响应相同: %v", bag)
			}
			battle := new(gamev1.StartCampaignBattleResponse)
			send(t, client, 5, gamev1.CommandStartCampaignBattle, &gamev1.StartCampaignBattleRequest{OperationId: "start-stage-2", StageId: 2}, battle)
			if battle.GetSetup().GetInitialAttributes()[2] != 35 || bag.Equipment[0].GetGrowth().GetLevel() != 2 ||
				bag.Equipment[0].GetGrowth().GetQuality() != 2 {
				t.Fatalf("重启后装备未生效: 装备 %v，开战 %v", bag.Equipment, battle)
			}
			growthReplay := new(gamev1.GrowEquipmentResponse)
			send(t, client, 6, gamev1.CommandGrowEquipment, upgrade, growthReplay)
			if !proto.Equal(growthReplay, &upgraded) {
				t.Fatalf("重启后的成长请求应重放原结果: %v", growthReplay)
			}
			send(t, client, 7, gamev1.CommandClearCampaignStage, &gamev1.ClearCampaignStageRequest{OperationId: "repeat-clear", StageId: 1}, replay)
			if len(replay.Rewards) != 0 {
				t.Fatalf("重启后重复发放工坊补给: %v", replay)
			}
		})
	})
	t.Run("旧主线存档只补领工坊奖励", func(t *testing.T) {
		login := &gamev1.QuickLoginRequest{Username: rand.Text()}
		t.Run("创建角色", func(t *testing.T) {
			client := start(t)
			send(t, client, 1, gamev1.CommandQuickLogin, login, new(gamev1.QuickLoginResponse))
			send(t, client, 2, gamev1.CommandCreateRole, &gamev1.CreateRoleRequest{
				Name: "老特工", OperationId: "role",
			}, new(gamev1.CreateRoleResponse))
		})
		// 模拟迁移前已首通且已穿戴木剑的角色，新列沿用迁移默认值。
		var playerID int64
		if err := legacy.QueryRow(t.Context(), "SELECT player_id FROM pj0_accounts WHERE username=$1 AND NOT password_login", login.Username).Scan(&playerID); err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(t.Context(), `INSERT INTO player_campaign_progress (realm_id,player_id,highest_cleared) VALUES (1,$1,1)`, playerID); err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(t.Context(), `INSERT INTO player_equipment (realm_id,player_id,slots) VALUES (1,$1,'{"weapon":1004}')`, playerID); err != nil {
			t.Fatal(err)
		}
		client := start(t)
		send(t, client, 1, gamev1.CommandQuickLogin, login, new(gamev1.QuickLoginResponse))
		bag := new(gamev1.GetBackpackResponse)
		send(t, client, 2, gamev1.CommandGetBackpack, new(gamev1.GetBackpackRequest), bag)
		if len(bag.Equipment) != 1 || bag.Equipment[0].GetGrowth().GetLevel() != 1 || bag.Equipment[0].GetGrowth().GetQuality() != 1 {
			t.Fatalf("旧装备应按普通 1 级读取: %v", bag.Equipment)
		}
		out := new(gamev1.ClearCampaignStageResponse)
		send(t, client, 3, gamev1.CommandClearCampaignStage, &gamev1.ClearCampaignStageRequest{OperationId: "catch-up", StageId: 1}, out)
		if out.Result != gamev1.CampaignResult_CAMPAIGN_RESULT_OK || out.HighestCleared != 1 ||
			len(out.Rewards) != 2 || out.Rewards[0].ItemId != 1004 || out.Rewards[0].Quantity != 4 ||
			out.Rewards[1].ItemId != 1009 || out.Rewards[1].Quantity != 8 {
			t.Fatalf("旧档补领时只应发放工坊补给: %v", out)
		}
		send(t, client, 4, gamev1.CommandClearCampaignStage, &gamev1.ClearCampaignStageRequest{OperationId: "catch-up-again", StageId: 1}, out)
		if len(out.Rewards) != 0 {
			t.Fatalf("旧档补给只能领取一次: %v", out)
		}
	})
	t.Run("战斗凭证与重打奖励跨重启保存", func(t *testing.T) {
		const minimumRunTime = 10 * time.Millisecond
		configDir := campaignConfigWithShortFirstStage(t, minimumRunTime)
		login := &gamev1.QuickLoginRequest{Username: rand.Text()}
		settlement := &gamev1.ClearCampaignStageRequest{OperationId: "repeat-clear", StageId: 1}
		settled := new(gamev1.ClearCampaignStageResponse)
		if !t.Run("开战后关闭服务", func(t *testing.T) {
			client := startWithConfig(t, configDir)
			send(t, client, 1, gamev1.CommandQuickLogin, login, new(gamev1.QuickLoginResponse))
			send(t, client, 2, gamev1.CommandCreateRole, &gamev1.CreateRoleRequest{Name: "重打测试", OperationId: "role"}, new(gamev1.CreateRoleResponse))
			first := new(gamev1.ClearCampaignStageResponse)
			send(t, client, 3, gamev1.CommandClearCampaignStage, &gamev1.ClearCampaignStageRequest{OperationId: "first-clear", StageId: 1}, first)
			if first.GetHighestCleared() != 1 {
				t.Fatal(first)
			}
			battle := new(gamev1.StartCampaignBattleResponse)
			send(t, client, 4, gamev1.CommandStartCampaignBattle, &gamev1.StartCampaignBattleRequest{OperationId: "repeat-start", StageId: 1}, battle)
			if battle.GetResult() != gamev1.CampaignResult_CAMPAIGN_RESULT_OK || battle.GetRunId() == "" {
				t.Fatal(battle)
			}
			settlement.RunId = battle.GetRunId()
		}) {
			return
		}
		time.Sleep(minimumRunTime)
		if !t.Run("重启后结算原凭证", func(t *testing.T) {
			client := startWithConfig(t, configDir)
			send(t, client, 1, gamev1.CommandQuickLogin, login, new(gamev1.QuickLoginResponse))
			send(t, client, 2, gamev1.CommandClearCampaignStage, settlement, settled)
			got := make(map[int32]int32)
			for _, reward := range settled.GetRewards() {
				got[reward.GetItemId()] = reward.GetQuantity()
			}
			if want := map[int32]int32{1002: 30, 1009: 2}; settled.GetResult() != gamev1.CampaignResult_CAMPAIGN_RESULT_OK || !maps.Equal(got, want) {
				t.Fatalf("凭证跨重启结算结果 %v，奖励预期 %v", settled, want)
			}
		}) {
			return
		}
		t.Run("再次重启后奖励仍只入账一次", func(t *testing.T) {
			client := startWithConfig(t, configDir)
			send(t, client, 1, gamev1.CommandQuickLogin, login, new(gamev1.QuickLoginResponse))
			out := new(gamev1.ClearCampaignStageResponse)
			send(t, client, 2, gamev1.CommandClearCampaignStage, settlement, out)
			if !proto.Equal(out, settled) {
				t.Fatalf("重启后未重放原结算: %v", out)
			}
			newOperation := proto.CloneOf(settlement)
			newOperation.OperationId = "repeat-clear-again"
			send(t, client, 3, gamev1.CommandClearCampaignStage, newOperation, out)
			if out.GetResult() != gamev1.CampaignResult_CAMPAIGN_RESULT_INVALID_RUN {
				t.Fatalf("已核销的凭证仍可再次结算: %v", out)
			}
			bag := new(gamev1.GetBackpackResponse)
			send(t, client, 4, gamev1.CommandGetBackpack, new(gamev1.GetBackpackRequest), bag)
			got := make(map[int32]int32)
			for _, slot := range bag.GetBackpack().GetSlots() {
				got[slot.GetItemId()] += slot.GetQuantity()
			}
			if want := map[int32]int32{1001: 2, 1002: 130, 1003: 3, 1004: 5, 1009: 10}; !maps.Equal(got, want) {
				t.Fatalf("重启后的背包道具 %v，预期 %v", got, want)
			}
		})
	})
	t.Run("移动和整理背包定时写回", func(t *testing.T) {
		client := start(t, func(o *player.Options[state.Player]) {
			o.Writeback = &player.WritebackOptions{Interval: 2 * time.Second}
		})
		username := rand.Text()
		send(t, client, 1, gamev1.CommandQuickLogin, &gamev1.QuickLoginRequest{Username: username}, new(gamev1.QuickLoginResponse))
		send(t, client, 2, gamev1.CommandCreateRole, &gamev1.CreateRoleRequest{Name: "整理测试", OperationId: "reorder-role"}, new(gamev1.CreateRoleResponse))

		moved := new(gamev1.MoveBackpackSlotResponse)
		send(t, client, 3, gamev1.CommandMoveBackpackSlot, &gamev1.MoveBackpackSlotRequest{
			OperationId: "reorder-move",
			Source:      &gamev1.BackpackSlot{Slot: 1, ItemId: 1003, Quantity: 3},
			Target:      &gamev1.BackpackSlot{Slot: 5},
		}, moved)
		current := new(gamev1.GetBackpackResponse)
		send(t, client, 4, gamev1.CommandGetBackpack, new(gamev1.GetBackpackRequest), current)
		if slots := current.GetBackpack().GetSlots(); len(slots) != 1 || slots[0].Slot != 5 {
			t.Fatalf("移动后应立即读取到新格子: %v", current)
		}
		organized := new(gamev1.OrganizeBackpackResponse)
		send(t, client, 5, gamev1.CommandOrganizeBackpack, &gamev1.OrganizeBackpackRequest{OperationId: "reorder-organize"}, organized)
		if slots := organized.GetBackpack().GetSlots(); len(slots) != 1 || slots[0].Slot != 1 {
			t.Fatalf("整理响应应立即返回整理后的格子: %v", organized)
		}

		var playerID int64
		if err := legacy.QueryRow(t.Context(), `SELECT player_id FROM pj0_accounts WHERE username=$1 AND NOT password_login`, username).Scan(&playerID); err != nil {
			t.Fatal(err)
		}
		countOperations := func() int {
			t.Helper()
			var count int
			err := legacy.QueryRow(t.Context(), `
				SELECT count(*) FROM game_operations
				WHERE realm_id=1 AND player_id=$1 AND command IN ($2,$3)`,
				playerID, gamev1.CommandMoveBackpackSlot, gamev1.CommandOrganizeBackpack).Scan(&count)
			if err != nil {
				t.Fatal(err)
			}
			return count
		}
		if count := countOperations(); count != 0 {
			t.Fatalf("定时写回前已有 %d 条格子操作入库", count)
		}
		deadline := time.Now().Add(5 * time.Second)
		for countOperations() != 2 {
			if time.Now().After(deadline) {
				t.Fatal("定时任务未保存移动和整理操作")
			}
			time.Sleep(20 * time.Millisecond)
		}
		var quantity int32
		err := legacy.QueryRow(t.Context(), `
			SELECT (slots->'1'->>'quantity')::integer FROM player_backpacks
			WHERE realm_id=1 AND player_id=$1`, playerID).Scan(&quantity)
		if err != nil || quantity != 3 {
			t.Fatalf("定时写回后第 1 格数量为 %d，错误 %v", quantity, err)
		}
	})
	t.Run("背包 GM 的空响应可提交和重放", func(t *testing.T) {
		login := &gamev1.QuickLoginRequest{Username: rand.Text()}
		add := &gamev1.GMExecuteRequest{OperationId: "gm-add", Action: "backpack.addItem", Params: "1001 5"}
		remove := &gamev1.GMExecuteRequest{OperationId: "gm-remove", Action: "backpack.removeItem", Params: "1001 2"}
		sendGM := func(t *testing.T, client func(uint64, uint32, []byte) *gamev1.Envelope, id uint64, req *gamev1.GMExecuteRequest) {
			t.Helper()
			response := new(gamev1.GMExecuteResponse)
			send(t, client, id, gamev1.CommandGMExecute, req, response)
			if response.Result != gamev1.GMResult_GM_RESULT_OK {
				t.Fatalf("GM 操作失败: %v", response)
			}
		}
		t.Run("提交增删和空响应", func(t *testing.T) {
			client := start(t)
			send(t, client, 1, gamev1.CommandQuickLogin, login, new(gamev1.QuickLoginResponse))
			send(t, client, 2, gamev1.CommandCreateRole, &gamev1.CreateRoleRequest{Name: "GM 测试", OperationId: "gm-role"}, new(gamev1.CreateRoleResponse))
			sendGM(t, client, 3, add)
			sendGM(t, client, 4, remove)
			var count int
			err := legacy.QueryRow(t.Context(), `
				SELECT count(*) FROM game_operations
				WHERE command=$1 AND operation_id IN ($2,$3) AND octet_length(response)=0`,
				gamev1.CommandGMExecute, add.OperationId, remove.OperationId).Scan(&count)
			if err != nil || count != 2 {
				t.Fatalf("应保存两条零字节响应，实际 %d，错误 %v", count, err)
			}
		})
		t.Run("重启后幂等重放", func(t *testing.T) {
			client := start(t)
			send(t, client, 1, gamev1.CommandQuickLogin, login, new(gamev1.QuickLoginResponse))
			sendGM(t, client, 2, add)
			sendGM(t, client, 3, remove)
			bag := new(gamev1.GetBackpackResponse)
			send(t, client, 4, gamev1.CommandGetBackpack, new(gamev1.GetBackpackRequest), bag)
			var quantity int32
			for _, slot := range bag.GetBackpack().GetSlots() {
				if slot.GetItemId() == 1001 {
					quantity += slot.GetQuantity()
				}
			}
			if bag.Result != gamev1.BackpackResult_BACKPACK_RESULT_OK || quantity != 3 {
				t.Fatalf("重放后道具数量应为 3，实际背包 %v", bag)
			}
		})
	})
	t.Run("迁移后仍可登录旧账号", func(t *testing.T) {
		client := start(t)
		response := new(gamev1.PasswordLoginResponse)
		send(t, client, 1, gamev1.CommandPasswordLogin, &gamev1.PasswordLoginRequest{
			Username: "旧账号", Password: "legacy-secret",
		}, response)
		if response.Result != gamev1.AccountResult_ACCOUNT_RESULT_OK || response.RoleName != "旧角色" {
			t.Fatal(response)
		}
		replay := new(gamev1.CreateRoleResponse)
		send(t, client, 2, gamev1.CommandCreateRole, &gamev1.CreateRoleRequest{Name: "旧角色", OperationId: "legacy-create"}, replay)
		if replay.RoleName != "旧角色" || replay.Result != gamev1.AccountResult_ACCOUNT_RESULT_OK {
			t.Fatal(replay)
		}
		conflict, err := proto.Marshal(&gamev1.CreateRoleRequest{Name: "另一个名字", OperationId: "legacy-create"})
		if err != nil {
			t.Fatal(err)
		}
		if res := client(3, gamev1.CommandCreateRole, conflict); res.Code != 13 {
			t.Fatalf("旧操作 ID 的不同请求应冲突: %v", res)
		}
		initial := new(gamev1.GetBackpackResponse)
		send(t, client, 4, gamev1.CommandGetBackpack, new(gamev1.GetBackpackRequest), initial)
		if bag := initial.GetBackpack(); initial.Result != gamev1.BackpackResult_BACKPACK_RESULT_OK ||
			bag.GetCapacity() != 20 || bag.GetExpansionLevel() != 0 || len(bag.GetSlots()) != 1 || bag.Slots[0].Quantity != 3 {
			t.Fatalf("迁移后的旧角色无法读取初始背包: %v", initial)
		}
	})

	t.Run("保存响应失败时回滚角色", func(t *testing.T) {
		client := start(t)
		login := &gamev1.QuickLoginRequest{Username: "事务回滚"}
		send(t, client, 1, gamev1.CommandQuickLogin, login, new(gamev1.QuickLoginResponse))
		// 在角色更新之后让幂等记录插入失败，验证两者没有部分提交。
		if _, err := legacy.Exec(t.Context(), `
		ALTER TABLE game_operations ADD CONSTRAINT test_reject_rollback
			CHECK (operation_id <> 'rollback-test')`); err != nil {
			t.Fatal(err)
		}
		request := &gamev1.CreateRoleRequest{Name: "回滚验证", OperationId: "rollback-test"}
		body, err := proto.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		if reply := client(2, gamev1.CommandCreateRole, body); reply.Code != 14 {
			t.Fatalf("应返回 STORAGE_UNAVAILABLE，收到 %v", reply)
		}
		if _, err := legacy.Exec(t.Context(), `
		ALTER TABLE game_operations DROP CONSTRAINT test_reject_rollback`); err != nil {
			t.Fatal(err)
		}
		retry := new(gamev1.CreateRoleResponse)
		send(t, client, 3, gamev1.CommandCreateRole, request, retry)
		if retry.Result != gamev1.AccountResult_ACCOUNT_RESULT_OK || retry.RoleName != "回滚验证" {
			t.Fatal(retry)
		}
	})
}
