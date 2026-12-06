// Package scene 通过可信玩家身份访问共享场景，并装配客户端场景协议。
package scene

import (
	"context"
	"errors"

	api "example.local/demo/gen/client/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
)

// RequestIdentity 是玩家框架完成会话与归属校验后的身份快照。
type RequestIdentity = player.RequestIdentity

// Gateway 是客户端 handler 使用的场景业务边界。
type Gateway interface {
	Enter(context.Context, RequestIdentity, *api.SceneEnterRequest) (*api.SceneEnterResponse, error)
	Move(context.Context, RequestIdentity, *api.SceneMoveRequest) (*api.SceneMoveResponse, error)
	PlaceBomb(context.Context, RequestIdentity, *api.ScenePlaceBombRequest) (*api.ScenePlaceBombResponse, error)
	Heartbeat(context.Context, RequestIdentity, *api.SceneHeartbeatRequest) (*api.SceneHeartbeatResponse, error)
	Leave(context.Context, RequestIdentity, *api.SceneLeaveRequest) (*api.SceneLeaveResponse, error)
	Snapshot(context.Context, RequestIdentity, *api.SceneSnapshotRequest) (*api.SceneSnapshotResponse, error)
	Leaderboard(context.Context, RequestIdentity, *api.SceneLeaderboardRequest) (*api.SceneLeaderboardResponse, error)
	Rooms(context.Context, RequestIdentity, *api.SceneRoomsRequest) (*api.SceneRoomsResponse, error)
}

type gatewayContextKey struct{}

// WithGateway 向单条玩家请求注入场景依赖，调用方不得修改已发布的 gateway。
func WithGateway(ctx context.Context, gateway Gateway) context.Context {
	return context.WithValue(ctx, gatewayContextKey{}, gateway)
}

func requestGateway(ctx context.Context) (Gateway, RequestIdentity, error) {
	if ctx == nil {
		return nil, RequestIdentity{}, errors.New("scene request context is missing")
	}
	gateway, ok := ctx.Value(gatewayContextKey{}).(Gateway)
	if !ok || gateway == nil {
		return nil, RequestIdentity{}, errors.New("shared scene is disabled")
	}
	identity, ok := player.IdentityFromContext(ctx)
	if !ok || identity.Key.RealmID == 0 || identity.Key.PlayerID <= 0 || identity.Owner.NodeID == "" || identity.Owner.Epoch <= 0 || identity.SessionID == 0 || identity.Generation == 0 {
		return nil, RequestIdentity{}, errors.New("authenticated player identity is required")
	}
	return gateway, identity, nil
}
