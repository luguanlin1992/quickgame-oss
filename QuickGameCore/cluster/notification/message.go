// Package notification 提供在线玩家通知；接纳成功不保证客户端已经收到。
package notification

import (
	"context"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/protobuf/proto"
)

// Message 持有已编码的通知；转交后调用方不得修改 Body。
type Message struct {
	Command uint32
	Body    []byte
}

// Delivery 将通知与本次解析的目标归属绑定，接收端必须校验 Owner。
type Delivery struct {
	Key     ownership.Key
	Owner   ownership.Token
	Message Message
}

// Receiver 校验当前归属并尝试入队；错误不得隐含安全重试承诺。
type Receiver interface {
	Accept(context.Context, Delivery) error
}

// Forwarder 只向指定节点投递一次，不能递归转发或透明重试。
type Forwarder interface {
	Forward(context.Context, discovery.Node, Delivery) error
}

// Sender 是后台调用入口；handler 应使用 Defer 避免持锁网络调用。
type Sender interface {
	Send(context.Context, ownership.Key, uint32, proto.Message) error
}
