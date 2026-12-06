package social

import (
	"context"
	"errors"
	api "example.local/demo/gen/client/v1"
	state "example.local/demo/internal/game/state"
	"example.local/demo/models"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
)

// SocialGet 查询当前玩家累计收到的点赞数。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
func SocialGet(_ context.Context, p *state.Player, _ *api.SocialGetRequest) (*api.SocialGetResponse, error) {
	if p == nil || p.Entities == nil {
		return nil, errors.New("点赞查询缺少玩家实体会话")
	}
	current, err := entity.Get[models.Social](p.Entities)
	if err != nil {
		return nil, err
	}
	return &api.SocialGetResponse{Likes: current.Likes}, nil
}
