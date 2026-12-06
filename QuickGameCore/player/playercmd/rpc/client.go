package rpc

import (
	"context"
	"crypto/tls"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	notifyrpc "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification/rpc"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// ClientOptions 配置认证命令投递与有界节点连接缓存；TLS 配置会被克隆。
type ClientOptions struct {
	Key      string
	MaxBytes int
	Timeout  time.Duration
	TLS      *tls.Config
	MaxNodes int
}

type nodeConnection struct {
	conn    *grpc.ClientConn
	address string
	refs    int
	used    time.Time
}

// Client 按节点复用有限连接；关闭后拒绝新调用，在途调用的结果仍按单次 RPC 结果判定。
type Client struct {
	opts   ClientOptions
	mu     sync.Mutex
	nodes  map[string]*nodeConnection
	closed bool
}

// NewClient 校验凭据、预算与 TLS 配置；未指定最低版本时使用 TLS 1.2，显式更高下限保持不变。
// 连接按需创建，且不会自动重投应用请求。
func NewClient(opts ClientOptions) (*Client, error) {
	if len(opts.Key) < 32 || opts.MaxBytes <= 0 || opts.Timeout <= 0 || opts.MaxNodes < 0 {
		return nil, errors.New("invalid player command RPC client options")
	}
	if opts.MaxNodes == 0 {
		opts.MaxNodes = 64
	}
	if opts.TLS != nil {
		opts.TLS = opts.TLS.Clone()
		if opts.TLS.InsecureSkipVerify {
			return nil, errors.New("player command RPC requires certificate verification")
		}
		if opts.TLS.MinVersion != 0 && opts.TLS.MinVersion < tls.VersionTLS12 {
			return nil, errors.New("player command RPC requires TLS 1.2 or newer")
		}
		if opts.TLS.MinVersion == 0 {
			opts.TLS.MinVersion = tls.VersionTLS12
		}
	}
	return &Client{opts: opts, nodes: make(map[string]*nodeConnection)}, nil
}

func (c *Client) acquire(node discovery.Node) (*grpc.ClientConn, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, nil, playercmd.ErrUnavailable
	}
	entry := c.nodes[node.ID]
	if entry != nil && entry.address != node.Address {
		if entry.refs != 0 {
			return nil, nil, playercmd.ErrUnavailable
		}
		_ = entry.conn.Close()
		delete(c.nodes, node.ID)
		entry = nil
	}
	if entry == nil {
		if len(c.nodes) >= c.opts.MaxNodes {
			var oldest *nodeConnection
			var oldID string
			for id, candidate := range c.nodes {
				if candidate.refs == 0 && (oldest == nil || candidate.used.Before(oldest.used)) {
					oldID, oldest = id, candidate
				}
			}
			if oldest == nil {
				return nil, nil, playercmd.ErrBusy
			}
			_ = oldest.conn.Close()
			delete(c.nodes, oldID)
		}
		u, _ := url.Parse(node.Address)
		var transport credentials.TransportCredentials = insecure.NewCredentials()
		if u.Scheme == "https" {
			cfg := &tls.Config{MinVersion: tls.VersionTLS12}
			if c.opts.TLS != nil {
				cfg = c.opts.TLS.Clone()
			}
			transport = credentials.NewTLS(cfg)
		}
		conn, err := grpc.NewClient("passthrough:///"+u.Host, grpc.WithTransportCredentials(transport),
			grpc.WithDisableRetry(), grpc.WithDisableServiceConfig(), grpc.WithIdleTimeout(30*time.Second),
			grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(c.opts.MaxBytes), grpc.MaxCallRecvMsgSize(1024)))
		if err != nil {
			return nil, nil, playercmd.ErrUnavailable
		}
		entry = &nodeConnection{conn: conn, address: node.Address}
		c.nodes[node.ID] = entry
	}
	entry.refs++
	entry.used = time.Now()
	return entry.conn, func() {
		c.mu.Lock()
		entry.refs--
		c.mu.Unlock()
	}, nil
}

// Forward 将稳定信封单跳发送给当前 owner；任何未确认响应都必须按 ResultUnknown 重试原操作 ID。
func (c *Client) Forward(ctx context.Context, node discovery.Node, delivery playercmd.Delivery) error {
	if c == nil || ctx == nil || node.Protocol != discovery.ProtocolGRPC || !validNodeID(node.ID) || node.ID != delivery.Owner.NodeID || notifyrpc.ValidateAddress(node.Address) != nil {
		return playercmd.ErrUnavailable
	}
	createdAtNanos := delivery.Message.CreatedAt.UnixNano()
	if delivery.Owner.Epoch <= 0 || !time.Unix(0, createdAtNanos).Equal(delivery.Message.CreatedAt) || playercmd.ValidateMessage(delivery.Message, c.opts.MaxBytes) != nil {
		return playercmd.ErrInvalid
	}
	m := delivery.Message
	req := &fw.PlayerCommandRequest{
		Version: m.Version, SourceRealmId: m.Source.RealmID, SourcePlayerId: m.Source.PlayerID,
		TargetRealmId: m.Target.RealmID, TargetPlayerId: m.Target.PlayerID, Command: m.Command,
		OperationId: m.OperationID, CreatedAtUnixNano: createdAtNanos, Body: append([]byte(nil), m.Body...),
		OwnerNodeId: delivery.Owner.NodeID, OwnerEpoch: delivery.Owner.Epoch,
	}
	if proto.Size(req) > c.opts.MaxBytes {
		return playercmd.ErrInvalid
	}
	conn, release, err := c.acquire(node)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	md, _ := metadata.FromOutgoingContext(ctx)
	md = md.Copy()
	md.Set("authorization", "Bearer "+c.opts.Key)
	ctx = metadata.NewOutgoingContext(ctx, md)
	reply, err := fw.NewPlayerCommandServiceClient(conn).Execute(ctx, req)
	if err != nil {
		if status.Code(err) == codes.Unauthenticated {
			return playercmd.ErrUnauthorized
		}
		return playercmd.ErrResultUnknown
	}
	if reply == nil || reply.Version != playercmd.Version {
		return playercmd.ErrResultUnknown
	}
	return errorForStatus(reply.Status)
}

func validNodeID(id string) bool { return id != "" && len(id) <= 128 && strings.TrimSpace(id) == id }

// Close 幂等关闭连接缓存；调用方应先排空 Worker，以免业务仍需要发起新投递。
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	var closeErr error
	for id, entry := range c.nodes {
		if err := entry.conn.Close(); err != nil && closeErr == nil {
			closeErr = err
		}
		delete(c.nodes, id)
	}
	return closeErr
}
