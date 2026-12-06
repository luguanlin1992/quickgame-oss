// Package game 演示独立项目如何仅依赖公共 API 装配游戏。
package game

import (
	"context"
	"example.local/minimal/internal/game/state"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
	"log/slog"
	"time"
)

// NewServer 用本项目状态和协议装配框架，地址、认证和日志由入口显式提供。
func NewServer(tcpAddr, httpAddr string, auth player.Authenticator, logger *slog.Logger) (*server.Server, error) {
	r, err := Routes()
	if err != nil {
		return nil, err
	}
	p, err := player.New(player.Options[state.State]{Authenticator: auth, Router: r, NewState: func(player.Key) *state.State { return new(state.State) }, Logger: logger, Runtime: actor.Options{MailboxSize: 64, MailboxBytes: 1 << 20, MaxKeys: 1000, MaxQueued: 10000, MaxQueuedBytes: 64 << 20}})
	if err != nil {
		return nil, err
	}
	s, err := server.New(server.Options{Players: p, Logger: logger, TCPAddr: tcpAddr, HTTPAddr: httpAddr, SweepInterval: 10 * time.Second, Transport: transport.Options{MaxFrameBytes: 256 << 10, MaxConnections: 1000, OutboundMessages: 64, OutboundBytes: 1 << 20, RequestsPerSecond: 50, RequestBurst: 100, HandshakeTimeout: 5 * time.Second, IdleTimeout: time.Minute, WriteTimeout: 5 * time.Second, RequestTimeout: 3 * time.Second}})
	if err != nil {
		_ = p.Drain(context.Background())
		return nil, err
	}
	return s, nil
}
