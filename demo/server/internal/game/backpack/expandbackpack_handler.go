package backpack

import (
	"context"

	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
)

func ExpandBackpack(ctx context.Context, p *state.Player, req *api.ExpandBackpackRequest) (*api.ExpandBackpackResponse, error) {
	snapshot, stored, err := loadBackpack(ctx, p)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return &api.ExpandBackpackResponse{Result: api.BackpackResult_BACKPACK_RESULT_ROLE_REQUIRED}, nil
	}
	bag := initializedBackpack(snapshot, *stored)
	next := nextExpansion(snapshot, bag)
	result := api.BackpackResult_BACKPACK_RESULT_OK
	switch {
	case req.GetExpectedLevel() != bag.ExpansionLevel:
		result = api.BackpackResult_BACKPACK_RESULT_LEVEL_CHANGED
	case next == nil:
		result = api.BackpackResult_BACKPACK_RESULT_MAX_LEVEL
	case !consumeItems(&bag, next.Costs):
		result = api.BackpackResult_BACKPACK_RESULT_INSUFFICIENT_ITEMS
	default:
		bag.Capacity += next.ExtraSlots
		bag.ExpansionLevel++
		*stored = bag
		next = nextExpansion(snapshot, bag)
	}
	return &api.ExpandBackpackResponse{Result: result, Backpack: describeBackpack(snapshot, bag, next)}, nil
}
