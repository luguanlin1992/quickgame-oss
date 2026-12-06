// Package clientwire 为 v1 游戏连接提供唯一读循环，响应与推送独立分发。
package clientwire

import (
	"errors"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"google.golang.org/protobuf/proto"
	"net"
	"sync"
	"time"
)

// ErrProtocol 表示响应或推送不满足框架协议约束。
var ErrProtocol = errors.New("响应协议或关联不匹配")

// ServerError 是服务端返回的协议错误，不使连接自动失效。
type ServerError uint32

func (e ServerError) Error() string { return fw.Code(e).String() }

type pending struct {
	id         uint64
	command    uint32
	acceptPush bool
	response   chan *fw.Envelope
}

// Client 拥有连接；Exchange 串行化请求。回调在读循环执行，必须快速返回且不能调用 Exchange/Close。
type Client struct {
	conn    net.Conn
	callMu  sync.Mutex // 请求写入及等待序列化。
	mu      sync.Mutex // 保护 pending、协商能力和终止错误。
	pending *pending
	enabled bool
	err     error
	done    chan struct{}
	onPush  func(*fw.Envelope) error
}

// New 接管连接并立即开始读取；Close 必须由拥有者调用。
func New(conn net.Conn, onPush func(*fw.Envelope) error) *Client {
	c := &Client{conn: conn, done: make(chan struct{}), onPush: onPush}
	go c.read()
	return c
}
func (c *Client) read() {
	var terminal error
	defer func() { _ = c.conn.Close(); c.mu.Lock(); c.err = terminal; c.mu.Unlock(); close(c.done) }()
	for {
		msg, err := wire.Read(c.conn, 256<<10)
		if err != nil {
			terminal = err
			return
		}
		if msg.ProtocolVersion != 1 {
			terminal = ErrProtocol
			return
		}
		c.mu.Lock()
		if msg.Kind == fw.Kind_KIND_PUSH {
			enabled := c.enabled
			c.mu.Unlock()
			if !enabled || msg.RequestId != 0 || msg.Code != 0 || msg.Command <= 1 {
				terminal = ErrProtocol
				return
			}
			if c.onPush != nil {
				if err := c.onPush(msg); err != nil {
					terminal = err
					return
				}
			}
			continue
		}
		p := c.pending
		if msg.Kind != fw.Kind_KIND_RESPONSE || p == nil || msg.RequestId != p.id || msg.Command != p.command {
			c.mu.Unlock()
			terminal = ErrProtocol
			return
		}
		if p.command == 1 && msg.Code == 0 {
			var login fw.LoginResponse
			if proto.Unmarshal(msg.Body, &login) != nil || login.PushEnabled && !p.acceptPush {
				c.mu.Unlock()
				terminal = ErrProtocol
				return
			}
			c.enabled = login.PushEnabled
		}
		c.pending = nil
		p.response <- msg
		c.mu.Unlock()
	}
}

// Exchange 发送一条请求，唯一读循环可在期间分发任意推送。超时关闭连接，避免迟到响应串线。
func (c *Client) Exchange(id uint64, command uint32, req, resp proto.Message, timeout time.Duration) error {
	c.callMu.Lock()
	defer c.callMu.Unlock()
	body, err := proto.Marshal(req)
	if err != nil {
		return err
	}
	p := &pending{id: id, command: command, response: make(chan *fw.Envelope, 1)}
	if login, ok := req.(*fw.LoginRequest); ok {
		p.acceptPush = login.AcceptPush
	}
	c.mu.Lock()
	if c.err != nil {
		err = c.err
		c.mu.Unlock()
		return err
	}
	c.pending = p
	c.mu.Unlock()
	deadline := time.Now().Add(timeout)
	_ = c.conn.SetWriteDeadline(deadline)
	if err = wire.Write(c.conn, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, RequestId: id, Command: command, Body: body}, 256<<10); err != nil {
		_ = c.conn.Close()
		return err
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	var res *fw.Envelope
	select {
	case res = <-p.response:
	case <-c.done:
		select {
		case res = <-p.response:
		default:
			return c.Err()
		}
	case <-timer.C:
		_ = c.conn.Close()
		return &net.OpError{Op: "read", Net: "tcp", Err: timeoutError{}}
	}
	if res.Code != 0 {
		return ServerError(res.Code)
	}
	if proto.Unmarshal(res.Body, resp) != nil {
		return ErrProtocol
	}
	return nil
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "request timed out" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// Wait 在请求间隔保持读取，不丢弃跨越间隔边界的半帧。
func (c *Client) Wait(interval time.Duration) error {
	if interval <= 0 {
		return nil
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-c.done:
		return c.Err()
	case <-timer.C:
		return nil
	}
}

// Err 返回读取循环的终止原因；运行中为 nil。
func (c *Client) Err() error { c.mu.Lock(); defer c.mu.Unlock(); return c.err }

// Done 在唯一读取循环实际退出后关闭。
func (c *Client) Done() <-chan struct{} { return c.done }

// Close 中断网络 I/O 并等待读循环退出。
func (c *Client) Close() { _ = c.conn.Close(); <-c.done }
