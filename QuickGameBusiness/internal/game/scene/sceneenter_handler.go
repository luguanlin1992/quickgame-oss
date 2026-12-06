package scene

import (
	"context"
	"errors"
	api "example.local/demo/gen/client/v1"
	state "example.local/demo/internal/game/state"
)

// SceneEnter 进入共享场景；同一会话的重试必须复用 enter_sequence。。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
// @stateless 承诺本函数不依赖、不保留玩家临时状态。
func SceneEnter(ctx context.Context, p *state.Player, req *api.SceneEnterRequest) (*api.SceneEnterResponse, error) {
	if req == nil || req.EnterSequence == 0 {
		return nil, errors.New("scene enter sequence is required")
	}
	gateway, identity, err := requestGateway(ctx)
	if err != nil {
		return nil, err
	}
	return gateway.Enter(ctx, identity, req)
}
