package talent

import (
	"maps"

	"pj0.local/server/gen/configdata"
)

type allocation int

const (
	allocated allocation = iota
	invalidNode
	noPoints
	maxRank
)

func available(ranks map[string]int32, earned int32) int32 {
	for _, rank := range ranks {
		earned -= max(0, rank)
	}
	return max(0, earned)
}

func allocate(nodes []configdata.BattleTalent, ranks map[string]int32, earned int32, id string) (map[string]int32, allocation) {
	for _, node := range nodes {
		if node.Code != id {
			continue
		}
		if ranks[id] >= node.MaxRank {
			return ranks, maxRank
		}
		if available(ranks, earned) == 0 {
			return ranks, noPoints
		}
		if ranks == nil {
			ranks = make(map[string]int32, len(nodes))
		} else {
			ranks = maps.Clone(ranks)
		}
		ranks[id]++
		return ranks, allocated
	}
	return ranks, invalidNode
}

// Apply 将角色训练获得的属性加到单人开战快照。
func Apply(nodes []configdata.BattleTalent, attributes map[int32]int32, ranks map[string]int32) {
	for _, node := range nodes {
		if rank := min(ranks[node.Code], node.MaxRank); rank > 0 {
			for id, bonus := range node.Attributes {
				attributes[id] += rank * bonus
			}
		}
	}
	attributes[configdata.AttrFireIntervalMs] = max(1, attributes[configdata.AttrFireIntervalMs])
}
