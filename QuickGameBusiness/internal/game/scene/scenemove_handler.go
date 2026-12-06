package scene

import (
	"context"
	"errors"
	api "example.local/demo/gen/client/v1"
	state "example.local/demo/internal/game/state"
)

// SceneMove 提交场景移动输入；方向由服务端归一化并以 input_sequence 丢弃乱序输入。。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
// @stateless 承诺本函数不依赖、不保留玩家临时状态。
func SceneMove(ctx context.Context, p *state.Player, req *api.SceneMoveRequest) (*api.SceneMoveResponse, error) {
	if req == nil || req.Membership == "" || req.InputSequence == 0 {
		return nil, errors.New("scene membership and input sequence are required")
	}
	gateway, identity, err := requestGateway(ctx)
	if err != nil {
		return nil, err
	}
	return gateway.Move(ctx, identity, req)
}
