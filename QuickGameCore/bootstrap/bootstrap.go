package bootstrap

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence/memory"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence/postgres"
	"time"
)

// Options 声明应用所需的玩家服务与配置依赖；Pool 可同时供项目认证逻辑使用。
type Options[S, T any] struct {
	Player               player.Options[S]
	EntityRegistry       *entity.Registry
	NewEntityState       func(player.Key, *entity.Session) *S
	Login                *LoginRegistry[S]
	PublicCommands       *CommandRegistry
	SyncCommands         []uint32
	Server               server.Options
	Pool                 *pgxpool.Pool // 可与项目认证共享；传入 OwnPool 时 Open 失败或 Shutdown 后由 bootstrap 关闭。
	DatabaseURL          string        // 未提供 Pool 时的便捷连接串；解析错误不会回显 URL。
	OwnPool              bool
	DevelopmentMemory    bool
	ProjectMigrations    fs.FS
	ConfigFS             fs.FS
	LoadSnapshot         func(fs.FS) (T, error) // 必须返回非 nil 快照并能提供非空版本。
	SnapshotVersion      func(T) string         // 快照未实现 Version() string 时必须设置。
	WebSocketCheckOrigin func(*http.Request) bool
	Logger               *slog.Logger
}

// App 持有核心服务、配置快照和可选的数据库连接池。
type App[S, T any] struct {
	core       *server.Server
	players    *player.Service[S]
	pool       *pgxpool.Pool
	ownPool    bool
	config     *configStore[T]
	loader     func(fs.FS) (T, error)
	shutdown   sync.Once
	poolClosed chan struct{}
}

