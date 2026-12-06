package models

// Equipment 保存穿戴中的装备；键为部位代码，值为道具 ID。
//
//entity:player table=player_equipment
type Equipment struct {
	Slots  map[string]int32             `json:"slots" db:"jsonb"`
	Growth map[string]EquipmentProgress `json:"growth" db:"jsonb"`
}

// EquipmentProgress 的零值兼容没有成长数据的旧装备（普通 1 级）。
type EquipmentProgress struct {
	Level   int32 `json:"level"`
	Quality int32 `json:"quality"`
}

func (p EquipmentProgress) Normalized() EquipmentProgress {
	return EquipmentProgress{Level: max(1, p.Level), Quality: max(1, p.Quality)}
}
