package scene

import (
	"context"
	"errors"
	api "example.local/demo/gen/client/v1"
	state "example.local/demo/internal/game/state"
)

// SceneSnapshot 显式重同步当前成员的完整局部 AOI，不创建成员或延长成员有效期。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
// @stateless 承诺本函数不依赖、不保留玩家临时状态。
func SceneSnapshot(ctx context.Context, p *state.Player, req *api.SceneSnapshotRequest) (*api.SceneSnapshotResponse, error) {
	if req == nil || req.Membership == "" {
		return nil, errors.New("scene membership is required")
	}
	gateway, identity, err := requestGateway(ctx)
	if err != nil {
		return nil, err
	}
	return gateway.Snapshot(ctx, identity, req)
}