// Open 装配玩家运行时与服务端，配置快照在 Open 时加载成功后才发布。
func Open[S, T any](ctx context.Context, opts Options[S, T]) (*App[S, T], error) {
	pool, own := opts.Pool, opts.OwnPool
	opened := false
	defer func() {
		if !opened && own && pool != nil {
			pool.Close()
		}
	}()
	if ctx == nil || opts.LoadSnapshot == nil {
		return nil, errors.New("context and snapshot loader are required")
	}
	if opts.Pool != nil && opts.DatabaseURL != "" {
		return nil, errors.New("Pool and DatabaseURL are mutually exclusive")
	}
	if opts.DevelopmentMemory && (opts.Pool != nil || opts.DatabaseURL != "") {
		return nil, errors.New("memory development mode cannot use PostgreSQL")
	}
	if opts.DatabaseURL != "" {
		cfg, err := pgxpool.ParseConfig(opts.DatabaseURL)
		if err != nil {
			return nil, errors.New("invalid DatabaseURL")
		}
		pool, err = pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			return nil, errors.New("could not create PostgreSQL pool")
		}
		own = true
	}
	cfg := &configStore[T]{version: func(v T) string { return snapshotVersionValue(v, opts.SnapshotVersion) }}
	if err := cfg.reload(opts.ConfigFS, opts.LoadSnapshot); err != nil {
		return nil, err
	}
	fail := func(err error) (*App[S, T], error) { return nil, err }

	if !opts.DevelopmentMemory && pool == nil {
		return fail(errors.New("PostgreSQL Pool or DatabaseURL is required"))
	}
	if pool != nil {
		if err := pool.Ping(ctx); err != nil {
			return fail(err)
		}
	}
	if pool != nil {
		if err := postgres.CheckVersion(ctx, pool, opts.ProjectMigrations); err != nil {
			return fail(err)
		}
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	applyServerDefaults(&opts.Server)
	applyPlayerDefaults(&opts.Player, opts.Logger)
	userPrepare := opts.Player.PrepareContext
	opts.Player.PrepareContext = func(ctx context.Context, key player.Key) (player.CommandContext, error) {
		pinned := cfg.pin(ctx)
		version := snapshotVersion(pinned, opts.SnapshotVersion)
		if userPrepare == nil {
			return player.CommandContext{Context: pinned, ConfigVersion: version}, nil
		}
		prepared, err := userPrepare(pinned, key)
		if err != nil {
			return player.CommandContext{}, err
		}
		if prepared.Context == nil {
			return player.CommandContext{}, errors.New("nil prepared context")
		}
		prepared.Context = cfg.repin(pinned, prepared.Context)
		prepared.ConfigVersion = version
		return prepared, nil
	}
	if opts.Player.Store == nil {
		if opts.NewEntityState == nil || opts.EntityRegistry == nil {
			return fail(errors.New("entity registry and state factory are required"))
		}
		if pool != nil {
			store, storeErr := postgres.New(pool, opts.EntityRegistry, opts.NewEntityState, postgres.Limits{})
			if storeErr != nil {
				return fail(storeErr)
			}
			opts.Player.Store = store
			if opts.Player.EnsurePlayer == nil {
				opts.Player.EnsurePlayer = store.EnsurePlayer
			}
		} else {
			store, storeErr := memory.New(opts.EntityRegistry, opts.NewEntityState, memory.Limits{})
			if storeErr != nil {
				return fail(storeErr)
			}
			opts.Player.Store = store
			if opts.Player.EnsurePlayer == nil {
				opts.Player.EnsurePlayer = store.EnsurePlayer
			}
		}
	}
	if opts.Player.EnsurePlayer == nil {
		if store, ok := opts.Player.Store.(interface {
			EnsurePlayer(context.Context, player.Key) error
		}); ok {
			opts.Player.EnsurePlayer = store.EnsurePlayer
		} else {
			return fail(errors.New("player store must ensure players before session binding"))
		}
	}
	if opts.Login != nil {
		opts.Login.mu.Lock()
		opts.Login.frozen = true
		opts.Login.mu.Unlock()
	}
	if opts.PublicCommands != nil {
		opts.PublicCommands.mu.Lock()
		opts.PublicCommands.frozen = true
		opts.PublicCommands.mu.Unlock()
	}
	if opts.Player.MaxFrameBytes == 0 {
		opts.Player.MaxFrameBytes = opts.Server.Transport.MaxFrameBytes
	}
	if opts.Player.WritePolicy == nil {
		sync := map[uint32]bool{}
		for _, id := range opts.SyncCommands {
			sync[id] = true
		}
		opts.Player.WritePolicy = func(id uint32) persistence.Durability {
			if sync[id] {
				return persistence.Durable
			}
			return persistence.Deferred
		}
	}
	ticketLogin := opts.Player.Authenticator != nil
	if opts.Player.Authenticator == nil {
		opts.Player.Authenticator = rejectAuthenticator{}
	}
	if opts.Player.Router == nil {
		return fail(errors.New("player router is required"))
	}
	if err := validateAdapterCommands(opts.Login, opts.PublicCommands); err != nil {
		return fail(err)
	}
	players, err := player.New(opts.Player)
	if err != nil {
		return fail(err)
	}
	opts.Server.Players = &serviceAdapter[S, T]{Service: players, config: cfg, login: opts.Login, public: opts.PublicCommands, ticketLogin: ticketLogin, router: opts.Player.Router}
	opts.Server.Logger = opts.Logger
	if opts.WebSocketCheckOrigin != nil {
		opts.Server.WebSocketCheckOrigin = opts.WebSocketCheckOrigin
	}
	if opts.Server.SweepInterval == 0 {
		opts.Server.SweepInterval = time.Second
	}
	core, err := server.New(opts.Server)
	if err != nil {
		return fail(err)
	}
	opened = true
	return &App[S, T]{core: core, players: players, pool: pool, ownPool: own, config: cfg, loader: opts.LoadSnapshot, poolClosed: make(chan struct{})}, nil
}

// Start 绑定监听地址并启动后台服务。
func (a *App[S, T]) Start() error { return a.core.Start() }

// Errors 返回后台监听错误。
func (a *App[S, T]) Errors() <-chan error { return a.core.Errors() }

// WebSocketAddr 返回实际 WebSocket 监听地址。
func (a *App[S, T]) WebSocketAddr() net.Addr { return a.core.WebSocketAddr() }

// ReloadConfig 原子发布新配置；加载失败保留当前快照。
func (a *App[S, T]) ReloadConfig(fsys fs.FS) error { return a.config.reload(fsys, a.loader) }

// Shutdown 先排空核心服务，再关闭由 bootstrap 创建或接管的连接池。
func (a *App[S, T]) Shutdown(ctx context.Context) error {
	err := a.core.Shutdown(ctx)
	if a.ownPool {
		a.shutdown.Do(func() { go func() { <-a.core.Done(); a.pool.Close(); close(a.poolClosed) }() })
		select {
		case <-a.poolClosed:
		case <-ctx.Done():
			if err == nil {
				err = ctx.Err()
			}
		}
	}
	return err
}

type rejectAuthenticator struct{}

func (rejectAuthenticator) Authenticate(context.Context, string) (player.Key, error) {
	return player.Key{}, errors.New("ticket login is disabled")
}

type serviceAdapter[S, T any] struct {
	*player.Service[S]
	config      *configStore[T]
	login       *LoginRegistry[S]
	public      *CommandRegistry
	ticketLogin bool
	router      *dispatch.Router[S]
}

