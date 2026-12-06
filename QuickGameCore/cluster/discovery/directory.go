// Package discovery 定义可修复的在线目录，目录记录不授予玩家数据写权限。
package discovery

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
)

// ProtocolGRPC 标识 unary gRPC 投递；旧 HTTP 节点的版本 1 不可混用。
const ProtocolGRPC uint32 = 2

var ErrNotFound = errors.New("directory entry not found")

// Node 表示一次进程启动的内部通信地址；ID 不得跨进程复用。
type Node struct {
	ID       string
	Address  string
	Protocol uint32
}

// Route 是权威归属的路由副本，使用前仍须在目标端校验。
type Route struct {
	Key   ownership.Key
	Owner ownership.Token
}

// Directory 支持并发访问；Publish 的调用方必须持有权威归属保护。
type Directory interface {
	Node(context.Context, string) (Node, error)
	Route(context.Context, ownership.Key) (Route, error)
	Publish(context.Context, Route) error
	Remove(context.Context, Route) error
}
