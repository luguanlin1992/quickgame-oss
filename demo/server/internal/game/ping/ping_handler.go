// Package ping 提供用于客户端联调的心跳命令。
package ping

import (
	"context"
	"time"

	gamev1 "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
)

// Ping 返回当前服务端时间戳，不读取或修改连接状态。
func Ping(_ context.Context, _ *state.Player, _ *gamev1.PingRequest) (*gamev1.PingResponse, error) {
	return &gamev1.PingResponse{ServerUnixMilli: time.Now().UnixMilli()}, nil
}
