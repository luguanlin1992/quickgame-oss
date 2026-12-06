// Package gm 提供仅用于调试启动的当前玩家 GM 命令。
package gm

import (
	"context"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/game/tables"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"strconv"
	"strings"
)

var errUnknownAction = errors.New("unknown gm action")

type debugContextKey struct{}

// WithDebug 将进程调试开关绑定到请求上下文；事务工作副本不会携带玩家临时状态字段。
func WithDebug(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, debugContextKey{}, enabled)
}

func debugEnabled(ctx context.Context) bool {
	enabled, _ := ctx.Value(debugContextKey{}).(bool)
	return enabled
}

// GMExecute 按 action 分发 GM 操作；params 只在具体动作内按空格切分。
// GM 只修改当前登录玩家，持久化、锁和幂等均由外层玩家事务负责。
func GMExecute(ctx context.Context, p *state.Player, req *gamev1.GMExecuteRequest) (*gamev1.GMExecuteResponse, error) {
	if p == nil || !debugEnabled(ctx) {
		return nil, errors.New("gm is available only in debug mode")
	}
	if p.Assets == nil || strings.TrimSpace(req.GetAction()) == "" {
		return nil, dispatch.ErrBadRequest
	}
	response := &gamev1.GMExecuteResponse{OperationId: req.GetOperationId(), Action: req.GetAction()}
	switch req.GetAction() {
	case "addCoin":
		amount, err := parseOneInt(req.GetParams())
		if err != nil || p.Assets.AddCoins(amount) != nil {
			return nil, dispatch.ErrBadRequest
		}
	case "addItem":
		itemID, quantity, err := parseTwoInts(req.GetParams())
		if err != nil {
			return nil, dispatch.ErrBadRequest
		}
		item, ok := tables.FromContext(ctx).Items(itemID)
		if !ok || p.Assets.Add(itemID, quantity, item.MaxStack) != nil {
			return nil, dispatch.ErrBadRequest
		}
		response.ItemId = itemID
		response.ItemCount = p.Assets.Count(itemID)
	default:
		return nil, errUnknownAction
	}
	response.Balance = p.Assets.Balance()
	return response, nil
}

func parseOneInt(params string) (int64, error) {
	fields := strings.Fields(params)
	if len(fields) != 1 {
		return 0, errors.New("one parameter required")
	}
	return strconv.ParseInt(fields[0], 10, 64)
}

func parseTwoInts(params string) (int64, int64, error) {
	fields := strings.Fields(params)
	if len(fields) != 2 {
		return 0, 0, errors.New("two parameters required")
	}
	a, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0, 0, err
	}
	b, err := strconv.ParseInt(fields[1], 10, 64)
	return a, b, err
}
