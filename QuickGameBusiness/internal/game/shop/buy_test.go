package shop

import (
	"context"
	gamev1 "example.local/demo/gen/client/v1"
	generated "example.local/demo/gen/tables"
	"example.local/demo/internal/game/model"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/game/tables"
	"testing"
)

func TestBuyUsesConfigurationAndUpdatesWorkingState(t *testing.T) {
	snapshot, err := generated.Load(generated.Default())
	if err != nil {
		t.Fatal(err)
	}
	assets, err := model.NewAssets(100, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &state.Player{Assets: assets}
	res, err := ShopBuy(tables.WithSnapshot(context.Background(), *snapshot), p, &gamev1.ShopBuyRequest{OperationId: "buy-1", OfferId: 1001, Quantity: 2})
	if err != nil || res.Balance != 80 || res.ItemCount != 2 || res.Quantity != 2 || res.ConfigVersion == "" {
		t.Fatalf("%v %v", res, err)
	}
}
