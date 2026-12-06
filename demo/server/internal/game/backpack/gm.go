package backpack

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"pj0.local/server/internal/game/gm"
	"pj0.local/server/internal/game/state"
)

// RegisterGM 注册背包模块的调试命令。命令参数均为道具 ID 和数量。
func RegisterGM(r *gm.Registry) error {
	if err := r.Register("backpack.addItem", gmAddItem); err != nil {
		return err
	}
	return r.Register("backpack.removeItem", gmRemoveItem)
}

func gmAddItem(ctx context.Context, p *state.Player, params string) error {
	itemID, quantity, err := parseGMItem(params)
	if err != nil {
		return err
	}
	err = Grant(ctx, p, map[int32]int32{itemID: quantity})
	switch {
	case errors.Is(err, ErrRoleRequired), errors.Is(err, ErrInvalidItem), errors.Is(err, ErrBackpackFull):
		return gm.Rejection(err.Error())
	default:
		return err
	}
}

func gmRemoveItem(ctx context.Context, p *state.Player, params string) error {
	itemID, quantity, err := parseGMItem(params)
	if err != nil {
		return err
	}
	snapshot, stored, err := loadBackpack(ctx, p)
	if err != nil {
		return err
	}
	if stored == nil {
		return gm.Rejection("删除道具前必须创建角色")
	}
	bag := initializedBackpack(snapshot, *stored)
	// 以存档中的道具为准，允许清理已停用或移除配置的旧道具。
	if !consumeItems(&bag, map[int32]int32{itemID: quantity}) {
		return gm.Rejection("背包中的道具数量不足")
	}
	*stored = bag
	return nil
}

func parseGMItem(params string) (itemID, quantity int32, err error) {
	fields := strings.Fields(params)
	if len(fields) != 2 {
		return 0, 0, gm.ErrInvalidArgument
	}
	id, idErr := strconv.ParseInt(fields[0], 10, 32)
	count, countErr := strconv.ParseInt(fields[1], 10, 32)
	if idErr != nil || countErr != nil || id <= 0 || count <= 0 {
		return 0, 0, gm.ErrInvalidArgument
	}
	return int32(id), int32(count), nil
}
