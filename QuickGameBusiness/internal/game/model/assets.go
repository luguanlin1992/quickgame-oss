// Package model 实现购买流程使用的事务内资产工作副本。
package model

import (
	"errors"
	"log/slog"
)

var (
	// ErrInsufficientFunds 表示资产余额不足以支付本次扣款。
	ErrInsufficientFunds = errors.New("insufficient funds")
	// ErrInventoryFull 表示物品种类或单种堆叠数量达到上限。
	ErrInventoryFull = errors.New("inventory capacity exceeded")
)

// Assets 是本次请求独占的工作副本；持久化层只缓存其数据，不共享此对象。
type Assets struct {
	coins int64           // 当前事务工作副本中的货币余额。
	items map[int64]int64 // 当前事务工作副本中的物品数量，键为物品 ID。
	log   *slog.Logger    // 记录被拒绝和成功的资产变更。
}

// MaxItemKinds 限制单个玩家资产中不同物品的种类数。
const MaxItemKinds = 100

// NewAssets 校验并复制资产数据，返回不与调用方共享 map 的工作副本。
func NewAssets(coins int64, items map[int64]int64) (*Assets, error) {
	return NewAssetsWithLogger(coins, items, slog.Default())
}

// NewAssetsWithLogger 创建带指定日志器的资产工作副本；nil 日志器使用默认日志器。
func NewAssetsWithLogger(coins int64, items map[int64]int64, logger *slog.Logger) (*Assets, error) {
	if coins < 0 || len(items) > MaxItemKinds {
		return nil, errors.New("invalid asset state")
	}
	if logger == nil {
		logger = slog.Default()
	}
	a := &Assets{coins: coins, items: make(map[int64]int64, len(items)), log: logger}
	for id, n := range items {
		if id <= 0 || n <= 0 {
			return nil, errors.New("invalid inventory row")
		}
		a.items[id] = n
	}
	return a, nil
}

// Balance 返回当前工作副本中的货币余额。
func (a *Assets) Balance() int64 { return a.coins }

// AddCoins 增加正数货币；发生 int64 溢出或参数非法时不修改余额。
func (a *Assets) AddCoins(coins int64) error {
	if coins <= 0 || coins > int64(^uint64(0)>>1)-a.coins {
		a.log.Info("资产加款失败", "reason", "invalid_or_overflow", "amount", coins, "balance", a.coins)
		return errors.New("invalid coin addition")
	}
	before := a.coins
	a.coins += coins
	a.log.Info("资产加款", "amount", coins, "before_balance", before, "after_balance", a.coins)
	return nil
}

// Count 返回指定物品在当前工作副本中的数量，不存在时返回零。
func (a *Assets) Count(id int64) int64 { return a.items[id] }

// Items 返回物品数量的副本，调用者修改结果不会改变资产状态。
func (a *Assets) Items() map[int64]int64 {
	result := make(map[int64]int64, len(a.items))
	for id, n := range a.items {
		result[id] = n
	}
	return result
}

// Spend 扣除非负数量的货币；余额不足或参数非法时不修改状态。
func (a *Assets) Spend(coins int64) error {
	if coins < 0 {
		a.log.Info("资产扣款失败", "reason", "negative_cost", "cost", coins, "balance", a.coins)
		return errors.New("negative cost")
	}
	if coins > a.coins {
		a.log.Info("资产扣款失败", "reason", "insufficient_funds", "cost", coins, "balance", a.coins)
		return ErrInsufficientFunds
	}
	before := a.coins
	a.coins -= coins
	a.log.Info("资产扣款", "cost", coins, "before_balance", before, "after_balance", a.coins)
	return nil
}

// Add 增加指定物品，并在数量超过堆叠或种类上限时拒绝修改。
func (a *Assets) Add(id, quantity, maxStack int64) error {
	if id <= 0 || quantity <= 0 || maxStack <= 0 {
		a.log.Info("物品增加失败", "reason", "invalid_item_addition", "item_id", id, "quantity", quantity, "max_stack", maxStack)
		return errors.New("invalid item addition")
	}
	current := a.items[id]
	if current > maxStack || quantity > maxStack-current || current == 0 && len(a.items) >= MaxItemKinds {
		a.log.Info("物品增加失败", "reason", "inventory_full", "item_id", id, "quantity", quantity, "current", current, "max_stack", maxStack)
		return ErrInventoryFull
	}
	a.items[id] = current + quantity
	a.log.Info("物品增加", "item_id", id, "quantity", quantity, "before_count", current, "after_count", a.items[id])
	return nil
}
