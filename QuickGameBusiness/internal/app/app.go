// Package app 装配示例业务与公共框架，数据库和策划配置由本项目拥有。
package app

import (
	"context"
	"crypto/tls"
	"errors"
	generated "example.local/demo/gen/tables"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/leaderboard"
	"example.local/demo/internal/platform/config"
	"example.local/demo/internal/player"
	"example.local/demo/internal/storage/postgres"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	coreplayer "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/admission"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	commandrpc "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd/rpc"
	core "github.com/luguanlin1992/quickgame-oss/QuickGameCore/server"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
	redis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"
	"log/slog"
	"sync"
	"time"
)

// App 持有本项目资源；公共 Server 只借用，不关闭数据库。
type App struct {
	startMu        sync.Mutex // 串行化一次性启动。
	startAttempted bool
	shutdownAsked  bool          // 与启动共用 startMu，Shutdown-before-Start 禁止迟到启动。
	startDone      chan struct{} // Shutdown 可等待正在执行的启动步骤完成后再回收其资源。
	push           *pushRuntime
	scene          *sceneRuntime
	commands       *commandRuntime
	shutdownErr    error // closed 关闭后可读。
	*core.Server
	cfg              config.Config
	log              *slog.Logger
	players          *player.Service
	database         *pgxpool.Pool
	leaderboardRedis *redis.Client
	tables           *gamedata.Manager[generated.Snapshot]
	dataMu           sync.Mutex // 串行化配置文件读取与快照发布。
	closeOnce        sync.Once  // 只启动一次资源回收，等待 Server.Done 后关闭数据库。
	closed           chan struct{}
}

// New 校验并打开示例资源；失败时关闭已创建的数据库连接池。
func New(cfg config.Config, logger *slog.Logger) (*App, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		return nil, errors.New("logger is required")
	}
	signer, err := auth.New([]byte(cfg.AuthKey), cfg.RealmID)
	if err != nil {
		return nil, err
	}
	data, err := loadGameData(cfg.GameDataFile)
	if err != nil {
		return nil, fmt.Errorf("load game data: %w", err)
	}
	tables, err := gamedata.New(generated.Load, data)
	if err != nil {
		return nil, fmt.Errorf("validate game data: %w", err)
	}
	gate, _ := admission.New(cfg.DBMaxInFlight)
	playerOptions := []player.Option{player.WithTables(tables), player.WithAdmission(gate), player.WithLifecycle(player.LifecycleOptions{IdleTimeout: cfg.PlayerIdleTimeout, DiscardTransient: cfg.DiscardTransientOnIdle}), player.WithDebug(cfg.Debug)}
	var database *pgxpool.Pool
	var leaderboardRedis *redis.Client
	var owner *postgres.Coordinator
	constructed := false
	var push *pushRuntime
	var scene *sceneRuntime
	var commands *commandRuntime
	defer func() {
		if !constructed && commands != nil {
			commands.close()
		}
		if !constructed && scene != nil {
			_ = scene.shutdown()
		}
		if !constructed && push != nil {
			push.close()
		}
		if !constructed && database != nil {
			database.Close()
		}
		if !constructed && leaderboardRedis != nil {
			_ = leaderboardRedis.Close()
		}
	}()
	if cfg.DatabaseURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		database, err = postgres.OpenWithMaxConns(ctx, cfg.DatabaseURL, int32(cfg.DBMaxConns))
		if err != nil {
			return nil, err
		}
		if err = postgres.CheckVersion(ctx, database); err != nil {
			return nil, err
		}
		writeback, _ := cfg.Writeback.Resolve() // cfg.Validate 已验证。
		store, storeErr := postgres.NewWriteback(database, logger, postgres.CacheLimits{MaxPending: writeback.MaxPending, MaxBytes: writeback.MaxBytes})
		if storeErr != nil {
			return nil, storeErr
		}
		playerOptions = append(playerOptions, player.WithStore(store, cfg.MaxFrameBytes), player.WithWriteback(coreplayer.WritebackOptions{Interval: writeback.Interval, BatchSize: writeback.BatchSize, Timeout: writeback.Timeout}))
		owner, err = postgres.NewCoordinator(database)
		if err != nil {
			return nil, err
		}
		playerOptions = append(playerOptions, player.WithOwnership(owner))
		if cfg.Leaderboard.RedisURL != "" {
			options, parseErr := redis.ParseURL(cfg.Leaderboard.RedisURL)
			if parseErr != nil {
				return nil, parseErr
			}
			leaderboardRedis = redis.NewClient(options)
		}
	}
	push, err = newPushRuntime(cfg, owner)
	if err != nil {
		return nil, err
	}
	commands, err = newCommandRuntime(cfg, owner)
	if err != nil {
		return nil, err
	}
	if commands != nil {
		var activationDirectory interface{ Healthy() bool }
		if push != nil {
			activationDirectory = push.directory
		}
		playerOptions = append(playerOptions, commands.playerOption(owner, activationDirectory))
	}
	var a *App
	var battleStore battleResultStore
	var board *leaderboard.Service
	if database != nil {
		store := postgres.NewBattleStore(database)
		battleStore = store
		var cache redis.UniversalClient
		if leaderboardRedis != nil {
			cache = leaderboardRedis
		}
		board, err = leaderboard.New(store, cache, cfg.Leaderboard.Namespace)
		if err != nil {
			return nil, err
		}
	}
	scene, err = newSceneRuntime(cfg.Scene, cfg.RealmID, func(ctx context.Context, key ownership.Key, command uint32, msg proto.Message) error {
		if a == nil || a.Server == nil {
			return notification.ErrDisabled
		}
		return a.Send(ctx, key, command, msg)
	}, battleStore, board)
	if err != nil {
		return nil, err
	}
	if scene != nil {
		playerOptions = append(playerOptions, player.WithSceneGateway(scene))
	}
	if push != nil {
		playerOptions = append(playerOptions, func(o *coreplayer.Options[state.Player]) {
			o.Push = push.playerOptions(func(id uint64, msg *fw.Envelope) error {
				if a == nil || a.Server == nil {
					return notification.ErrDisabled
				}
				return a.Server.SendPush(id, msg)
			})
			o.Notifications = push.notifications()
		})
	}
	players, err := player.New(signer, actor.Options{MailboxSize: cfg.MailboxSize, MailboxBytes: cfg.MailboxBytes, MaxKeys: cfg.MaxPlayers, MaxQueued: cfg.MaxQueued, MaxQueuedBytes: cfg.MaxQueuedBytes}, logger, playerOptions...)
	if err != nil {
		return nil, err
	}

	a = &App{push: push, scene: scene, commands: commands, cfg: cfg, log: logger, players: players, database: database, leaderboardRedis: leaderboardRedis, tables: tables, closed: make(chan struct{})}
	if push != nil {
		if commands != nil {
			var rpcTLS *tls.Config
			rpcTLS, err = clientTLS(cfg.Push.RPCCA, "", "")
			if err == nil {
				err = commands.attach(players, push.directory, owner, cfg.Push, rpcTLS)
			}
			if err != nil {
				_ = players.Drain(context.Background())
				return nil, err
			}
		}
		var commandHandler *commandrpc.Handler
		if commands != nil {
			commandHandler = commands.handler
		}
		if err = push.attach(players, cfg.MaxFrameBytes, commandHandler, cfg.Commands); err != nil {
			_ = players.Drain(context.Background())
			return nil, err
		}
	}
	var maintenance core.OwnershipMaintenance
	if owner != nil {
		maintenance = owner
	}
	a.Server, err = core.New(core.Options{
		Players: players, Logger: logger, TCPAddr: cfg.TCPAddr, HTTPAddr: cfg.HTTPAddr, WebSocketAddr: cfg.WebSocketAddr, KCPAddr: cfg.KCPAddr, TLSCert: cfg.TLSCert, TLSKey: cfg.TLSKey,
		SweepInterval: cfg.PlayerSweepInterval, Ownership: maintenance, RenewInterval: postgres.RenewInterval,
		PProf:     cfg.PProf,
		Transport: transport.Options{MaxFrameBytes: cfg.MaxFrameBytes, MaxConnections: cfg.MaxConnections, OutboundMessages: cfg.OutboundMessages, OutboundBytes: cfg.OutboundBytes, RequestsPerSecond: cfg.RequestsPerSecond, RequestBurst: cfg.RequestBurst, HandshakeTimeout: cfg.HandshakeTimeout, IdleTimeout: cfg.IdleTimeout, WriteTimeout: cfg.WriteTimeout, RequestTimeout: cfg.RequestTimeout},
		ExtraReady: func() bool {
			return (a.push == nil || a.push.directory.Healthy()) && (a.commands == nil || a.commands.healthy()) && (a.scene == nil || a.scene.ready.Load())
		},
		ExtraStats: func() map[string]any {
			stats := map[string]any{"database": a.databaseStats(), "config_version": a.tables.Current().Version()}
			if a.push != nil {
				stats["push"] = a.push.sender.Stats()
				stats["directory_healthy"] = a.push.directory.Healthy()
			}
			if a.commands != nil {
				stats["commands"] = a.commands.stats()
			}
			if a.scene != nil {
				stats["scene"] = a.scene.stats()
			}
			return stats
		},
	})
	if err != nil {
		_ = players.Drain(context.Background())
		return nil, err
	}
	constructed = true
	return a, nil
}

