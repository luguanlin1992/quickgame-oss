// Package app 以共享 bootstrap 装配 pj0 账号、玩家实体和 Cocos WebSocket。
package app

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/bootstrap"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"pj0.local/server/gen/configdata"
	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/framesync/registry"
	"pj0.local/server/internal/game"
	"pj0.local/server/internal/game/account"
	"pj0.local/server/internal/game/backpack"
	"pj0.local/server/internal/game/framesync"
	"pj0.local/server/internal/game/gm"
	"pj0.local/server/internal/game/ping"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/internal/platform/config"
	"pj0.local/server/internal/platform/wsorigin"
	"pj0.local/server/internal/projectmigration"
	"pj0.local/server/internal/storage/postgres"
	"pj0.local/server/models"
)

const maxFrameBytes = 1 << 20

type Application struct {
	*bootstrap.App[state.Player, *configdata.Snapshot]
	directory *registry.Directory
}

func (a *Application) Shutdown(ctx context.Context) error {
	return errors.Join(a.App.Shutdown(ctx), a.directory.Close())
}

// Open 在 PostgreSQL 运行时先保留账号业务，再让共享 bootstrap 管理玩家状态和传输。
func Open(ctx context.Context, cfg config.Config) (*Application, error) {
	return open(ctx, cfg, nil)
}

