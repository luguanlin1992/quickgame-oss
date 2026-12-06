// Package shop 包含商品配置查询和在框架事务中执行的购买规则。
package shop

import (
	"context"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/game/tables"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
)

// ShopGet 从本次命令固定的策划快照中查询商品，不读取可变全局配置。
func ShopGet(ctx context.Context, _ *state.Player, req *gamev1.ShopGetRequest) (*gamev1.ShopGetResponse, error) {
	snapshot := tables.FromContext(ctx)
	if snapshot.Version() == "" {
		return nil, errors.New("command configuration snapshot is missing")
	}
	offer, ok := snapshot.Offers(req.OfferId)
	if !ok || !offer.Enabled {
		return nil, &dispatch.ClientError{Code: uint32(gamev1.Code_CODE_NOT_FOUND)}
	}
	item, ok := snapshot.Items(offer.ItemID)
	if !ok {
		return nil, errors.New("validated offer has no item")
	}
	return &gamev1.ShopGetResponse{OfferId: offer.ID, ItemId: item.ID, ItemName: item.Name, Price: offer.Price, MaxStack: item.MaxStack, ConfigVersion: snapshot.Version()}, nil
}
