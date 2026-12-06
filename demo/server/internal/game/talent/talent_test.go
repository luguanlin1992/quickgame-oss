package talent

import (
	"testing"

	"pj0.local/server/gen/configdata"
)

func TestTalentAllocationConsumesEarnedPointsAndChangesBattleStats(t *testing.T) {
	nodes := []configdata.BattleTalent{
		{Code: "health", MaxRank: 2, Attributes: map[int32]int32{1: 15, 6: 2}},
		{Code: "attack", MaxRank: 1, Attributes: map[int32]int32{2: 3}},
	}
	var ranks map[string]int32
	if next, result := allocate(nodes, ranks, 0, "health"); result != noPoints || next != nil {
		t.Fatalf("未通关可分配天赋: %v, %v", next, result)
	}
	ranks, result := allocate(nodes, ranks, 1, "health")
	if result != allocated || ranks["health"] != 1 {
		t.Fatalf("首通后无法分配天赋: %v, %v", ranks, result)
	}
	if next, result := allocate(nodes, ranks, 1, "attack"); result != noPoints || next["attack"] != 0 {
		t.Fatalf("同一点重复分配: %v, %v", next, result)
	}
	if _, result := allocate(nodes, ranks, 3, "unknown"); result != invalidNode {
		t.Fatalf("无效天赋结果: %v", result)
	}
	if _, result := allocate(nodes, map[string]int32{"health": 2}, 3, "health"); result != maxRank {
		t.Fatalf("可突破天赋上限: %v", result)
	}
	stats := map[int32]int32{1: 100, 2: 24, 6: 0}
	Apply(nodes, stats, ranks)
	if stats[1] != 115 || stats[2] != 24 || stats[6] != 2 {
		t.Fatalf("开战天赋加成不正确: %v", stats)
	}
}
