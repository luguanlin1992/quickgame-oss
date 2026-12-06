package social

import (
	"context"
	api "example.local/demo/gen/client/v1"
	commandv1 "example.local/demo/gen/command/v1"
	state "example.local/demo/internal/game/state"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
)

// SocialLike 向目标玩家点赞。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
// @stateless 承诺本函数不依赖、不保留玩家临时状态。
func SocialLike(ctx context.Context, p *state.Player, req *api.SocialLikeRequest) (*api.SocialLikeResponse, error) {
	if req == nil || req.RealmId == 0 || req.PlayerId <= 0 || req.OperationId == "" {
		return nil, dispatch.ErrBadRequest
	}
	if err := playercmd.DeferSubmit(ctx, ownership.Key{RealmID: req.RealmId, PlayerID: req.PlayerId}, LikeReceivedCommand, req.OperationId, new(commandv1.LikeReceived)); err != nil {
		return nil, dispatch.ErrBadRequest
	}
	return &api.SocialLikeResponse{Accepted: true}, nil
}
