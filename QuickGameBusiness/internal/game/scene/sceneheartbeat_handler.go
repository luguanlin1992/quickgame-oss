package scene

import (
	"context"
	"errors"
	api "example.local/demo/gen/client/v1"
	state "example.local/demo/internal/game/state"
)

// SceneHeartbeat 续租当前场景成员，并让网关回报场景最近发出的补丁序号。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
// @stateless 承诺本函数不依赖、不保留玩家临时状态。
func SceneHeartbeat(ctx context.Context, p *state.Player, req *api.SceneHeartbeatRequest) (*api.SceneHeartbeatResponse, error) {
	if req == nil || req.Membership == "" {
		return nil, errors.New("scene membership is required")
	}
	gateway, identity, err := requestGateway(ctx)
	if err != nil {
		return nil, err
	}
	return gateway.Heartbeat(ctx, identity, req)
}
