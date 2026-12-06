package configdata

const (
	MaxEquipmentQuality  = 3
	EquipmentMergeCopies = 2
	EquipmentGoldID      = 1002
	EquipmentPartID      = 1009
)

func EquipmentLevelCap(quality int32) int32 {
	return min(MaxEquipmentQuality, max(1, quality)) * 3
}

func EquipmentAttributes(item Equipment, level, quality int32) map[int32]int32 {
	result := make(map[int32]int32, len(item.Attributes))
	for id, value := range item.Attributes {
		result[id] = value
	}
	for id, value := range item.LevelAttributes {
		result[id] += (min(EquipmentLevelCap(quality), max(1, level)) - 1) * value
	}
	for id, value := range item.QualityAttributes {
		result[id] += (min(MaxEquipmentQuality, max(1, quality)) - 1) * value
	}
	return result
}

type WeaponAttack struct {
	ProjectileCount, SpreadMilli, HitLimit, DamageBps, IntervalBps, Range int32
}

func EquipmentWeaponAttack(item Equipment, quality int32) WeaponAttack {
	qualitySteps := min(MaxEquipmentQuality, max(1, quality)) - 1
	if p := item.WeaponParams; len(p) > 0 {
		return WeaponAttack{
			ProjectileCount: p["projectileCount"] + qualitySteps*p["projectileCountPerQuality"],
			SpreadMilli:     p["spreadMilli"],
			HitLimit:        p["hitLimit"] + qualitySteps*p["hitLimitPerQuality"],
			DamageBps:       p["damageBps"], IntervalBps: p["intervalBps"], Range: p["range"],
		}
	}
	// 旧表没有 weaponParams，沿用该模式原来的参数。
	switch item.WeaponMode {
	case "scatter":
		return WeaponAttack{3 + qualitySteps, 240, 1, 5500, 10000, 150}
	case "pierce":
		return WeaponAttack{1, 0, 2 + qualitySteps, 10000, 12000, 0}
	default:
		return WeaponAttack{1, 0, 1, 10000, 8500, 0}
	}
}

func validWeaponParams(item Equipment) bool {
	p := item.WeaponParams
	if len(p) == 0 {
		return true
	}
	if item.Slot != "weapon" || p["damageBps"] <= 0 || p["intervalBps"] <= 0 ||
		p["projectileCount"] <= 0 || p["hitLimit"] <= 0 {
		return false
	}
	limits := map[string]int32{
		"projectileCount": 20, "projectileCountPerQuality": 20, "spreadMilli": 3142,
		"hitLimit": 20, "hitLimitPerQuality": 20, "damageBps": 100000,
		"intervalBps": 100000, "range": 1000,
	}
	for key, value := range p {
		if limit, ok := limits[key]; !ok || value < 0 || value > limit {
			return false
		}
	}
	attack := EquipmentWeaponAttack(item, MaxEquipmentQuality)
	if attack.ProjectileCount > 20 || attack.HitLimit > 20 {
		return false
	}
	switch item.WeaponMode {
	case "scatter":
		return p["projectileCount"] > 1 && p["spreadMilli"] > 0 && p["range"] > 0 && attack.HitLimit == 1
	case "pierce":
		return attack.ProjectileCount == 1 && p["hitLimit"] > 1
	default:
		return attack.ProjectileCount == 1 && attack.HitLimit == 1
	}
}
