package configdata

import (
	"fmt"
	"io/fs"
	"maps"
	"math"
	"slices"
	"strings"
)

const (
	BackpackConfigID = 1
	MaxBackpackSlots = 1000
	MapTypeSolo      = "solo"
	MapTypeCoop      = "coop"

	CampaignChallengeRewardMultiplier = 2
)

// LoadGameSnapshot 检查道具引用、背包和主线关卡规则后才发布配置快照。
func LoadGameSnapshot(fsys fs.FS) (*Snapshot, error) {
	snapshot, err := LoadSnapshot(fsys)
	if err != nil {
		return nil, err
	}
	for id, item := range snapshot.tableItem {
		if id <= 0 || id != item.ID || item.MaxStack <= 0 {
			return nil, fmt.Errorf("Item[%d]: 道具编号或堆叠上限无效", id)
		}
	}
	base, ok := snapshot.LookupBackpack(BackpackConfigID)
	if !ok || len(snapshot.tableBackpack) != 1 || base.ID != BackpackConfigID ||
		base.InitialSlots <= 0 || base.InitialSlots > MaxBackpackSlots {
		return nil, fmt.Errorf("Backpack: 需要一条编号为 %d 的配置，初始格数为 1 至 %d", BackpackConfigID, MaxBackpackSlots)
	}
	if err := snapshot.validateItemAmounts(base.Rewards, base.InitialSlots); err != nil {
		return nil, fmt.Errorf("Backpack[%d].rewards: %w", base.ID, err)
	}
	capacity := base.InitialSlots
	for level := int32(1); int(level) <= len(snapshot.tableBackpackExpansion); level++ {
		tier, ok := snapshot.LookupBackpackExpansion(level)
		if !ok || tier.Level != level || tier.ExtraSlots <= 0 || tier.ExtraSlots > MaxBackpackSlots-capacity {
			return nil, fmt.Errorf("BackpackExpansion[%d]: 等级必须从 1 连续配置，且扩容后格数最多为 %d", level, MaxBackpackSlots)
		}
		if len(tier.Costs) == 0 {
			return nil, fmt.Errorf("BackpackExpansion[%d].costs: 至少配置一种消耗道具", level)
		}
		if err := snapshot.validateItemAmounts(tier.Costs, capacity); err != nil {
			return nil, fmt.Errorf("BackpackExpansion[%d].costs: %w", level, err)
		}
		capacity += tier.ExtraSlots
	}
	if len(snapshot.tableCampaignStage) == 0 {
		return nil, fmt.Errorf("CampaignStage: 至少配置一关")
	}
	if err := snapshot.validateBattleTables(); err != nil {
		return nil, err
	}
	nextSoloID := int32(1)
	for _, id := range slices.Sorted(maps.Keys(snapshot.tableCampaignStage)) {
		stage := snapshot.tableCampaignStage[id]
		if id <= 0 || stage.ID != id {
			return nil, fmt.Errorf("CampaignStage[%d]: 关卡编号必须为正且与配置索引一致", id)
		}
		switch stage.MapType {
		case MapTypeSolo:
			if id != nextSoloID {
				return nil, fmt.Errorf("CampaignStage[%d]: 单人关卡编号必须从 1 连续配置，预期 %d", id, nextSoloID)
			}
			nextSoloID++
			if len(stage.FirstClearRewards) == 0 {
				return nil, fmt.Errorf("CampaignStage[%d].firstClearRewards: 单人关至少配置一种奖励道具", id)
			}
		case MapTypeCoop:
			if len(stage.FirstClearRewards) != 0 || len(stage.WorkshopRewards) != 0 || len(stage.RepeatClearRewards) != 0 {
				return nil, fmt.Errorf("CampaignStage[%d]: 合作关不配置通关奖励", id)
			}
		default:
			return nil, fmt.Errorf("CampaignStage[%d].mapType: 未知关卡类型 %q", id, stage.MapType)
		}
		if err := snapshot.validateItemAmounts(stage.FirstClearRewards, capacity); err != nil {
			return nil, fmt.Errorf("CampaignStage[%d].firstClearRewards: %w", id, err)
		}
		if err := snapshot.validateItemAmounts(stage.WorkshopRewards, capacity); err != nil {
			return nil, fmt.Errorf("CampaignStage[%d].workshopRewards: %w", id, err)
		}
		if err := snapshot.validateItemAmounts(stage.RepeatClearRewards, capacity); err != nil {
			return nil, fmt.Errorf("CampaignStage[%d].repeatClearRewards: %w", id, err)
		}
		for _, group := range []struct {
			name       string
			rewards    map[int32]int32
			multiplier int32
			workshop   map[int32]int32
		}{
			{"首通奖励与工坊补给", stage.FirstClearRewards, 1, stage.WorkshopRewards},
			{"重打奖励与工坊补给", stage.RepeatClearRewards, 1, stage.WorkshopRewards},
			{"挑战奖励", stage.RepeatClearRewards, CampaignChallengeRewardMultiplier, nil},
		} {
			if err := snapshot.validateCampaignRewardGroup(group.rewards, group.multiplier, group.workshop, capacity); err != nil {
				return nil, fmt.Errorf("CampaignStage[%d] %s: %w", id, group.name, err)
			}
		}
		if err := snapshot.validateCampaignBattle(stage); err != nil {
			return nil, fmt.Errorf("CampaignStage[%d]: %w", id, err)
		}
	}
	return snapshot, nil
}

