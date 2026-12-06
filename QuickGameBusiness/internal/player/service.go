// Package player 装配演示项目的玩家状态、路由和配置；调度实现由公共 player 包提供。
package player

import (
	"context"
	gamev1 "example.local/demo/gen/client/v1"
	generated "example.local/demo/gen/tables"
	"example.local/demo/internal/game"
	"example.local/demo/internal/game/gm"
	gameScene "example.local/demo/internal/game/scene"
	"example.local/demo/internal/game/state"
	gametables "example.local/demo/internal/game/tables"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"
	core "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/admission"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"log/slog"
)

type Service = core.Service[state.Player]
type Key = core.Key
type LifecycleOptions = core.LifecycleOptions
type LifecycleStats = core.LifecycleStats
type Option func(*core.Options[state.Player])

// WithDebug 允许当前进程注册的 GM handler 执行；生产启动必须保持关闭。
func WithDebug(enabled bool) Option {
	return func(c *core.Options[state.Player]) {
		prepare := c.PrepareContext
		c.PrepareContext = func(ctx context.Context, key core.Key) (core.CommandContext, error) {
			prepared, err := prepare(ctx, key)
			if err != nil {
				return core.CommandContext{}, err
			}
			prepared.Context = gm.WithDebug(prepared.Context, enabled)
			return prepared, nil
		}
	}
}

// WithSceneGateway 在保留表格快照与调试值的 PrepareContext 上注入场景依赖。
func WithSceneGateway(gateway gameScene.Gateway) Option {
	return func(c *core.Options[state.Player]) {
		prepare := c.PrepareContext
		c.PrepareContext = func(ctx context.Context, key Key) (core.CommandContext, error) {
			prepared, err := prepare(ctx, key)
			if err != nil {
				return core.CommandContext{}, err
			}
			prepared.Context = gameScene.WithGateway(prepared.Context, gateway)
			return prepared, nil
		}
	}
}

// WithOwnership 为演示注入同一权威数据库的归属协调器。
func WithOwnership(o ownership.Coordinator) Option {
	return func(c *core.Options[state.Player]) { c.Ownership = o }
}

// WithStore 为演示注入事务工作单元。
func WithStore(s persistence.Store[state.Player], max uint32) Option {
	return func(c *core.Options[state.Player]) { c.Store = s; c.MaxFrameBytes = max }
}

// WithAdmission 共享数据库准入预算。
func WithAdmission(g *admission.Gate) Option {
	return func(c *core.Options[state.Player]) { c.Admission = g }
}

// WithLifecycle 配置演示的离线状态保留策略。
func WithLifecycle(l LifecycleOptions) Option {
	return func(c *core.Options[state.Player]) { c.Lifecycle = l }
}

// WithTables 每条命令只读取一次快照，使业务查询与幂等配置版本一致。
func WithTables(m *gamedata.Manager[generated.Snapshot]) Option {
	return func(c *core.Options[state.Player]) {
		c.PrepareContext = func(ctx context.Context, _ Key) (core.CommandContext, error) {
			snap := m.Current()
			return core.CommandContext{Context: gametables.WithSnapshot(ctx, snap), ConfigVersion: snap.Version()}, nil
		}
	}
}

// New 装配示例的默认业务模块。
func New(signer *auth.Signer, opts actor.Options, logger *slog.Logger, options ...Option) (*Service, error) {
	r, err := game.Routes()
	if err != nil {
		return nil, err
	}
	return NewWithRouter(signer, opts, logger, r, options...)
}

// NewWithRouter 允许示例测试替换路由，公共库不依赖这里的业务状态。
func NewWithRouter(signer *auth.Signer, opts actor.Options, logger *slog.Logger, routes *dispatch.Router[state.Player], options ...Option) (*Service, error) {
	m, err := gamedata.New(generated.Load, generated.Default())
	if err != nil {
		return nil, err
	}
	c := core.Options[state.Player]{Authenticator: signer, Runtime: opts, Logger: logger, Router: routes, NewState: func(Key) *state.Player { return &state.Player{Logger: logger} }, AllowClientCode: func(code uint32) bool { return code >= 10 && code <= 12 }}
	WithTables(m)(&c)
	for _, set := range options {
		if set != nil {
			set(&c)
		}
	}
	return core.New(c)
}

// WithWriteback 为普通资产和资料操作启用延迟保存；未列出的关键命令继续同步。
func WithWriteback(options core.WritebackOptions) Option {
	return func(c *core.Options[state.Player]) { c.Writeback = &options; c.WritePolicy = writePolicy }
}
func writePolicy(command uint32) persistence.Durability {
	switch command {
	case gamev1.CommandShopBuy, gamev1.CommandProfileRename, gamev1.CommandGMExecute:
		return persistence.Deferred
	default:
		return persistence.Durable
	}
}
