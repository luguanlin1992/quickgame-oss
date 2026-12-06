package scene

import (
	"context"
	api "example.local/demo/gen/client/v1"
	state "example.local/demo/internal/game/state"
)

// SceneRooms 查询当前认证区服可用房间；请求不接收区服或内部地址。。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
// @stateless 承诺本函数不依赖、不保留玩家临时状态。
func SceneRooms(ctx context.Context, p *state.Player, req *api.SceneRoomsRequest) (*api.SceneRoomsResponse, error) {
	gateway, identity, err := requestGateway(ctx)
	if err != nil {
		return nil, err
	}
	return gateway.Rooms(ctx, identity, req)
}
