package server

import (
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
)

// SendPush 是玩家层使用的连接投递适配；不负责归属校验，业务应使用通知服务。
func (s *Server) SendPush(id uint64, msg *fw.Envelope) error {
	err := s.tcp.Send(id, msg)
	switch {
	case errors.Is(err, session.ErrClosed):
		return notification.ErrOffline
	case errors.Is(err, transport.ErrBackpressure):
		return notification.ErrBackpressure
	case errors.Is(err, transport.ErrDraining):
		return notification.ErrDraining
	case errors.Is(err, wire.ErrFrameSize):
		return notification.ErrInvalidMessage
	}
	return err
}
