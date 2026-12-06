package models

// Backpack 保存玩家当前容量、扩容等级及已占用格子。容量为零表示尚未初始化。
//
//entity:player table=player_backpacks
type Backpack struct {
	Capacity       int32                    `json:"capacity"`
	ExpansionLevel int32                    `json:"expansion_level"`
	Slots          map[string]BackpackStack `json:"slots" db:"jsonb"`
}

type BackpackStack struct {
	ItemID   int32             `json:"item_id"`
	Quantity int32             `json:"quantity"`
	Growth   EquipmentProgress `json:"growth,omitzero"`
}
