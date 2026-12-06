package backpack

import (
	"context"

	api "pj0.local/server/gen/game/v1"
	state "pj0.local/server/internal/game/state"
)

// OrganizeBackpack 整理背包。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
// 持久化事务与 operation_id 幂等回放由框架处理，业务不要绕过此边界。
func OrganizeBackpack(ctx context.Context, p *state.Player, _ *api.OrganizeBackpackRequest) (*api.OrganizeBackpackResponse, error) {
	snapshot, stored, err := loadBackpack(ctx, p)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return &api.OrganizeBackpackResponse{Result: api.BackpackResult_BACKPACK_RESULT_ROLE_REQUIRED}, nil
	}
	bag := initializedBackpack(snapshot, *stored)
	organizeSlots(&bag, snapshot.LookupItem)
	*stored = bag
	return &api.OrganizeBackpackResponse{Backpack: describeBackpack(snapshot, bag, nextExpansion(snapshot, bag))}, nil
}
