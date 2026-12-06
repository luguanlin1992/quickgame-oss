// Package notify 演示对其他玩家产生作用的安全方式：提交后发送跨节点在线通知。
// 它不直接修改目标玩家状态，也无历史记录或可靠交付承诺。
package notify

import (
	"context"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"unicode/utf8"
)

// RegisterPush 注册项目可发送的独立推送类型，交给框架前须冻结。
func RegisterPush(r *notification.Registry) error {
	return r.Register(uint32(gamev1.PushCommand_PUSH_NOTICE), &gamev1.NoticePush{})
}

// NotifySend 收集通知意图，实际发送由框架在事务/归属锁释放后执行。
func NotifySend(ctx context.Context, _ *state.Player, req *gamev1.NotifySendRequest) (*gamev1.NotifySendResponse, error) {
	from, ok := notification.Player(ctx)
	if !ok || req.RealmId == 0 || req.PlayerId <= 0 || req.Text == "" || len(req.Text) > 1024 || !utf8.ValidString(req.Text) {
		return nil, dispatch.ErrBadRequest
	}
	err := notification.Defer(ctx, ownership.Key{RealmID: req.RealmId, PlayerID: req.PlayerId}, uint32(gamev1.PushCommand_PUSH_NOTICE), &gamev1.NoticePush{FromRealmId: from.RealmID, FromPlayerId: from.PlayerID, Text: req.Text})
	if err != nil {
		return nil, err
	}
	return &gamev1.NotifySendResponse{Queued: true}, nil
}
