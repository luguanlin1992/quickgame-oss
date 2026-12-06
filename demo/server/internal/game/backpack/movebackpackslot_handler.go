package backpack

import (
	"context"

	api "pj0.local/server/gen/game/v1"
	state "pj0.local/server/internal/game/state"
	"pj0.local/server/models"
)

// MoveBackpackSlot 移动背包格子。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
// 持久化事务与 operation_id 幂等回放由框架处理，业务不要绕过此边界。
func MoveBackpackSlot(ctx context.Context, p *state.Player, req *api.MoveBackpackSlotRequest) (*api.MoveBackpackSlotResponse, error) {
	snapshot, stored, err := loadBackpack(ctx, p)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return &api.MoveBackpackSlotResponse{Result: api.BackpackResult_BACKPACK_RESULT_ROLE_REQUIRED}, nil
	}

	bag := initializedBackpack(snapshot, *stored)
	source, target := req.GetSource(), req.GetTarget()
	from, to := source.GetSlot(), target.GetSlot()
	result := api.BackpackResult_BACKPACK_RESULT_OK
	switch {
	case from < 1 || from > bag.Capacity || to < 1 || to > bag.Capacity ||
		from == to || source.GetItemId() <= 0 || source.GetQuantity() <= 0:
		result = api.BackpackResult_BACKPACK_RESULT_INVALID_SLOT
	case !matchesSlot(bag.Slots[slotKey(from)], source) || !matchesSlot(bag.Slots[slotKey(to)], target):
		result = api.BackpackResult_BACKPACK_RESULT_SLOT_CHANGED
	default:
		fromKey, toKey := slotKey(from), slotKey(to)
		displaced, occupied := bag.Slots[toKey]
		bag.Slots[toKey] = bag.Slots[fromKey]
		if occupied {
			bag.Slots[fromKey] = displaced
		} else {
			delete(bag.Slots, fromKey)
		}
		*stored = bag
	}
	return &api.MoveBackpackSlotResponse{Result: result, Backpack: describeBackpack(snapshot, bag, nextExpansion(snapshot, bag))}, nil
}

func matchesSlot(stack models.BackpackStack, expected *api.BackpackSlot) bool {
	return stack.ItemID == expected.GetItemId() && stack.Quantity == expected.GetQuantity() && matchesGrowth(stack.Growth, expected.GetGrowth())
}
