package player

import (
	"context"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"time"
)

// NotificationOptions 控制成功命令的事务后副作用，Send 必须自身有并发准入限制。
type NotificationOptions struct {
	Registry              *notification.Registry
	Send                  func(context.Context, ownership.Key, notification.Message) error
	Context               context.Context // 服务生命周期，不继承客户端断线取消；nil 使用 Background。
	Timeout               time.Duration
	MaxMessages, MaxBytes int
}

func (s *Service[S]) sendEffects(effects []notification.Effect) {
	if s.notifications == nil || len(effects) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(s.notifications.Context, s.notifications.Timeout)
	defer cancel()
	for _, effect := range effects {
		if err := s.notifications.Send(ctx, effect.Key, effect.Message); err != nil {
			s.log.Warn("事务后通知未确认接纳", "realm_id", effect.Key.RealmID, "player_id", effect.Key.PlayerID, "command", effect.Message.Command, "error", err)
		}
	}
}