func (a *serviceAdapter[S, T]) Handle(ctx context.Context, sess *session.Session, req *fw.Envelope) *fw.Envelope {
	ctx = a.config.pin(ctx)
	if a.public != nil {
		if res := a.public.handle(ctx, sess, req); res != nil {
			return res
		}
	}
	if a.login != nil {
		if res := a.login.handle(ctx, sess, req, func(c context.Context, ss *session.Session, key player.Key, done func(context.Context, any) ([]byte, error)) ([]byte, error) {
			return a.Service.BindVerified(c, ss, key, func(c context.Context, state *S) ([]byte, error) { return done(c, state) })
		}, a.Service.ProtocolCode); res != nil {
			return res
		}
	}
	if req.Command == 1 {
		if !a.ticketLogin {
			return loginReply(req, uint32(fw.Code_CODE_UNKNOWN_COMMAND), nil)
		}
		return a.Service.Handle(ctx, sess, req)
	}
	if _, bound := sess.Identity(); !bound && !a.router.Has(req.Command) {
		return loginReply(req, uint32(fw.Code_CODE_UNKNOWN_COMMAND), nil)
	}
	return a.Service.Handle(ctx, sess, req)
}

func snapshotVersion[T any](ctx context.Context, fn func(T) string) string {
	snap, ok := SnapshotFromContext[T](ctx)
	if !ok {
		return ""
	}
	return snapshotVersionValue(snap, fn)
}
func snapshotVersionValue[T any](snap T, fn func(T) string) string {
	if fn != nil {
		return fn(snap)
	}
	if v, ok := any(snap).(interface{ Version() string }); ok {
		return v.Version()
	}
	return ""
}
func validateAdapterCommands[S any](login *LoginRegistry[S], public *CommandRegistry) error {
	used := map[uint32]bool{}
	for _, id := range login.commandIDs() {
		used[id] = true
	}
	for _, id := range public.commandIDs() {
		if used[id] {
			return errors.New("command conflicts between bootstrap registries")
		}
		used[id] = true
	}
	return nil
}

func applyPlayerDefaults[S any](o *player.Options[S], logger *slog.Logger) {
	if o.Logger == nil {
		o.Logger = logger
	}
	if o.NewState == nil {
		o.NewState = func(player.Key) *S { return new(S) }
	}
	if o.Runtime.MailboxSize == 0 {
		o.Runtime.MailboxSize = 64
	}
	if o.Runtime.MailboxBytes == 0 {
		o.Runtime.MailboxBytes = 1 << 20
	}
	if o.Runtime.MaxKeys == 0 {
		o.Runtime.MaxKeys = 10000
	}
}
func applyServerDefaults(o *server.Options) {
	if o.HTTPAddr == "" {
		o.HTTPAddr = "127.0.0.1:8081"
	}
	if o.TCPAddr == "" && o.WebSocketAddr == "" && o.KCPAddr == "" {
		o.WebSocketAddr = "127.0.0.1:8080"
	}
	d := transport.Options{MaxFrameBytes: 256 << 10, MaxConnections: 2048, OutboundMessages: 64, OutboundBytes: 1 << 20, RequestsPerSecond: 50, RequestBurst: 100, HandshakeTimeout: 5 * time.Second, IdleTimeout: time.Minute, WriteTimeout: 5 * time.Second, RequestTimeout: 3 * time.Second}
	if o.Transport.MaxFrameBytes == 0 {
		o.Transport.MaxFrameBytes = d.MaxFrameBytes
	}
	if o.Transport.MaxConnections == 0 {
		o.Transport.MaxConnections = d.MaxConnections
	}
	if o.Transport.OutboundMessages == 0 {
		o.Transport.OutboundMessages = d.OutboundMessages
	}
	if o.Transport.OutboundBytes == 0 {
		o.Transport.OutboundBytes = d.OutboundBytes
	}
	if o.Transport.RequestsPerSecond == 0 {
		o.Transport.RequestsPerSecond = d.RequestsPerSecond
	}
	if o.Transport.RequestBurst == 0 {
		o.Transport.RequestBurst = d.RequestBurst
	}
	if o.Transport.HandshakeTimeout == 0 {
		o.Transport.HandshakeTimeout = d.HandshakeTimeout
	}
	if o.Transport.IdleTimeout == 0 {
		o.Transport.IdleTimeout = d.IdleTimeout
	}
	if o.Transport.WriteTimeout == 0 {
		o.Transport.WriteTimeout = d.WriteTimeout
	}
	if o.Transport.RequestTimeout == 0 {
		o.Transport.RequestTimeout = d.RequestTimeout
	}
}
