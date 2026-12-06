package campaign

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/bootstrap"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"

	"pj0.local/server/gen/configdata"
	api "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/internal/game/talent"
	"pj0.local/server/models"
)

const campaignRunSettlementWindow = 24 * time.Hour

// StartCampaignBattle 生成开战快照，并为单人战斗持久化结算凭证。
func StartCampaignBattle(ctx context.Context, p *state.Player, req *api.StartCampaignBattleRequest) (*api.StartCampaignBattleResponse, error) {
	progress, err := campaignProgress(p)
	if err != nil {
		return nil, err
	}
	if progress == nil {
		return &api.StartCampaignBattleResponse{Result: api.CampaignResult_CAMPAIGN_RESULT_ROLE_REQUIRED}, nil
	}
	snapshot, ok := bootstrap.SnapshotFromContext[*configdata.Snapshot](ctx)
	if !ok {
		return nil, errors.New("请求缺少配置快照")
	}
	stage, ok := snapshot.LookupCampaignStage(req.GetStageId())
	if !ok {
		return &api.StartCampaignBattleResponse{Result: api.CampaignResult_CAMPAIGN_RESULT_INVALID_STAGE}, nil
	}
	if req.GetChallenge() && (stage.MapType != configdata.MapTypeSolo || stage.ID > progress.HighestCleared) {
		return &api.StartCampaignBattleResponse{Result: api.CampaignResult_CAMPAIGN_RESULT_CHALLENGE_LOCKED}, nil
	}
	if stage.MapType == configdata.MapTypeSolo && stage.ID > progress.HighestCleared && stage.ID != snapshot.NextSoloStage(progress.HighestCleared) {
		return &api.StartCampaignBattleResponse{Result: api.CampaignResult_CAMPAIGN_RESULT_LOCKED_STAGE}, nil
	}

	// 合作关使用统一的初始属性，两端用同一开战快照。
	level := int32(1)
	attributes := snapshot.InitialBattleAttributes(level, nil)
	var weaponAttack *api.WeaponAttackDefinition
	if stage.MapType == configdata.MapTypeSolo {
		role, err := entity.Get[models.Role](p.Entities)
		if err != nil {
			return nil, err
		}
		equipment, err := entity.Get[models.Equipment](p.Entities)
		if err != nil {
			return nil, err
		}
		level = max(1, role.Level)
		attributes = snapshot.BattleAttributesWithEquipment(level, equipment.Slots, func(slot string) (int32, int32) {
			growth := equipment.Growth[slot].Normalized()
			return growth.Level, growth.Quality
		})
		talent.Apply(snapshot.BattleTalents(), attributes, role.Talents)
		if weapon, ok := snapshot.LookupEquipment(equipment.Slots["weapon"]); ok && weapon.Slot == "weapon" {
			attack := configdata.EquipmentWeaponAttack(weapon, equipment.Growth["weapon"].Quality)
			item, _ := snapshot.LookupItem(weapon.ID)
			weaponAttack = &api.WeaponAttackDefinition{Name: item.Name, ProjectileCount: attack.ProjectileCount,
				SpreadMilli: attack.SpreadMilli, HitLimit: attack.HitLimit, DamageBps: attack.DamageBps,
				IntervalBps: attack.IntervalBps, Range: attack.Range}
		}
	}
	progression, _ := snapshot.LookupBattleProgression(configdata.BattleProgressionID)
	setup := &api.CampaignBattleSetup{
		PlayerLevel: level, InitialAttributes: attributes, WeaponAttack: weaponAttack,
		Progression: &api.BattleProgressionDefinition{
			InitialXp: progression.InitialXp, XpPerLevel: progression.XpPerLevel, Attributes: progression.Attributes,
			CoopSkillChoiceInterval: progression.CoopSkillChoiceInterval,
			Modifiers:               progression.Modifiers,
		},
	}
	for _, row := range snapshot.BattleSkills() {
		setup.Skills = append(setup.Skills, &api.BattleSkillDefinition{
			Code: row.Code, Category: row.Category, Name: row.Name, Description: row.Description,
			MaxRank: row.MaxRank, Params: row.Params, Attributes: row.Attributes,
		})
	}
	for _, row := range snapshot.BattleMonsters() {
		setup.Monsters = append(setup.Monsters, &api.BattleMonsterDefinition{
			Id: row.ID, Kind: row.Kind, Health: row.Health, Speed: row.Speed, Radius: row.Radius, Damage: row.Damage, Xp: row.Xp,
			WindupMs: row.WindupMs, RecoveryMs: row.RecoveryMs, ChilledSpeedBps: row.ChilledSpeedBps,
			SlamDamage: row.SlamDamage, SlamDamagePerStage: row.SlamDamagePerStage,
			SlamRadius: row.SlamRadius, SlamRadiusPerStage: row.SlamRadiusPerStage,
		})
	}
	response := &api.StartCampaignBattleResponse{
		Stage: describeStage(snapshot, stage), Setup: setup, ConfigVersion: snapshot.Version(),
	}
	if stage.MapType == configdata.MapTypeSolo {
		earliest := time.Now().Add(time.Duration(stage.DurationMs) * time.Millisecond)
		run := &models.CampaignRun{
			ID: rand.Text(), StageID: stage.ID, Challenge: req.GetChallenge(),
			EarliestUnixMs: earliest.UnixMilli(), ExpiresUnixMs: earliest.Add(campaignRunSettlementWindow).UnixMilli(),
		}
		progress.ActiveRun = run
		response.RunId = run.ID
	}
	return response, nil
}
