package backpack

import (
	"context"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"pj0.local/server/models"

	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
)

func GetBackpack(ctx context.Context, p *state.Player, _ *api.GetBackpackRequest) (*api.GetBackpackResponse, error) {
	snapshot, stored, err := loadBackpack(ctx, p)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		return &api.GetBackpackResponse{Result: api.BackpackResult_BACKPACK_RESULT_ROLE_REQUIRED}, nil
	}
	equipment, err := entity.Get[models.Equipment](p.Entities)
	if err != nil {
		return nil, err
	}
	bag := initializedBackpack(snapshot, *stored)
	return &api.GetBackpackResponse{Backpack: describeBackpack(snapshot, bag, nextExpansion(snapshot, bag)), Equipment: describeEquipment(snapshot, bag, equipment)}, nil
}
