package model

import (
	"bytes"
	"errors"
	"log/slog"
	"testing"
)

func TestAssetRules(t *testing.T) {
	a, err := NewAssets(100, map[int64]int64{1: 98})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Spend(101); !errors.Is(err, ErrInsufficientFunds) {
		t.Fatal(err)
	}
	if err := a.Add(1, 2, 99); !errors.Is(err, ErrInventoryFull) {
		t.Fatal(err)
	}
	if a.Balance() != 100 || a.Count(1) != 98 {
		t.Fatal("failed validation mutated assets")
	}
	if err := a.Spend(10); err != nil {
		t.Fatal(err)
	}
	if err := a.Add(1, 1, 99); err != nil {
		t.Fatal(err)
	}
	copy := a.Items()
	copy[1] = 0
	if a.Balance() != 90 || a.Count(1) != 99 {
		t.Fatal("incorrect assets or shared map")
	}
}

func TestAddCoinsRejectsInvalidAmountAndAddsBalance(t *testing.T) {
	a, err := NewAssets(100, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.AddCoins(0); err == nil {
		t.Fatal("zero coin addition should fail")
	}
	if err := a.AddCoins(25); err != nil {
		t.Fatal(err)
	}
	if got := a.Balance(); got != 125 {
		t.Fatalf("balance = %d, want 125", got)
	}
}

func TestSpendLogsBalanceChange(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	a, err := NewAssets(100, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Spend(25); err != nil {
		t.Fatal(err)
	}
	if got := output.String(); !bytes.Contains([]byte(got), []byte("资产扣款")) || !bytes.Contains([]byte(got), []byte("before_balance=100")) || !bytes.Contains([]byte(got), []byte("after_balance=75")) {
		t.Fatalf("missing spend log: %q", got)
	}
}
