// Package framesync 向已登录客户端提供帧同步服务的连接地址。
package framesync

import (
	"context"
	"errors"

	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/internal/platform/config"
)

type endpointsKey struct{}

type Lookup func(context.Context) ([]config.FrameSyncEndpoints, error)

// WithLookup 将当前部署使用的帧同步地址查询交给协议处理函数。
func WithLookup(ctx context.Context, lookup Lookup) context.Context {
	return context.WithValue(ctx, endpointsKey{}, lookup)
}

func GetFrameSyncEndpoints(ctx context.Context, _ *state.Player, _ *api.GetFrameSyncEndpointsRequest) (*api.GetFrameSyncEndpointsResponse, error) {
	lookup, ok := ctx.Value(endpointsKey{}).(Lookup)
	if !ok {
		return nil, errors.New("未装配帧同步服务查询")
	}
	nodes, err := lookup(ctx)
	if err != nil {
		return nil, err
	}
	response := &api.GetFrameSyncEndpointsResponse{}
	for _, node := range nodes {
		response.Instances = append(response.Instances, &api.FrameSyncEndpoint{WebsocketUrl: node.WebSocketURL, KcpUrl: node.KCPURL})
	}
	if len(response.Instances) > 0 {
		response.WebsocketUrl = response.Instances[0].WebsocketUrl
		response.KcpUrl = response.Instances[0].KcpUrl
	}
	return response, nil
}
