package models

// Role stores ordinary player profile data managed by the shared entity store.
//
//entity:player table=player_profiles
type Role struct {
	Level    int32            `json:"level"`
	RoleName string           `json:"role_name"`
	Nickname string           `json:"nickname"`
	Talents  map[string]int32 `json:"talents" db:"jsonb"`
}
