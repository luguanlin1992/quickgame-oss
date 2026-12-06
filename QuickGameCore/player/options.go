package player

import (
	"context"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/admission"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"log/slog"
)

// Authenticator 将登录凭据验证为可信身份；返回的区服与玩家 ID 必须非零。
type Authenticator interface {
	Authenticate(context.Context, string) (ownership.Key, error)
}

// CommandContext 固定本条命令使用的配置版本；Context 必须从请求 context 派生，保留取消语义。
type CommandContext struct {
	Context       context.Context
	ConfigVersion string // 与业务状态和幂等结果一起保存的配置快照版本。
}

// Options 显式声明玩家服务的业务依赖；构造后不得并发修改注入的策略或状态。
type Options[S any] struct {
	// Writeback 配置定时维护；Store 必须实现 WritebackStore，构造时复制配置。
	// 有缓存的 Store 未指定此项时自动启用默认维护，防止回收漏存或泄漏。
	Writeback     *WritebackOptions
	Notifications *NotificationOptions   // 可选成功命令的事务后通知。
	Submissions   *SubmissionOptions     // 可选客户端 handler 成功后的内部命令入队。
	Internal      *playercmd.Registry[S] // 可选内部命令白名单；启用后不可替换。
	// IdleActivationAllowed 在任何离线归属获取前检查准入；nil 表示调用方未配置额外限制。
	IdleActivationAllowed func() bool
	Push                  *PushOptions // 可选在线推送依赖，启动后不可替换。
	Authenticator         Authenticator
	// EnsurePlayer 在可信服务端身份登录的 actor 路径中确保持久化玩家记录存在；可为 nil。
	EnsurePlayer func(context.Context, Key) error
	Router       *dispatch.Router[S]
	// NewState 创建独立状态；不得返回 nil 或在玩家间共享可变数据。
	// 首次创建持有 runtime 注册锁，必须轻量且不可阻塞 I/O，也不可回调同一
	// Service 的 Handle/Stats/Drain 等方法；接管重建在该玩家 worker 中执行。
	NewState func(Key) *S
	// WritePolicy 只对写命令选择持久化保证；nil 使用 Durable，构造后不得变更。
	WritePolicy   func(uint32) persistence.Durability
	Store         persistence.Store[S]
	Ownership     ownership.Coordinator
	IdleOwnership ownership.IdleAcquirer // 仅为已存在且无有效归属的玩家安全激活。
	NodeID        string                 // 本进程归属标识；内部投递和离线激活只接受此节点的 token。
	Admission     *admission.Gate
	Runtime       actor.Options
	Lifecycle     LifecycleOptions
	MaxFrameBytes uint32
	// PrepareContext 每条业务命令调用一次；不能阻塞等待同一玩家的新命令。
	PrepareContext func(context.Context, Key) (CommandContext, error)
	// AllowClientCode 仅批准非框架保留的业务错误码；未设置则屏蔽全部业务码。
	AllowClientCode func(uint32) bool
	Logger          *slog.Logger
}

func newState[S any](factory func(Key) *S, key Key) *S {
	s := factory(key)
	if s == nil {
		panic("player state factory returned nil")
	}
	return s
}