// open 允许同包测试在临时 Router 上添加不进入 Cocos 协议的持久化命令。
func open(ctx context.Context, cfg config.Config, extend func(*dispatch.Router[state.Player]) error, configurePlayer ...func(*player.Options[state.Player])) (*Application, error) {
	if cfg.WebSocketAddr == "" {
		cfg.WebSocketAddr = "127.0.0.1:0"
	}
	var pool *pgxpool.Pool
	var accountStore state.AccountStore
	if cfg.DatabaseURL == "" {
		accountStore = state.NewMemoryAccounts()
	} else {
		var err error
		poolConfig, err := pgxpool.ParseConfig(cfg.DatabaseURL)
		if err != nil {
			return nil, errors.New("GAME_DATABASE_URL 格式无效")
		}
		pool, err = pgxpool.NewWithConfig(ctx, poolConfig)
		if err != nil {
			return nil, err
		}
		accountStore = postgres.NewAccountStore(pool)
	}
	fail := func(err error) (*Application, error) {
		if pool != nil {
			pool.Close()
		}
		return nil, err
	}
	accounts := state.NewAccounts(accountStore)
	roleEvents := notification.NewRegistry(1024)
	if err := roleEvents.Register(account.RoleCreatedNotification, wrapperspb.String("")); err != nil {
		return fail(err)
	}
	routes, err := game.Routes()
	if err != nil {
		return fail(err)
	}
	if extend != nil {
		if err := extend(routes); err != nil {
			return fail(err)
		}
	}
	login := new(bootstrap.LoginRegistry[state.Player])
	login.AlreadyLoggedInCode = 0
	if err := bootstrap.RegisterLogin(login, api.CommandPasswordLogin,
		func(ctx context.Context, req *api.PasswordLoginRequest) (player.Key, *api.PasswordLoginResponse, error) {
			return passwordLogin(ctx, accounts, req)
		}, func(ctx context.Context, p *state.Player, res *api.PasswordLoginResponse) error {
			return completeLogin(p, &res.RoleName)
		}, func() *api.PasswordLoginResponse {
			return &api.PasswordLoginResponse{Result: api.AccountResult_ACCOUNT_RESULT_ALREADY_LOGGED_IN}
		}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterLogin(login, api.CommandQuickLogin,
		func(ctx context.Context, req *api.QuickLoginRequest) (player.Key, *api.QuickLoginResponse, error) {
			return quickLogin(ctx, accounts, req)
		}, func(ctx context.Context, p *state.Player, res *api.QuickLoginResponse) error {
			return completeLogin(p, &res.RoleName)
		}, func() *api.QuickLoginResponse {
			return &api.QuickLoginResponse{Result: api.AccountResult_ACCOUNT_RESULT_ALREADY_LOGGED_IN}
		}); err != nil {
		return fail(err)
	}
	public := new(bootstrap.CommandRegistry)
	if err := bootstrap.RegisterStateless(public, api.CommandPing, func(ctx context.Context, req *api.PingRequest) (*api.PingResponse, error) {
		return ping.Ping(ctx, new(state.Player), req)
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandCreateRole, func(_ context.Context, _ *api.CreateRoleRequest) (*api.CreateRoleResponse, error) {
		return &api.CreateRoleResponse{Result: api.AccountResult_ACCOUNT_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandGetBackpack, func(_ context.Context, _ *api.GetBackpackRequest) (*api.GetBackpackResponse, error) {
		return &api.GetBackpackResponse{Result: api.BackpackResult_BACKPACK_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandExpandBackpack, func(_ context.Context, _ *api.ExpandBackpackRequest) (*api.ExpandBackpackResponse, error) {
		return &api.ExpandBackpackResponse{Result: api.BackpackResult_BACKPACK_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandMoveBackpackSlot, func(_ context.Context, _ *api.MoveBackpackSlotRequest) (*api.MoveBackpackSlotResponse, error) {
		return &api.MoveBackpackSlotResponse{Result: api.BackpackResult_BACKPACK_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandOrganizeBackpack, func(_ context.Context, _ *api.OrganizeBackpackRequest) (*api.OrganizeBackpackResponse, error) {
		return &api.OrganizeBackpackResponse{Result: api.BackpackResult_BACKPACK_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandGetCampaignProgress, func(context.Context, *api.GetCampaignProgressRequest) (*api.GetCampaignProgressResponse, error) {
		return &api.GetCampaignProgressResponse{Result: api.CampaignResult_CAMPAIGN_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandClearCampaignStage, func(context.Context, *api.ClearCampaignStageRequest) (*api.ClearCampaignStageResponse, error) {
		return &api.ClearCampaignStageResponse{Result: api.CampaignResult_CAMPAIGN_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandChangeEquipment, func(context.Context, *api.ChangeEquipmentRequest) (*api.ChangeEquipmentResponse, error) {
		return &api.ChangeEquipmentResponse{Result: api.BackpackResult_BACKPACK_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandStartCampaignBattle, func(context.Context, *api.StartCampaignBattleRequest) (*api.StartCampaignBattleResponse, error) {
		return &api.StartCampaignBattleResponse{Result: api.CampaignResult_CAMPAIGN_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandGetTalents, func(context.Context, *api.GetTalentsRequest) (*api.GetTalentsResponse, error) {
		return &api.GetTalentsResponse{Result: api.TalentResult_TALENT_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	if err := bootstrap.RegisterGuest(public, api.CommandAllocateTalent, func(context.Context, *api.AllocateTalentRequest) (*api.AllocateTalentResponse, error) {
		return &api.AllocateTalentResponse{Result: api.TalentResult_TALENT_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return fail(err)
	}
	prepareGM, err := setupGM(cfg.GMEnabled, public)
	if err != nil {
		return fail(err)
	}
	configFS := os.DirFS(cfg.ConfigDir)
	registry := new(entity.Registry)
	if err := models.RegisterEntities(registry); err != nil {
		return fail(err)
	}
	directory, lookup, err := openFrameSyncDiscovery(cfg)
	if err != nil {
		return fail(err)
	}
	options := bootstrap.Options[state.Player, *configdata.Snapshot]{
		Player: player.Options[state.Player]{
			Router: routes, NewState: func(player.Key) *state.Player { return new(state.Player) },
			PrepareContext: func(ctx context.Context, key player.Key) (player.CommandContext, error) {
				ctx = framesync.WithLookup(ctx, lookup)
				if prepareGM != nil {
					return prepareGM(ctx, key)
				}
				return player.CommandContext{Context: ctx}, nil
			},
			Logger: slog.Default(), Runtime: actor.Options{MailboxSize: 64, MailboxBytes: maxFrameBytes + 32, MaxKeys: 10000},
			Writeback: &player.WritebackOptions{Interval: time.Minute, BatchSize: 32, Timeout: 2 * time.Second},
			Notifications: &player.NotificationOptions{Registry: roleEvents, MaxMessages: 4, MaxBytes: 2048, Timeout: time.Second, Send: func(ctx context.Context, key ownership.Key, message notification.Message) error {
				if message.Command != account.RoleCreatedNotification {
					return errors.New("unknown account notification")
				}
				body := new(wrapperspb.StringValue)
				if err := proto.Unmarshal(message.Body, body); err != nil {
					return err
				}
				identity, found, err := accounts.FindByPlayerID(ctx, key.PlayerID)
				if err != nil {
					return err
				}
				if found {
					state.LogRoleCreated(ctx, identity, body.Value)
				}
				return nil
			}},
		},
		EntityRegistry: registry,
		NewEntityState: func(_ player.Key, s *entity.Session) *state.Player { return &state.Player{Entities: s} },
		Login:          login, PublicCommands: public,
		SyncCommands: []uint32{
			api.CommandAllocateTalent,
			api.CommandCreateRole, api.CommandExpandBackpack, api.CommandGMExecute,
			api.CommandClearCampaignStage, api.CommandChangeEquipment, api.CommandStartCampaignBattle,
		},
		Pool: pool, OwnPool: pool != nil, DevelopmentMemory: pool == nil,
		ProjectMigrations: projectmigration.Files, ConfigFS: configFS,
		LoadSnapshot: configdata.LoadGameSnapshot, SnapshotVersion: func(s *configdata.Snapshot) string { return s.Version() },
		WebSocketCheckOrigin: wsorigin.Preview,
		Server: server.Options{WebSocketAddr: cfg.WebSocketAddr, HTTPAddr: "127.0.0.1:0", SweepInterval: time.Second,
			Transport: transport.Options{MaxFrameBytes: maxFrameBytes, MaxConnections: 10000, OutboundMessages: 64, OutboundBytes: maxFrameBytes + 4, RequestsPerSecond: 100, RequestBurst: 200, HandshakeTimeout: 5 * time.Second, IdleTimeout: 2 * time.Minute, WriteTimeout: 5 * time.Second, RequestTimeout: 3 * time.Second}},
	}
	for _, configure := range configurePlayer {
		if configure != nil {
			configure(&options.Player)
		}
	}
	application, err := bootstrap.Open(ctx, options)
	if err != nil {
		return nil, errors.Join(err, directory.Close())
	}
	return &Application{App: application, directory: directory}, nil
}

func openFrameSyncDiscovery(cfg config.Config) (*registry.Directory, framesync.Lookup, error) {
	if len(cfg.EtcdEndpoints) > 0 {
		directory, err := registry.New(cfg.EtcdEndpoints, cfg.EtcdNamespace)
		if err != nil {
			return nil, nil, err
		}
		return directory, directory.List, nil
	}
	return nil, func(context.Context) ([]config.FrameSyncEndpoints, error) {
		if cfg.FrameSync.WebSocketURL == "" || cfg.FrameSync.KCPURL == "" {
			return nil, nil
		}
		return []config.FrameSyncEndpoints{cfg.FrameSync}, nil
	}, nil
}

func setupGM(enabled bool, public *bootstrap.CommandRegistry) (func(context.Context, player.Key) (player.CommandContext, error), error) {
	if !enabled {
		// 在进入玩家写事务和幂等存储前拒绝关闭状态下的 GM 请求。
		return nil, bootstrap.RegisterStateless(public, api.CommandGMExecute, func(context.Context, *api.GMExecuteRequest) (*api.GMExecuteResponse, error) {
			return &api.GMExecuteResponse{Result: api.GMResult_GM_RESULT_DISABLED}, nil
		})
	}
	registry := new(gm.Registry)
	if err := backpack.RegisterGM(registry); err != nil {
		return nil, err
	}
	if err := bootstrap.RegisterGuest(public, api.CommandGMExecute, func(context.Context, *api.GMExecuteRequest) (*api.GMExecuteResponse, error) {
		return &api.GMExecuteResponse{Result: api.GMResult_GM_RESULT_LOGIN_REQUIRED}, nil
	}); err != nil {
		return nil, err
	}
	return func(ctx context.Context, _ player.Key) (player.CommandContext, error) {
		return player.CommandContext{Context: gm.WithRegistry(ctx, registry)}, nil
	}, nil
}

func completeLogin(p *state.Player, roleName *string) error {
	role, err := entity.Get[models.Role](p.Entities)
	if err != nil {
		return err
	}
	*roleName = role.RoleName
	return nil
}

func passwordLogin(ctx context.Context, accounts *state.Accounts, req *api.PasswordLoginRequest) (player.Key, *api.PasswordLoginResponse, error) {
	p := &state.Player{Accounts: accounts}
	res, err := account.PasswordLogin(ctx, p, req)
	if err != nil {
		return player.Key{}, nil, err
	}
	if p.PlayerID == 0 {
		return player.Key{}, res, nil
	}
	return player.Key{RealmID: state.RealmID, PlayerID: p.PlayerID}, res, nil
}

func quickLogin(ctx context.Context, accounts *state.Accounts, req *api.QuickLoginRequest) (player.Key, *api.QuickLoginResponse, error) {
	p := &state.Player{Accounts: accounts}
	res, err := account.QuickLogin(ctx, p, req)
	if err != nil {
		return player.Key{}, nil, err
	}
	if p.PlayerID == 0 {
		return player.Key{}, res, nil
	}
	return player.Key{RealmID: state.RealmID, PlayerID: p.PlayerID}, res, nil
}
