package server

import (
	"context"
	"errors"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/admission"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// Players 是装配层所需的玩家执行及维护能力，所有方法须支持并发调用。
type Players interface {
	Handle(context.Context, *session.Session, *fw.Envelope) *fw.Envelope
	Drain(context.Context) error
	Sweep(context.Context, time.Time) error
	Stats() actor.Stats
	LifecycleStats() player.LifecycleStats
	AdmissionStats() admission.Stats
}

// OwnershipMaintenance 管理实例归属；Release 完成不代表资源已关闭。
type OwnershipMaintenance interface {
	Renew(context.Context) error
	Release(context.Context) error
	NodeID() string
}

// Options 声明装配参数；构造后依赖归调用方所有，不得提前关闭。
type Options struct {
	Players                      Players
	Transport                    transport.Options
	TCPAddr, HTTPAddr            string
	WebSocketAddr, KCPAddr       string
	WebSocketCheckOrigin         func(*http.Request) bool
	TLSCert, TLSKey              string
	SweepInterval, RenewInterval time.Duration
	Ownership                    OwnershipMaintenance
	Logger                       *slog.Logger
	// ExtraStats 返回可安全公开且支持并发采样的统计，放在 application 命名空间。
	ExtraStats func() map[string]any
	ExtraReady func() bool // 可选外部依赖就绪检查，必须非阻塞且并发安全。
	// PProf 为 true 时在 admin HTTP 上注册 net/http/pprof 端点。
	// 这些端点会暴露堆内容、源码路径和进程命令行等内部信息，其安全性依赖
	// validate 强制 admin 监听 loopback 的约束；开启前须确认该地址不会被端口转发、
	// 反向代理或 sidecar 暴露。另注意 profile/trace 采集期间会占用一个活跃请求，
	// 可能延长 Shutdown 的等待时间。
	PProf bool
}

func (o Options) validate() error {
	if o.Players == nil || o.Logger == nil || o.SweepInterval <= 0 {
		return errors.New("players, logger and positive sweep interval are required")
	}
	if o.Ownership != nil && o.RenewInterval <= 0 {
		return errors.New("positive renewal interval is required")
	}
	if (o.TLSCert == "") != (o.TLSKey == "") {
		return errors.New("TLS certificate and key must be configured together")
	}
	for _, addr := range []struct {
		value string
		admin bool
	}{{o.TCPAddr, false}, {o.HTTPAddr, true}, {o.WebSocketAddr, false}, {o.KCPAddr, false}} {
		if addr.value == "" && !addr.admin {
			continue
		}
		host, _, err := net.SplitHostPort(addr.value)
		if err != nil {
			return errors.New("listener address must contain literal IP and port")
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return errors.New("listener address requires literal IP")
		}
		if !ip.IsLoopback() && (addr.admin || o.TLSCert == "") {
			return errors.New("admin must be loopback and public game listeners require TLS")
		}
	}
	if o.TCPAddr == "" && o.WebSocketAddr == "" && o.KCPAddr == "" {
		return errors.New("at least one game listener is required")
	}
	return nil
}
