// Package counter 演示只修改当前玩家内存状态的业务，不用于真实货币。
package counter

import (
	"context"
	"math"

	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
)

// CounterAdd 更新进程内演示计数器；它不参与数据库事务或失败回滚。
func CounterAdd(_ context.Context, p *state.Player, req *gamev1.CounterAddRequest) (*gamev1.CounterAddResponse, error) {
	delta := req.Delta
	if delta == 0 || delta < -1000000 || delta > 1000000 ||
		delta > 0 && p.Counter > math.MaxInt64-delta || delta < 0 && p.Counter < -delta {
		return nil, dispatch.ErrBadRequest
	}
	p.Counter += delta
	return &gamev1.CounterAddResponse{Value: p.Counter}, nil
}

// CounterGet 返回玩家当前的进程内演示计数器值。
func CounterGet(_ context.Context, p *state.Player, _ *gamev1.CounterGetRequest) (*gamev1.CounterGetResponse, error) {
	return &gamev1.CounterGetResponse{Value: p.Counter}, nil
}

// CounterReset 清零进程内演示计数器；协议注册由 counter.proto 自动生成。
func CounterReset(_ context.Context, p *state.Player, _ *gamev1.CounterResetRequest) (*gamev1.CounterResetResponse, error) {
	p.Counter = 0
	return &gamev1.CounterResetResponse{Value: p.Counter}, nil
}
