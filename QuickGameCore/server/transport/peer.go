package transport

import (
	"context"
	"errors"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"google.golang.org/protobuf/proto"
	"net"
	"sync"
	"time"
)

var ErrBackpressure = errors.New("outbound queue full")

type outgoing struct {
	msg  *frameworkv1.Envelope
	size int // 从入队到写完都计入连接的出站字节预算，含 4 字节帧头。
}
type peer struct {
	conn         net.Conn
	readMessage  func(uint32) (*frameworkv1.Envelope, error)
	writeMessage func(*frameworkv1.Envelope, uint32) error
	session      *session.Session
	opts         Options
	out          chan outgoing      // 响应与推送共用队列，关闭和入队由 mu 串行化。
	mu           sync.Mutex         // 保护 bytes 预算计数、closed 状态及队列关闭。
	closed       bool               // 一旦关闭不能再入队；关闭不等待写循环。
	bytes        int                // 当前排队和写出中的消息总字节数。
	ctx          context.Context    // 取消连接读写及请求处理的生命周期。
	cancel       context.CancelFunc // 连接结束或排空超时时触发 ctx 取消。
	writerDone   chan struct{}      // 写循环退出时关闭，供连接清理等待。
	accepted     time.Time          // 连接接受时间，握手超时从此刻计算。
	handshaking  bool               // 由 Server.mu 保护，便于排空时中断双向 TLS 握手。
	drainGrace   time.Duration
	wrote        bool // 由 peer.mu 保护；排空时保留已写入底层可靠传输发送队列的时间。
}

func newPeer(conn net.Conn, id uint64, opts Options) *peer {
	ctx, cancel := context.WithCancel(context.Background())
	return &peer{conn: conn, readMessage: func(max uint32) (*frameworkv1.Envelope, error) { return wire.Read(conn, max) }, writeMessage: func(m *frameworkv1.Envelope, max uint32) error { return wire.Write(conn, m, max) }, session: session.New(id), opts: opts, out: make(chan outgoing, opts.OutboundMessages), ctx: ctx, cancel: cancel, writerDone: make(chan struct{}), accepted: time.Now()}
}

// enqueue 复制载荷并非阻塞入队；只有 writeLoop 写 socket。
func (p *peer) enqueue(msg *frameworkv1.Envelope) error {
	if msg == nil {
		return errors.New("nil response")
	}
	size := proto.Size(msg) + 4
	if uint64(size-4) > uint64(p.opts.MaxFrameBytes) {
		return wire.ErrFrameSize
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.ctx.Err() != nil {
		return session.ErrClosed
	}
	if size > p.opts.OutboundBytes-p.bytes {
		return ErrBackpressure
	}
	select {
	case p.out <- outgoing{msg: proto.Clone(msg).(*frameworkv1.Envelope), size: size}:
		p.bytes += size
		return nil
	default:
		return ErrBackpressure
	}
}

func (p *peer) writeLoop() {
	defer close(p.writerDone)
	for item := range p.out {
		_ = p.conn.SetWriteDeadline(time.Now().Add(p.opts.WriteTimeout))
		err := p.writeMessage(item.msg, p.opts.MaxFrameBytes)
		p.mu.Lock()
		p.bytes -= item.size
		p.mu.Unlock()
		if err != nil {
			p.session.Close()
			p.cancel()
			_ = p.conn.Close()
			return
		}
		p.mu.Lock()
		p.wrote = true
		p.mu.Unlock()
	}
}

// closeOutput 与 enqueue 互斥，重复调用安全；已入队消息仍由写循环排空。
func (p *peer) closeOutput() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.closed = true
		close(p.out)
	}
}
