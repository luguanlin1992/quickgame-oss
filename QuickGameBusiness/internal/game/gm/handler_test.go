package gm

import (
	"context"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	generated "example.local/demo/gen/tables"
	"example.local/demo/internal/game/model"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/game/tables"
	"testing"
)

func TestGMExecuteAddsCoinsFromStringParams(t *testing.T) {
	p := &state.Player{Assets: mustAssets(t, 100)}
	ctx := WithDebug(tables.WithSnapshot(context.Background(), tablesTestSnapshot()), true)
	resp, err := GMExecute(ctx, p, &gamev1.GMExecuteRequest{Action: "addCoin", Params: "25", OperationId: "gm-1"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetBalance() != 125 || p.Assets.Balance() != 125 {
		t.Fatalf("response balance=%d, assets balance=%d", resp.GetBalance(), p.Assets.Balance())
	}
}

func TestGMExecuteRejectsUnknownActionWithoutMutation(t *testing.T) {
	p := &state.Player{Assets: mustAssets(t, 100)}
	ctx := WithDebug(tables.WithSnapshot(context.Background(), tablesTestSnapshot()), true)
	_, err := GMExecute(ctx, p, &gamev1.GMExecuteRequest{Action: "unknown", Params: "25", OperationId: "gm-2"})
	if err == nil || !errors.Is(err, errUnknownAction) {
		t.Fatalf("error = %v, want unknown action", err)
	}
	if p.Assets.Balance() != 100 {
		t.Fatalf("balance mutated to %d", p.Assets.Balance())
	}
}

func TestGMExecuteAddsItemFromTwoStringParams(t *testing.T) {
	p := &state.Player{Assets: mustAssets(t, 100)}
	ctx := WithDebug(tables.WithSnapshot(context.Background(), tablesTestSnapshot()), true)
	resp, err := GMExecute(ctx, p, &gamev1.GMExecuteRequest{Action: "addItem", Params: "1 2", OperationId: "gm-3"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetItemId() != 1 || resp.GetItemCount() != 2 || p.Assets.Count(1) != 2 {
		t.Fatalf("response=%v, item count=%d", resp, p.Assets.Count(1))
	}
}

func TestGMExecuteRejectsWhenDebugIsDisabled(t *testing.T) {
	p := &state.Player{Assets: mustAssets(t, 100)}
	ctx := tables.WithSnapshot(context.Background(), tablesTestSnapshot())
	if _, err := GMExecute(ctx, p, &gamev1.GMExecuteRequest{Action: "addCoin", Params: "25", OperationId: "gm-4"}); err == nil {
		t.Fatal("non-debug player executed GM command")
	}
}

func mustAssets(t *testing.T, coins int64) *model.Assets {
	t.Helper()
	a, err := model.NewAssets(coins, nil)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// tablesTestSnapshot 由实现补充为最小可用的配置快照；测试只覆盖货币动作。
func tablesTestSnapshot() generated.Snapshot {
	snapshot, err := generated.Load(generated.Default())
	if err != nil {
		panic(err)
	}
	return *snapshot
}
