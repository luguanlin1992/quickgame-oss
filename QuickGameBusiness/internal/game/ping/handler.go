// Package ping 提供轻量心跳命令。
package ping

import (
	"context"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"time"
)

// Ping 返回服务端时间戳，不修改玩家状态。
func Ping(_ context.Context, _ *state.Player, _ *gamev1.PingRequest) (*gamev1.PingResponse, error) {
	return &gamev1.PingResponse{ServerUnixMilli: time.Now().UnixMilli()}, nil
}
