package campaign

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/bootstrap"

	"pj0.local/server/gen/configdata"
	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/backpack"
	"pj0.local/server/internal/game/state"
)

func ClearCampaignStage(ctx context.Context, p *state.Player, req *api.ClearCampaignStageRequest) (*api.ClearCampaignStageResponse, error) {
	progress, err := campaignProgress(p)
	if err != nil {
		return nil, err
	}
	if progress == nil {
		return &api.ClearCampaignStageResponse{Result: api.CampaignResult_CAMPAIGN_RESULT_ROLE_REQUIRED}, nil
	}
	snapshot, ok := bootstrap.SnapshotFromContext[*configdata.Snapshot](ctx)
	if !ok {
		return nil, errors.New("请求缺少配置快照")
	}
	stage, configured := snapshot.LookupCampaignStage(req.StageId)
	response := &api.ClearCampaignStageResponse{HighestCleared: progress.HighestCleared}
	if !configured || stage.MapType != configdata.MapTypeSolo {
		response.Result = api.CampaignResult_CAMPAIGN_RESULT_INVALID_STAGE
		return response, nil
	}
	run := progress.ActiveRun
	hasRun := req.GetRunId() != ""
	if hasRun {
		now := time.Now().UnixMilli()
		if run == nil || run.ID != req.GetRunId() || run.StageID != stage.ID || now >= run.ExpiresUnixMs {
			response.Result = api.CampaignResult_CAMPAIGN_RESULT_INVALID_RUN
			return response, nil
		}
		if now < run.EarliestUnixMs {
			response.Result = api.CampaignResult_CAMPAIGN_RESULT_RUN_NOT_READY
			return response, nil
		}
	}
	if stage.ID > progress.HighestCleared && stage.ID != snapshot.NextSoloStage(progress.HighestCleared) {
		response.Result = api.CampaignResult_CAMPAIGN_RESULT_LOCKED_STAGE
		return response, nil
	}

	challenge := hasRun && run.Challenge
	firstClear := !challenge && stage.ID > progress.HighestCleared
	stageKey := strconv.Itoa(int(stage.ID))
	workshop := !challenge && len(stage.WorkshopRewards) > 0 && !progress.WorkshopClaimed[stageKey]
	// 兼容升级前已保存的通关请求，重打奖励仍要求服务端开战凭证。
	if !hasRun && !firstClear && !workshop {
		return response, nil
	}
	rewards := make(map[int32]int32)
	if firstClear {
		maps.Copy(rewards, stage.FirstClearRewards)
	} else if hasRun {
		multiplier := int32(1)
		if challenge {
			multiplier = configdata.CampaignChallengeRewardMultiplier
		}
		for id, quantity := range stage.RepeatClearRewards {
			rewards[id] = quantity * multiplier
		}
	}
	if workshop {
		for id, quantity := range stage.WorkshopRewards {
			rewards[id] += quantity
		}
	}

	// 奖励、通关进度和凭证核销由同一个同步写事务提交。
	if err := backpack.Grant(ctx, p, rewards); err != nil {
		if errors.Is(err, backpack.ErrBackpackFull) {
			response.Result = api.CampaignResult_CAMPAIGN_RESULT_BACKPACK_FULL
			return response, nil
		}
		return nil, err
	}
	if firstClear {
		progress.HighestCleared = stage.ID
		response.HighestCleared = stage.ID
	}
	if workshop {
		progress.WorkshopClaimed = maps.Clone(progress.WorkshopClaimed)
		if progress.WorkshopClaimed == nil {
			progress.WorkshopClaimed = make(map[string]bool)
		}
		progress.WorkshopClaimed[stageKey] = true
	}
	if hasRun {
		progress.ActiveRun = nil
	}
	response.Rewards = describeRewards(snapshot, rewards)
	return response, nil
}

func describeRewards(snapshot *configdata.Snapshot, rewards map[int32]int32) []*api.CampaignReward {
	var result []*api.CampaignReward
	for _, id := range slices.Sorted(maps.Keys(rewards)) {
		item, _ := snapshot.LookupItem(id)
		result = append(result, &api.CampaignReward{
			ItemId: id, Name: item.Name, Quantity: rewards[id],
		})
	}
	return result
}
