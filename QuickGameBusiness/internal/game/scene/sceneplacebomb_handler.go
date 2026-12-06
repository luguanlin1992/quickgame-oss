package scene

import (
	"context"
	"errors"
	api "example.local/demo/gen/client/v1"
	state "example.local/demo/internal/game/state"
)

// ScenePlaceBomb 将客户端递增输入序号和当前成员凭据交给权威场景服务。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
// @stateless 承诺本函数不依赖、不保留玩家临时状态。
func ScenePlaceBomb(ctx context.Context, p *state.Player, req *api.ScenePlaceBombRequest) (*api.ScenePlaceBombResponse, error) {
	if req == nil || req.Membership == "" || req.InputSequence == 0 {
		return nil, errors.New("scene membership and input sequence are required")
	}
	gateway, identity, err := requestGateway(ctx)
	if err != nil {
		return nil, err
	}
	return gateway.PlaceBomb(ctx, identity, req)
}
