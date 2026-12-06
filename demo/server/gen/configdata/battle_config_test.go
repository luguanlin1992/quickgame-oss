package configdata

import (
	"os"
	"testing"
)

func TestInitialBattleAttributesUseRoleLevelAndMatchingEquipment(t *testing.T) {
	s, err := LoadGameSnapshot(os.DirFS("../../../config/json"))
	if err != nil {
		t.Fatal(err)
	}
	got := s.InitialBattleAttributes(3, map[string]int32{"weapon": 1004, "shield": 1006, "armor": 1002})
	if got[AttrMaxHealth] != 120 || got[AttrAttack] != 34 || got[AttrArmor] != 1 {
		t.Fatalf("3 级装备属性错误：%v", got)
	}
	got = s.InitialBattleAttributes(0, nil)
	if got[AttrMaxHealth] != 100 || got[AttrAttack] != 24 {
		t.Fatalf("旧存档的默认等级属性错误：%v", got)
	}
}

func TestEquippedWeaponUsesConfiguredDamageMultiplier(t *testing.T) {
	s, err := LoadGameSnapshot(os.DirFS("../../../config/json"))
	if err != nil {
		t.Fatal(err)
	}
	row, _ := s.LookupEquipment(1007)
	if got := EquipmentWeaponAttack(row, 1); got.DamageBps != 4500 || got.ProjectileCount != 3 || got.IntervalBps != 10000 {
		t.Fatalf("霰火铳攻击参数错误：%+v", got)
	}
}
