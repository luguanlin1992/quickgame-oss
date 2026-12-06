package game

import (
	"context"
	"log/slog"
	"time"

	"example.local/minimal/gen/tables"
	"example.local/minimal/internal/game/state"
	migrations "example.local/minimal/internal/storage/postgres"
	"example.local/minimal/models"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/bootstrap"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
)

// OpenApp 展示独立游戏使用生成的策划表、玩家实体和默认装配。
// 可选 injectedStore 仅供测试替换默认开发存储；生产项目应由 Open 自动创建默认 Store。
func OpenApp(ctx context.Context, wsAddr, httpAddr string, auth player.Authenticator, logger *slog.Logger, injectedStore ...persistence.Store[state.State]) (*bootstrap.App[state.State, *tables.Snapshot], error) {
	routes, err := Routes()
	if err != nil {
		return nil, err
	}
	registry := new(entity.Registry)
	if err = models.RegisterEntities(registry); err != nil {
		return nil, err
	}
	playerOptions := player.Options[state.State]{Authenticator: auth, Router: routes, NewState: func(player.Key) *state.State { return new(state.State) }, Logger: logger, AllowClientCode: func(code uint32) bool { return code == 1001 }, Runtime: actor.Options{MailboxSize: 64, MailboxBytes: 1 << 20, MaxKeys: 1000, MaxQueued: 10000, MaxQueuedBytes: 64 << 20}}
	if len(injectedStore) > 0 {
		playerOptions.Store = injectedStore[0]
	}
	return bootstrap.Open(ctx, bootstrap.Options[state.State, *tables.Snapshot]{
		Player: playerOptions, EntityRegistry: registry, NewEntityState: func(_ player.Key, s *entity.Session) *state.State { return &state.State{Session: s} },
		DevelopmentMemory: true, ProjectMigrations: migrations.Migrations(), ConfigFS: tables.EmbeddedFS(), LoadSnapshot: tables.LoadSnapshot,
		Server: server.Options{WebSocketAddr: wsAddr, HTTPAddr: httpAddr, SweepInterval: time.Second, Transport: transport.Options{MaxFrameBytes: 256 << 10, MaxConnections: 1000, OutboundMessages: 64, OutboundBytes: 1 << 20, RequestsPerSecond: 50, RequestBurst: 100, HandshakeTimeout: 5 * time.Second, IdleTimeout: time.Minute, WriteTimeout: 5 * time.Second, RequestTimeout: 3 * time.Second}}, Logger: logger,
	})
}
