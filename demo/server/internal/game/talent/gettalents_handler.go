package talent

import (
	"context"
	"errors"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/bootstrap"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"

	"pj0.local/server/gen/configdata"

	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/models"
)

func GetTalents(ctx context.Context, p *state.Player, _ *api.GetTalentsRequest) (*api.GetTalentsResponse, error) {
	role, nodes, earned, err := loadTalents(ctx, p)
	if err != nil {
		return nil, err
	}
	if role == nil {
		return &api.GetTalentsResponse{Result: api.TalentResult_TALENT_RESULT_ROLE_REQUIRED}, nil
	}
	return &api.GetTalentsResponse{State: describeTalents(nodes, role.Talents, earned)}, nil
}

func loadTalents(ctx context.Context, p *state.Player) (*models.Role, []configdata.BattleTalent, int32, error) {
	role, err := entity.Get[models.Role](p.Entities)
	if err != nil || role.RoleName == "" {
		return nil, nil, 0, err
	}
	progress, err := entity.Get[models.CampaignProgress](p.Entities)
	if err != nil {
		return nil, nil, 0, err
	}
	snapshot, ok := bootstrap.SnapshotFromContext[*configdata.Snapshot](ctx)
	if !ok {
		return nil, nil, 0, errors.New("请求缺少配置快照")
	}
	var earned int32
	for id := int32(1); id <= progress.HighestCleared; id++ {
		stage, ok := snapshot.LookupCampaignStage(id)
		if !ok {
			break
		}
		if stage.MapType == configdata.MapTypeSolo {
			earned++
		}
	}
	return role, snapshot.BattleTalents(), earned, nil
}

func describeTalents(nodes []configdata.BattleTalent, ranks map[string]int32, earned int32) *api.TalentState {
	out := &api.TalentState{AvailablePoints: available(ranks, earned)}
	for _, node := range nodes {
		out.Nodes = append(out.Nodes, &api.TalentNode{
			Id: node.Code, Name: node.Name, Description: node.Description, Rank: min(ranks[node.Code], node.MaxRank), MaxRank: node.MaxRank,
		})
	}
	return out
}