// Shutdown 超时只结束调用方等待；后台等到框架实际退出才关闭本项目连接池。
func (a *App) Shutdown(ctx context.Context) error {
	a.startMu.Lock()
	a.shutdownAsked = true
	startDone := a.startDone
	a.startMu.Unlock()
	a.closeOnce.Do(func() {
		go func() {
			if startDone != nil {
				<-startDone
			}
			var commandErr error
			if a.commands != nil {
				if a.players != nil {
					a.players.StopSubmissions()
				}
				a.commands.stopAdmission()
				var submissionErr error
				if a.players != nil {
					submissionErr = a.players.DrainSubmissions(ctx)
					if submissionErr != nil {
						_ = a.players.DrainSubmissions(context.Background())
					}
				}
				commandErr = a.commands.drain(ctx)
				commandErr = errors.Join(submissionErr, commandErr)
				if commandErr != nil {
					_ = a.commands.drain(context.Background())
				}
			}
			var pushErr error
			if a.push != nil {
				pushErr = a.push.drain(ctx)
				if pushErr != nil {
					_ = a.push.drain(context.Background())
				}
			}
			// 命令一旦 ACK，停机必须等玩家保存实际完成；调用方 ctx 只约束其等待，不取消最终 FlushAll。
			coreCtx := ctx
			if a.commands != nil {
				coreCtx = context.Background()
			}
			serverErr := a.Server.Shutdown(coreCtx)
			<-a.Server.Done()
			if a.push != nil {
				a.push.close()
			}
			if a.commands != nil {
				a.commands.close()
			}
			var sceneErr error
			if a.scene != nil {
				sceneErr = a.scene.shutdown()
			}
			if a.database != nil {
				a.database.Close()
			}
			if a.leaderboardRedis != nil {
				_ = a.leaderboardRedis.Close()
			}
			a.shutdownErr = errors.Join(commandErr, pushErr, serverErr, sceneErr)
			close(a.closed)
		}()
	})
	select {
	case <-a.closed:
		return a.shutdownErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
