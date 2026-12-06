// Package assets 提供读取持久化资产的玩家命令。
package assets

import (
	"context"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"sort"
)

// AssetsGet 返回事务加载的资产快照；该 handler 不修改玩家资产。
func AssetsGet(_ context.Context, p *state.Player, _ *gamev1.AssetsGetRequest) (*gamev1.AssetsGetResponse, error) {
	if p.Assets == nil {
		return nil, errors.New("asset query requires transaction")
	}
	res := &gamev1.AssetsGetResponse{Balance: p.Assets.Balance()}
	for id, quantity := range p.Assets.Items() {
		res.Items = append(res.Items, &gamev1.InventoryItem{ItemId: id, Quantity: quantity})
	}
	sort.Slice(res.Items, func(i, j int) bool { return res.Items[i].ItemId < res.Items[j].ItemId })
	return res, nil
}
