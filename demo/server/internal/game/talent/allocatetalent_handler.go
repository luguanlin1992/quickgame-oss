package talent

import (
	"context"

	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
)

func AllocateTalent(ctx context.Context, p *state.Player, req *api.AllocateTalentRequest) (*api.AllocateTalentResponse, error) {
	role, nodes, earned, err := loadTalents(ctx, p)
	if err != nil {
		return nil, err
	}
	if role == nil {
		return &api.AllocateTalentResponse{Result: api.TalentResult_TALENT_RESULT_ROLE_REQUIRED}, nil
	}
	ranks, result := allocate(nodes, role.Talents, earned, req.GetTalentId())
	response := &api.AllocateTalentResponse{State: describeTalents(nodes, ranks, earned)}
	switch result {
	case allocated:
		role.Talents = ranks
	case noPoints:
		response.Result = api.TalentResult_TALENT_RESULT_NO_POINTS
	case maxRank:
		response.Result = api.TalentResult_TALENT_RESULT_MAX_RANK
	case invalidNode:
		response.Result = api.TalentResult_TALENT_RESULT_INVALID
	}
	return response, nil
}
