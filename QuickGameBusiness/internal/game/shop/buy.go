package shop

import (
	"context"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/model"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/game/tables"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"log/slog"
	"math"
)

// ShopBuy 在请求工作副本中校验商品、扣款并发放物品，失败时由存储丢弃副本。
func ShopBuy(ctx context.Context, p *state.Player, req *gamev1.ShopBuyRequest) (*gamev1.ShopBuyResponse, error) {
	logger := slog.Default()
	if p != nil && p.Logger != nil {
		logger = p.Logger
	}
	logger.Info("进入购买处理", "operation_id", req.GetOperationId(), "offer_id", req.GetOfferId(), "quantity", req.GetQuantity())
	if req.Quantity <= 0 || req.Quantity > 1000000 {
		return nil, dispatch.ErrBadRequest
	}
	snapshot := tables.FromContext(ctx)
	if snapshot.Version() == "" || p.Assets == nil {
		return nil, errors.New("purchase requires transaction and configuration")
	}
	offer, ok := snapshot.Offers(req.OfferId)
	if !ok || !offer.Enabled {
		return nil, &dispatch.ClientError{Code: uint32(gamev1.Code_CODE_NOT_FOUND)}
	}
	item, ok := snapshot.Items(offer.ItemID)
	if !ok {
		return nil, errors.New("invalid offer reference")
	}
	if offer.Price > math.MaxInt64/req.Quantity {
		return nil, dispatch.ErrBadRequest
	}
	if err := p.Assets.Spend(offer.Price * req.Quantity); err != nil {
		logger.Error("购买扣款失败", "operation_id", req.GetOperationId(), "price", offer.Price, "quantity", req.Quantity, "error", err)
		if errors.Is(err, model.ErrInsufficientFunds) {
			return nil, &dispatch.ClientError{Code: uint32(gamev1.Code_CODE_INSUFFICIENT_FUNDS)}
		}
		return nil, err
	}
	if err := p.Assets.Add(item.ID, req.Quantity, item.MaxStack); err != nil {
		logger.Error("购买加物品失败", "operation_id", req.GetOperationId(), "item_id", item.ID, "quantity", req.Quantity, "error", err)
		if errors.Is(err, model.ErrInventoryFull) {
			return nil, &dispatch.ClientError{Code: uint32(gamev1.Code_CODE_INVENTORY_FULL)}
		}
		return nil, err
	}
	logger.Info("购买处理成功，等待存储提交", "operation_id", req.GetOperationId(), "item_id", item.ID, "quantity", req.Quantity, "balance", p.Assets.Balance())
	return &gamev1.ShopBuyResponse{OperationId: req.OperationId, ItemId: item.ID, Quantity: req.Quantity, Balance: p.Assets.Balance(), ItemCount: p.Assets.Count(item.ID), ConfigVersion: snapshot.Version()}, nil
}
