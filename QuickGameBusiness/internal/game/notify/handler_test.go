package notify

import (
	"context"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/protobuf/proto"
	"testing"
)

func TestSendUsesTrustedIdentityAndDefers(t *testing.T) {
	r := notification.NewRegistry(2048)
	r.Register(uint32(gamev1.PushCommand_PUSH_NOTICE), &gamev1.NoticePush{})
	r.Freeze()
	ctx, scope := notification.NewScope(notification.WithPlayer(context.Background(), ownership.Key{RealmID: 1, PlayerID: 7}), r, 16, 4096)
	_, err := NotifySend(ctx, &state.Player{}, &gamev1.NotifySendRequest{RealmId: 1, PlayerId: 8, Text: "你好"})
	if err != nil {
		t.Fatal(err)
	}
	effects := scope.Seal(true)
	if len(effects) != 1 || effects[0].Key.PlayerID != 8 {
		t.Fatal(effects)
	}
	var notice gamev1.NoticePush
	proto.Unmarshal(effects[0].Message.Body, &notice)
	if notice.FromPlayerId != 7 || notice.Text != "你好" {
		t.Fatal(&notice)
	}
	if _, err := NotifySend(ctx, &state.Player{}, &gamev1.NotifySendRequest{RealmId: 1, PlayerId: 0, Text: "hi"}); err == nil {
		t.Fatal("invalid target accepted")
	}
}
