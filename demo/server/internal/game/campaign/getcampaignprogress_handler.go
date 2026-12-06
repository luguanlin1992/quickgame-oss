package campaign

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

// campaignProgress 在已建角的玩家实体会话中读取进度。
func campaignProgress(p *state.Player) (*models.CampaignProgress, error) {
	role, err := entity.Get[models.Role](p.Entities)
	if err != nil || role.RoleName == "" {
		return nil, err
	}
	return entity.Get[models.CampaignProgress](p.Entities)
}

func GetCampaignProgress(ctx context.Context, p *state.Player, _ *api.GetCampaignProgressRequest) (*api.GetCampaignProgressResponse, error) {
	progress, err := campaignProgress(p)
	if err != nil {
		return nil, err
	}
	if progress == nil {
		return &api.GetCampaignProgressResponse{Result: api.CampaignResult_CAMPAIGN_RESULT_ROLE_REQUIRED}, nil
	}
	snapshot, ok := bootstrap.SnapshotFromContext[*configdata.Snapshot](ctx)
	if !ok {
		return nil, errors.New("请求缺少配置快照")
	}
	response := &api.GetCampaignProgressResponse{HighestCleared: progress.HighestCleared}
	for _, stage := range snapshot.CampaignStages() {
		response.Stages = append(response.Stages, describeStage(snapshot, stage))
	}
	return response, nil
}

func describeStage(snapshot *configdata.Snapshot, stage configdata.CampaignStage) *api.CampaignStageDefinition {
	definition := &api.CampaignStageDefinition{
		Id: stage.ID, MapType: stage.MapType, Name: stage.Name, DurationMs: stage.DurationMs,
		BossMonsterId: stage.BossMonsterId, BossFirstWarningMs: stage.BossFirstWarningMs,
		BossWarningMs: stage.BossWarningMs, BossRecoveryMs: stage.BossRecoveryMs,
		Waves:              make([]*api.CampaignWaveDefinition, 0, len(stage.Waves)),
		RepeatClearRewards: describeRewards(snapshot, stage.RepeatClearRewards),
	}
	for _, wave := range stage.Waves {
		definition.Waves = append(definition.Waves, &api.CampaignWaveDefinition{
			AtMs: wave.AtMs, IntervalMs: wave.IntervalMs, Amount: wave.Amount, MonsterId: wave.MonsterId,
		})
	}
	return definition
}
