package rpc

import (
	"context"
	"crypto/tls"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	n "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// ClientOptions 配置内部 gRPC；TLS 会克隆，禁止跳过证书校验。
type ClientOptions struct {
	Key      string
	MaxBytes int
	Timeout  time.Duration
	TLS      *tls.Config
	MaxNodes int // 节点连接缓存上限；零使用 64，满时只淘汰未被调用占用的连接。
}

type nodeConnection struct {
	conn    *grpc.ClientConn
	address string
	refs    int       // 受 Client.mu 保护；有在途调用时不可淘汰。
	used    time.Time // 最近借用时间，用于缓存满时回收最久未用的空闲节点。
}

// Client 按节点复用有界连接；Close 后禁止新调用，资源所有者应先排空在途发送。
type Client struct {
	opts   ClientOptions
	mu     sync.Mutex // 保护连接缓存、引用数和关闭状态。
	nodes  map[string]*nodeConnection
	closed bool
}

// NewClient 只配置连接缓存；首次发送时才创建对应节点的 channel。
func NewClient(o ClientOptions) (*Client, error) {
	if len(o.Key) < 32 || o.MaxBytes <= 0 || o.Timeout <= 0 || o.MaxNodes < 0 {
		return nil, errors.New("invalid RPC client options")
	}
	if o.MaxNodes == 0 {
		o.MaxNodes = 64
	}
	if o.TLS != nil {
		o.TLS = o.TLS.Clone()
		if o.TLS.InsecureSkipVerify {
			return nil, errors.New("RPC requires certificate verification")
		}
	}
	return &Client{opts: o, nodes: make(map[string]*nodeConnection)}, nil
}

func (c *Client) acquire(node discovery.Node) (*grpc.ClientConn, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, nil, n.ErrUnavailable
	}
	entry := c.nodes[node.ID]
	if entry != nil && entry.address != node.Address {
		if entry.refs != 0 {
			return nil, nil, n.ErrUnavailable
		}
		_ = entry.conn.Close()
		delete(c.nodes, node.ID)
		entry = nil
	}
	if entry == nil {
		if len(c.nodes) >= c.opts.MaxNodes {
			var oldest *nodeConnection
			var key string
			for id, e := range c.nodes {
				if e.refs == 0 && (oldest == nil || e.used.Before(oldest.used)) {
					key, oldest = id, e
				}
			}
			if oldest == nil {
				return nil, nil, n.ErrBackpressure
			}
			_ = oldest.conn.Close()
			delete(c.nodes, key)
		}
		u, _ := url.Parse(node.Address) // Forward 已完成地址校验，只允许明确 IP，禁止解析器改变目标节点。
		var creds credentials.TransportCredentials = insecure.NewCredentials()
		if u.Scheme == "https" {
			cfg := &tls.Config{MinVersion: tls.VersionTLS12}
			if c.opts.TLS != nil {
				cfg = c.opts.TLS.Clone()
			}
			creds = credentials.NewTLS(cfg)
		}
		conn, err := grpc.NewClient("passthrough:///"+u.Host, grpc.WithTransportCredentials(creds),
			grpc.WithDisableRetry(), grpc.WithDisableServiceConfig(), grpc.WithIdleTimeout(30*time.Second),
			grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(c.opts.MaxBytes), grpc.MaxCallRecvMsgSize(1024)))
		if err != nil {
			return nil, nil, n.ErrUnavailable
		}
		entry = &nodeConnection{conn: conn, address: node.Address}
		c.nodes[node.ID] = entry
	}
	entry.refs++
	entry.used = time.Now()
	return entry.conn, func() { c.mu.Lock(); entry.refs--; c.mu.Unlock() }, nil
}

// Forward 定向调用一次 unary RPC；禁止策略重试，gRPC 仅保留未交付应用的透明重试。
// 收到明确业务响应才判断入队结果，传输超时/取消等错误均保守视为结果未知。
func (c *Client) Forward(ctx context.Context, node discovery.Node, d n.Delivery) error {
	if node.Protocol != discovery.ProtocolGRPC || node.ID == "" || node.ID != d.Owner.NodeID || ValidateAddress(node.Address) != nil {
		return n.ErrUnavailable
	}
	req := &fw.PushDeliveryRequest{Version: 1, RealmId: d.Key.RealmID, PlayerId: d.Key.PlayerID, NodeId: d.Owner.NodeID, Epoch: d.Owner.Epoch, Command: d.Message.Command, Body: d.Message.Body}
	if proto.Size(req) > c.opts.MaxBytes {
		return n.ErrInvalidMessage
	}
	conn, release, err := c.acquire(node)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	// 覆盖而非追加认证字段，避免上游 metadata 夹带第二份凭据。
	md, _ := metadata.FromOutgoingContext(ctx)
	md = md.Copy()
	md.Set("authorization", "Bearer "+c.opts.Key)
	ctx = metadata.NewOutgoingContext(ctx, md)
	reply, err := fw.NewPushServiceClient(conn).Deliver(ctx, req)
	if err != nil {
		if status.Code(err) == codes.Unauthenticated {
			return n.ErrUnauthorized
		}
		return n.ErrResultUnknown
	}
	if reply == nil || reply.Version != 1 {
		return n.ErrResultUnknown
	}
	if reply.Status == fw.PushStatus_PUSH_ACCEPTED {
		return nil
	}
	if err, ok := statuses[reply.Status]; ok {
		return err
	}
	return n.ErrResultUnknown
}

// Close 幂等释放所有 channel；调用方须先等待在途 Forward 返回。
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for id, e := range c.nodes {
		_ = e.conn.Close()
		delete(c.nodes, id)
	}
}
