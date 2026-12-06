package ownership

import "context"

// Locator 查询当前有效权威归属；不存在或租约失效返回 ErrLost，不续租。
type Locator interface {
	Lookup(context.Context, Key) (Token, error)
}

// DeliveryGuard 在归属保护下执行非阻塞入队；accepted 独立保留已经发生的副作用。
// 回调返回错误必须表示未入队；回调不得执行网络、数据库或等待 actor。
type DeliveryGuard interface {
	Admit(context.Context, Key, Token, func() error) (accepted bool, err error)
}
