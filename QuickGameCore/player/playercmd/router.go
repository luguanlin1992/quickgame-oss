package playercmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
)

// Forwarder 将命令单跳投递到指定节点；实现不得在失败时自行转发或更换操作 ID。
type Forwarder interface {
	Forward(context.Context, discovery.Node, Delivery) error
}

// Activator 仅在权威存储确认玩家当前无有效归属后尝试本地空闲激活。
type Activator interface {
	ActivateIdle(context.Context, ownership.Key) (ownership.Token, error)
}

// RouterOptions 配置基于 etcd 提示、权威 owner 查询和单跳投递的路由器。
type RouterOptions struct {
	Directory discovery.Directory
	Locator   ownership.Locator
	Local     Receiver
	Activator Activator
	Forwarder Forwarder
	NodeID    string
	Timeout   time.Duration
}

// Router 为一条命令解析并投递一次目标 owner；PostgreSQL Locator 是 owner 权限的最终来源。
type Router struct {
	directory discovery.Directory
	locator   ownership.Locator
	local     Receiver
	activator Activator
	forwarder Forwarder
	nodeID    string
	timeout   time.Duration
}

// NewRouter 创建归属路由器。缺少权威定位、激活或远端投递能力时拒绝启动。
func NewRouter(opts RouterOptions) (*Router, error) {
	if opts.Directory == nil || opts.Locator == nil || opts.Local == nil || opts.Activator == nil || opts.Forwarder == nil || strings.TrimSpace(opts.NodeID) == "" || opts.Timeout <= 0 {
		return nil, ErrInvalid
	}
	return &Router{directory: opts.Directory, locator: opts.Locator, local: opts.Local, activator: opts.Activator, forwarder: opts.Forwarder, nodeID: opts.NodeID, timeout: opts.Timeout}, nil
}

// Execute 先尝试 etcd 路由提示；提示缺失或目标明确返回 StaleOwner 时最多查询一次权威 owner。
// 有效 owner 投递失败不触发激活，避免把网络不可达误判为可接管。
func (r *Router) Execute(ctx context.Context, message Message) error {
	if r == nil || ctx == nil || validateIdentity(message) != nil {
		return ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	key := message.Target
	routeCtx, cancel := context.WithTimeout(ctx, r.timeout)
	route, routeErr := r.directory.Route(routeCtx, key)
	routeCanceled := routeCtx.Err()
	cancel()
	if routeErr == nil && route.Key == key && validToken(route.Owner) {
		err := r.deliver(ctx, message, route.Owner)
		if !errors.Is(err, ErrStaleOwner) {
			return err
		}
		return r.refreshAndDeliver(ctx, message)
	}
	if routeCanceled != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return r.refreshAndDeliver(ctx, message)
}

func (r *Router) refreshAndDeliver(ctx context.Context, message Message) error {
	lookupCtx, cancel := context.WithTimeout(ctx, r.timeout)
	owner, err := r.locator.Lookup(lookupCtx, message.Target)
	lookupCanceled := lookupCtx.Err()
	cancel()
	if lookupCanceled != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrUnavailable
	}
	if err == nil {
		if !validToken(owner) {
			return ErrUnavailable
		}
		return r.deliver(ctx, message, owner)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !errors.Is(err, ownership.ErrLost) {
		return fmt.Errorf("%w: owner lookup: %v", ErrUnavailable, err)
	}
	return r.activate(ctx, message)
}

func (r *Router) activate(ctx context.Context, message Message) error {
	activateCtx, cancel := context.WithTimeout(ctx, r.timeout)
	owner, err := r.activator.ActivateIdle(activateCtx, message.Target)
	activationCanceled := activateCtx.Err()
	cancel()
	if err != nil {
		var occupied *ownership.OccupiedError
		if errors.As(err, &occupied) && validToken(occupied.Token) {
			return r.deliver(ctx, message, occupied.Token)
		}
		if errors.Is(err, ownership.ErrPlayerNotFound) {
			return ErrNotFound
		}
		if activationCanceled != nil {
			return ErrResultUnknown
		}
		return err
	}
	if !validToken(owner) || owner.NodeID != r.nodeID {
		return ErrUnavailable
	}
	return r.deliver(ctx, message, owner)
}

func (r *Router) deliver(ctx context.Context, message Message, owner ownership.Token) error {
	if !validToken(owner) {
		return ErrUnavailable
	}
	delivery := Delivery{Message: cloneMessage(message), Owner: owner}
	callCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	var err error
	attempted := false
	if owner.NodeID == r.nodeID {
		attempted = true
		err = r.local.ExecuteInternal(callCtx, delivery)
	} else {
		var node discovery.Node
		node, err = r.directory.Node(callCtx, owner.NodeID)
		if err == nil {
			if node.ID != owner.NodeID || strings.TrimSpace(node.Address) == "" || node.Protocol != discovery.ProtocolGRPC {
				err = ErrUnavailable
			} else {
				attempted = true
				err = r.forwarder.Forward(callCtx, node, delivery)
			}
		}
	}
	if callCtx.Err() != nil {
		if attempted {
			return ErrResultUnknown
		}
		return ErrUnavailable
	}
	if attempted && (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
		return ErrResultUnknown
	}
	if err != nil && !errors.Is(err, ErrStaleOwner) && !errors.Is(err, ErrResultUnknown) && !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrConflict) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrDraining) && !errors.Is(err, ErrUnavailable) && !errors.Is(err, ErrBusinessRejected) {
		return fmt.Errorf("%w: delivery: %v", ErrUnavailable, err)
	}
	return err
}

func validToken(token ownership.Token) bool { return token.NodeID != "" && token.Epoch > 0 }

func cloneMessage(message Message) Message {
	message.Body = append([]byte(nil), message.Body...)
	return message
}
