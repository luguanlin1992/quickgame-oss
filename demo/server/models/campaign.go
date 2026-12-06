package models

// CampaignProgress 保存角色已连续通关的最高主线关卡。
//
//entity:player table=player_campaign_progress
type CampaignProgress struct {
	HighestCleared  int32           `json:"highest_cleared"`
	WorkshopClaimed map[string]bool `json:"workshop_claimed" db:"jsonb"`
	ActiveRun       *CampaignRun    `json:"active_run" db:"jsonb"`
}

// CampaignRun 保存每个角色当前可结算的一场单人战斗。
type CampaignRun struct {
	ID             string `json:"id"`
	StageID        int32  `json:"stage_id"`
	Challenge      bool   `json:"challenge"`
	EarliestUnixMs int64  `json:"earliest_unix_ms"`
	ExpiresUnixMs  int64  `json:"expires_unix_ms"`
}