func (s *Snapshot) validateCampaignRewardGroup(rewards map[int32]int32, multiplier int32, workshop map[int32]int32, capacity int32) error {
	total := make(map[int32]int32, len(workshop)+len(rewards))
	for item, amount := range workshop {
		total[item] = amount
	}
	for item, amount := range rewards {
		quantity := int64(amount)*int64(multiplier) + int64(total[item])
		if quantity > math.MaxInt32 {
			return fmt.Errorf("道具 %d 数量超出上限", item)
		}
		total[item] = int32(quantity)
	}
	return s.validateItemAmounts(total, capacity)
}

// CampaignStages 按编号返回关卡配置，包含编号独立的合作关。
func (s *Snapshot) CampaignStages() []CampaignStage {
	out := make([]CampaignStage, 0, len(s.tableCampaignStage))
	for _, id := range slices.Sorted(maps.Keys(s.tableCampaignStage)) {
		out = append(out, cloneSnapshotValue(s.tableCampaignStage[id]))
	}
	return out
}

// NextSoloStage 返回连续编号的下一张单人关。
func (s *Snapshot) NextSoloStage(after int32) int32 {
	id := after + 1
	if id > 0 && s.tableCampaignStage[id].MapType == MapTypeSolo {
		return id
	}
	return 0
}

func (s *Snapshot) validateCampaignBattle(stage CampaignStage) error {
	if strings.TrimSpace(stage.Name) == "" || stage.DurationMs <= 0 ||
		stage.BossFirstWarningMs < 0 || stage.BossWarningMs <= 0 || stage.BossRecoveryMs <= 0 {
		return fmt.Errorf("关卡名称、首领登场时间或砸地节奏无效")
	}
	if boss, ok := s.LookupBattleMonster(stage.BossMonsterId); !ok || boss.Kind != "boss" {
		return fmt.Errorf("bossMonsterId: %d 必须引用首领怪物记录", stage.BossMonsterId)
	}
	if len(stage.Waves) == 0 || stage.Waves[0].AtMs != 0 {
		return fmt.Errorf("waves: 首段刷怪必须从 0 毫秒开始")
	}
	previous := int32(-1)
	for i, wave := range stage.Waves {
		if wave.AtMs <= previous || wave.AtMs >= stage.DurationMs || wave.IntervalMs <= 0 || wave.Amount <= 0 {
			return fmt.Errorf("waves[%d]: 开始时间必须递增且早于首领登场，间隔和数量必须为正", i)
		}
		if monster, ok := s.LookupBattleMonster(wave.MonsterId); !ok || monster.Kind == "boss" {
			return fmt.Errorf("waves[%d].monsterId: %d 必须引用普通怪物记录", i, wave.MonsterId)
		}
		previous = wave.AtMs
	}
	return nil
}

func (s *Snapshot) validateItemAmounts(items map[int32]int32, capacity int32) error {
	var slots int64
	for id, quantity := range items {
		item, ok := s.tableItem[id]
		if !ok || !item.Active || quantity <= 0 {
			return fmt.Errorf("道具 %d 未启用或数量无效", id)
		}
		slots += (int64(quantity) + int64(item.MaxStack) - 1) / int64(item.MaxStack)
		if slots > int64(capacity) {
			return fmt.Errorf("整组道具至少需要 %d 格，配置容量为 %d 格", slots, capacity)
		}
	}
	return nil
}
