package scene

import (
	"context"
	"errors"

	api "example.local/demo/gen/client/v1"
	state "example.local/demo/internal/game/state"
)

// SceneLeaderboard 查询认证身份所属区服的前十名，协议不接受调用方指定 realm。
// @stateless
func SceneLeaderboard(ctx context.Context, _ *state.Player, req *api.SceneLeaderboardRequest) (*api.SceneLeaderboardResponse, error) {
	if req == nil {
		return nil, errors.New("leaderboard request is required")
	}
	gateway, identity, err := requestGateway(ctx)
	if err != nil {
		return nil, err
	}
	return gateway.Leaderboard(ctx, identity, req)
}
