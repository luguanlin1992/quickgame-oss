// Package etcd 用带租约的 etcd 键保存路由提示；不替代数据库归属校验。
package etcd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	clientv3 "go.etcd.io/etcd/client/v3"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Directory 借用 client；Close 停止维护并撤销自身租约，不关闭 client。
type Directory struct {
	client          *clientv3.Client
	prefix          string
	ttl             int64
	mu              sync.Mutex // 保护 Start/Close、node 与 cancel；网络请求不持锁。
	node            discovery.Node
	cancel          context.CancelFunc
	done            chan struct{}
	started, closed bool
	lease           atomic.Int64 // 当前注册代次，也是 etcd lease ID；重建时更换。
	healthy         atomic.Bool
}

// New 创建目录。prefix 不允许空段、点路径或控制字符，以隔离项目/环境。
func New(c *clientv3.Client, prefix string, ttl int64) (*Directory, error) {
	prefix = strings.Trim(prefix, "/")
	if c == nil || prefix == "" || ttl < 2 {
		return nil, errors.New("invalid etcd directory options")
	}
	for _, part := range strings.Split(prefix, "/") {
		if part == "" || part == "." || part == ".." {
			return nil, errors.New("invalid namespace")
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return nil, errors.New("invalid namespace")
			}
		}
	}
	return &Directory{client: c, prefix: "/" + prefix, ttl: ttl, done: make(chan struct{})}, nil
}
func (d *Directory) nodeKey(id string) string { return d.prefix + "/nodes/" + id }
func (d *Directory) routeKey(key ownership.Key) string {
	return fmt.Sprintf("%s/players/%d/%d", d.prefix, key.RealmID, key.PlayerID)
}
func timeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 2*time.Second)
}

// Start 注册一次进程地址；ctx 必须覆盖服务生命周期，首次失败不可重用该目录。
func (d *Directory) Start(ctx context.Context, node discovery.Node) error {
	d.mu.Lock()
	if d.started || d.closed {
		d.mu.Unlock()
		return errors.New("directory already started or closed")
	}
	d.started = true
	d.node = node
	life, cancel := context.WithCancel(ctx)
	d.cancel = cancel
	d.mu.Unlock()
	if node.ID == "" || strings.ContainsAny(node.ID, "/\\") || node.Address == "" || node.Protocol != discovery.ProtocolGRPC {
		cancel()
		close(d.done)
		return errors.New("invalid directory node")
	}
	ch, err := d.register(life)
	if err != nil {
		cancel()
		close(d.done)
		return err
	}
	go d.maintain(life, ch)
	return nil
}
func (d *Directory) register(ctx context.Context) (<-chan *clientv3.LeaseKeepAliveResponse, error) {
	op, cancel := timeout(ctx)
	defer cancel()
	lease, err := d.client.Grant(op, d.ttl)
	if err != nil {
		return nil, err
	}
	d.lease.Store(int64(lease.ID))
	b, _ := json.Marshal(d.node)
	if _, err = d.client.Put(op, d.nodeKey(d.node.ID), string(b), clientv3.WithLease(lease.ID)); err != nil {
		return nil, err
	}
	ch, err := d.client.KeepAlive(ctx, lease.ID)
	if err != nil {
		return nil, err
	}
	d.healthy.Store(true)
	return ch, nil
}
func (d *Directory) maintain(ctx context.Context, ch <-chan *clientv3.LeaseKeepAliveResponse) {
	defer close(d.done)
	defer d.healthy.Store(false)
	timer := time.NewTimer(time.Duration(d.ttl) * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case reply, ok := <-ch:
			if ok && reply != nil && reply.TTL > 0 {
				d.healthy.Store(true)
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(time.Duration(reply.TTL) * time.Second)
				continue
			}
		case <-timer.C:
		}
		d.healthy.Store(false)
		// 用有界退避重建 lease，玩家路由由上层按当前权威归属重发。
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			next, err := d.register(ctx)
			if err == nil {
				ch = next
				timer.Reset(time.Duration(d.ttl) * time.Second)
				break
			}
		}
	}
}

// Healthy 表示近期 lease 仍有效；不是权威归属证明。
func (d *Directory) Healthy() bool { return d.healthy.Load() }

// Generation 返回当前租约编号，变化时必须重新校验并发布玩家路由。
func (d *Directory) Generation() int64 { return d.lease.Load() }

// Node 查询节点地址，读取为 etcd 默认线性一致读。
func (d *Directory) Node(ctx context.Context, id string) (discovery.Node, error) {
	var n discovery.Node
	if id == "" || strings.ContainsAny(id, "/\\") {
		return n, discovery.ErrNotFound
	}
	ctx, c := timeout(ctx)
	defer c()
	r, err := d.client.Get(ctx, d.nodeKey(id))
	if err != nil {
		return n, err
	}
	if len(r.Kvs) == 0 {
		return n, discovery.ErrNotFound
	}
	if err = json.Unmarshal(r.Kvs[0].Value, &n); err != nil {
		return n, err
	}
	if n.ID != id || n.Protocol != discovery.ProtocolGRPC || n.Address == "" {
		return n, errors.New("invalid node record")
	}
	return n, nil
}

// Route 读取玩家提示；调用方不能把不存在直接等同于离线。
func (d *Directory) Route(ctx context.Context, key ownership.Key) (discovery.Route, error) {
	var route discovery.Route
	ctx, c := timeout(ctx)
	defer c()
	r, err := d.client.Get(ctx, d.routeKey(key))
	if err != nil {
		return route, err
	}
	if len(r.Kvs) == 0 {
		return route, discovery.ErrNotFound
	}
	if err = json.Unmarshal(r.Kvs[0].Value, &route); err != nil {
		return route, err
	}
	if route.Key != key || route.Owner.NodeID == "" || route.Owner.Epoch <= 0 {
		return route, errors.New("invalid player route")
	}
	return route, nil
}

// Publish 必须在 PostgreSQL Guard 内调用；CAS 不能单独阻止已删除键上的迟到旧 owner。
func (d *Directory) Publish(ctx context.Context, route discovery.Route) error {
	if !d.Healthy() {
		return errors.New("directory lease unavailable")
	}
	if route.Key.RealmID == 0 || route.Key.PlayerID == 0 || route.Owner.NodeID != d.node.ID || route.Owner.Epoch <= 0 {
		return ownership.ErrLost
	}
	ctx, c := timeout(ctx)
	defer c()
	key := d.routeKey(route.Key)
	b, _ := json.Marshal(route)
	lease := clientv3.LeaseID(d.Generation())
	for range 3 {
		r, err := d.client.Get(ctx, key)
		if err != nil {
			return err
		}
		rev := int64(0)
		if len(r.Kvs) > 0 {
			var prev discovery.Route
			if err = json.Unmarshal(r.Kvs[0].Value, &prev); err != nil {
				return err
			}
			if prev.Owner.Epoch > route.Owner.Epoch || prev.Owner.Epoch == route.Owner.Epoch && prev.Owner.NodeID != route.Owner.NodeID {
				return ownership.ErrLost
			}
			rev = r.Kvs[0].ModRevision
		}
		result, err := d.client.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(key), "=", rev), clientv3.Compare(clientv3.LeaseValue(d.nodeKey(d.node.ID)), "=", int64(lease))).Then(clientv3.OpPut(key, string(b), clientv3.WithLease(lease))).Commit()
		if err != nil {
			return err
		}
		if result.Succeeded {
			return nil
		}
	}
	return errors.New("route publication changed concurrently")
}

// Remove 仅删除完全匹配的那代路由；旧连接关闭不影响新会话。
func (d *Directory) Remove(ctx context.Context, route discovery.Route) error {
	ctx, c := timeout(ctx)
	defer c()
	b, _ := json.Marshal(route)
	key := d.routeKey(route.Key)
	_, err := d.client.Txn(ctx).If(clientv3.Compare(clientv3.Value(key), "=", string(b))).Then(clientv3.OpDelete(key)).Commit()
	return err
}

// Close 停止维护并撤销最后的 lease；允许重试，调用方随后可关闭 client。
func (d *Directory) Close(ctx context.Context) error {
	d.mu.Lock()
	d.closed = true
	cancel := d.cancel
	started := d.started
	d.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if started {
		select {
		case <-d.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	d.healthy.Store(false)
	id := d.lease.Load()
	if id == 0 {
		return nil
	}
	op, c := timeout(ctx)
	defer c()
	_, err := d.client.Revoke(op, clientv3.LeaseID(id))
	return err
}
