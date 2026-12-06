// Package transport 提供有界 TCP 接入与排空，不包含游戏规则。
package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"github.com/gorilla/websocket"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// Options 定义传输容量、限流和各阶段超时上限。
type Options struct {
	MaxFrameBytes uint32 // 单个 Envelope 上限，不含帧头。

	MaxConnections   int // 同时接入连接数上限。
	OutboundMessages int // 每连接待发送消息数上限。
	OutboundBytes    int // 每连接待发送及在途消息的字节预算，含帧头。

	RequestsPerSecond, RequestBurst int // 每连接限流速率与突发额度。

	HandshakeTimeout, IdleTimeout, WriteTimeout, RequestTimeout time.Duration // 握手、空闲读取、写入和单请求时限。
}

// Handler 将已校验的请求交给上层业务服务，并返回关联响应。
type Handler func(context.Context, *session.Session, *frameworkv1.Envelope) *frameworkv1.Envelope

// Stats 是传输层连接和拒绝请求计数的快照。
type Stats struct {
	Connections                  int
	Accepted, Rejected, Requests uint64
	Draining                     bool
}

// Server 接受有界 TCP 连接并将请求交给上层 handler。
type Server struct {
	hooks  Hooks
	byID   map[uint64]*peer // 受 mu 保护，查找后释放全局锁再入队。
	opts   Options
	handle Handler
	log    *slog.Logger
	mu     sync.Mutex // 保护 listener、peers 与启动/排空状态。
	// listener 和 peers 是服务当前接管的网络资源。
	listener       net.Listener
	stopAccepts    []func() error
	closeListeners []func() error
	peers          map[*peer]struct{}
	started        bool           // listener 已交给 Serve，避免重复启动。
	tcpStarted     bool           // TCP Serve 仍保持单次接管；KCP 使用独立的 managed registration。
	draining       bool           // 拒绝接收新连接并进入排空阶段。
	wg             sync.WaitGroup // 等待 accept 和所有连接处理循环退出。
	done           chan struct{}  // 排空完成后关闭，允许多个调用者等待同一结果。
	// ids 分配进程内会话号，其余计数器供只读运行统计使用。
	ids, accepted, rejected, requests atomic.Uint64
}

// New 校验传输限制并构造尚未监听的 TCP 服务。
func New(opts Options, h Handler, logger *slog.Logger, hooks ...Hooks) (*Server, error) {
	if h == nil || logger == nil || opts.MaxConnections <= 0 || opts.MaxFrameBytes == 0 || opts.OutboundMessages <= 0 || opts.OutboundBytes < int(opts.MaxFrameBytes)+4 || opts.RequestBurst <= 0 || opts.RequestsPerSecond <= 0 || opts.HandshakeTimeout <= 0 || opts.IdleTimeout <= 0 || opts.WriteTimeout <= 0 || opts.RequestTimeout <= 0 {
		return nil, errors.New("invalid transport options")
	}
	var hks Hooks
	if len(hooks) > 0 {
		hks = hooks[0]
	}
	return &Server{hooks: hks, byID: make(map[uint64]*peer), opts: opts, handle: h, log: logger, peers: make(map[*peer]struct{}), done: make(chan struct{})}, nil
}

// Serve 接管 listener 并持续接收连接；listener 的关闭由 Drain 管理。
func (s *Server) Serve(ln net.Listener) error {
	s.mu.Lock()
	if s.tcpStarted {
		s.mu.Unlock()
		return errors.New("server already has a TCP listener")
	}
	s.tcpStarted = true
	s.mu.Unlock()
	return s.ServeManaged(ln, ln.Close, nil)
}

// ServeManaged 支持底层监听器在排空时先停止接入、保留数据通道，待活动 peer 退出后再关闭。
func (s *Server) ServeManaged(ln net.Listener, stopAccept, closeListener func() error, drainGrace ...time.Duration) error {
	var grace time.Duration
	if len(drainGrace) > 0 {
		grace = drainGrace[0]
	}
	s.mu.Lock()
	s.started = true
	if s.draining {
		s.mu.Unlock()
		if closeListener != nil {
			_ = closeListener()
		} else {
			_ = ln.Close()
		}
		return nil
	}
	if s.listener == nil {
		s.listener = ln
	}
	s.stopAccepts = append(s.stopAccepts, stopAccept)
	s.closeListeners = append(s.closeListeners, closeListener)
	s.mu.Unlock()
	for {
		conn, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			draining := s.draining
			s.mu.Unlock()
			if draining {
				return nil
			}
			return err
		}
		s.mu.Lock()
		if s.draining || len(s.peers) >= s.opts.MaxConnections {
			s.mu.Unlock()
			s.rejected.Add(1)
			_ = conn.Close()
			continue
		}
		p := newPeer(conn, s.ids.Add(1), s.opts)
		s.mu.Unlock()
		p.drainGrace = grace
		s.attach(p)
	}
}

// WebSocketHandler 将每条 binary message 作为一个且仅一个现有长度帧处理。
// checkOrigin 为空时采用 Gorilla 默认的同源校验。
func (s *Server) WebSocketHandler(checkOrigin func(*http.Request) bool) http.Handler {
	upgrader := websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 4096, CheckOrigin: checkOrigin, HandshakeTimeout: s.opts.HandshakeTimeout}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		if s.draining || len(s.peers) >= s.opts.MaxConnections {
			s.mu.Unlock()
			s.rejected.Add(1)
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		s.mu.Unlock()
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		c := ws.NetConn()
		p := newPeer(c, s.ids.Add(1), s.opts)
		p.readMessage = func(max uint32) (*frameworkv1.Envelope, error) {
			kind, rd, err := ws.NextReader()
			if err != nil {
				return nil, err
			}
			if kind != websocket.BinaryMessage {
				return nil, errors.New("websocket requires binary messages")
			}
			b, err := io.ReadAll(io.LimitReader(rd, int64(max)+5))
			if err != nil {
				return nil, err
			}
			if len(b) > int(max)+4 || len(b) < 5 {
				return nil, wire.ErrFrameSize
			}
			frame := bytes.NewReader(b)
			msg, err := wire.Read(frame, max)
			if err == nil && frame.Len() != 0 {
				return nil, wire.ErrFrameSize
			}
			return msg, err
		}
		p.writeMessage = func(m *frameworkv1.Envelope, max uint32) error {
			var b bytes.Buffer
			if err := wire.Write(&b, m, max); err != nil {
				return err
			}
			_ = ws.SetWriteDeadline(time.Now().Add(s.opts.WriteTimeout))
			return ws.WriteMessage(websocket.BinaryMessage, b.Bytes())
		}
		s.mu.Lock()
		if s.draining || len(s.peers) >= s.opts.MaxConnections {
			s.mu.Unlock()
			_ = ws.Close()
			s.rejected.Add(1)
			return
		}
		s.mu.Unlock()
		s.attach(p)
	})
}

func (s *Server) attach(p *peer) {
	s.mu.Lock()
	if s.draining || len(s.peers) >= s.opts.MaxConnections {
		s.mu.Unlock()
		s.rejected.Add(1)
		_ = p.conn.Close()
		return
	}
	s.peers[p] = struct{}{}
	s.byID[p.session.ID()] = p
	s.wg.Add(1)
	s.accepted.Add(1)
	s.mu.Unlock()
	go s.servePeer(p)
}

func (s *Server) servePeer(p *peer) {
	defer func() {
		p.session.Close()
		s.mu.Lock()
		draining := s.draining
		s.mu.Unlock()
		p.mu.Lock()
		wrote := p.wrote
		p.mu.Unlock()
		if draining && wrote && p.drainGrace > 0 {
			timer := time.NewTimer(p.drainGrace)
			select {
			case <-timer.C:
			case <-p.ctx.Done():
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			}
		}
		p.cancel()
		_ = p.conn.Close()
		s.mu.Lock()
		delete(s.peers, p)
		delete(s.byID, p.session.ID())
		s.mu.Unlock()
		if s.hooks.Closed != nil {
			s.hooks.Closed(p.session)
		}
		s.wg.Done()
	}()
	if conn, ok := p.conn.(*tls.Conn); ok && !s.handshake(p, conn) {
		return
	}
	go p.writeLoop()
	s.readLoop(p)
	p.closeOutput()
	<-p.writerDone
}

func (s *Server) handshake(p *peer, conn *tls.Conn) bool {
	s.mu.Lock()
	if s.draining {
		s.mu.Unlock()
		return false
	}
	p.handshaking = true
	deadline := p.accepted.Add(s.opts.HandshakeTimeout)
	// TLS 握手包含读和写，单独 SetReadDeadline 无法约束慢客户端。
	_ = conn.SetDeadline(deadline)
	s.mu.Unlock()
	ctx, cancel := context.WithDeadline(p.ctx, deadline)
	err := conn.HandshakeContext(ctx)
	cancel()
	s.mu.Lock()
	p.handshaking = false
	draining := s.draining
	if err == nil && !draining {
		_ = conn.SetDeadline(time.Time{})
	}
	s.mu.Unlock()
	if err != nil {
		s.log.Debug("TLS 握手失败", "session_id", p.session.ID(), "error", err)
	}
	return err == nil && !draining
}

func (s *Server) readLoop(p *peer) {
	var lastID uint64
	tokens := float64(s.opts.RequestBurst)
	updated := time.Now()
	for {
		// deadline 设置也与 Drain 同锁，避免覆盖停机设置的立即超时。
		s.mu.Lock()
		if _, closed := p.session.ClosedAt(); s.draining || closed {
			s.mu.Unlock()
			return
		}
		deadline := p.accepted.Add(s.opts.HandshakeTimeout)
		if _, authenticated := p.session.Identity(); authenticated {
			deadline = time.Now().Add(s.opts.IdleTimeout)
		}
		_ = p.conn.SetReadDeadline(deadline)
		s.mu.Unlock()
		req, err := p.readMessage(s.opts.MaxFrameBytes)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				s.log.Debug("读取连接结束", "session_id", p.session.ID(), "error", err)
			}
			return
		}
		s.mu.Lock()
		draining := s.draining
		s.mu.Unlock()
		if draining {
			return
		}
		var res *frameworkv1.Envelope
		now := time.Now()
		tokens += now.Sub(updated).Seconds() * float64(s.opts.RequestsPerSecond)
		updated = now
		if tokens > float64(s.opts.RequestBurst) {
			tokens = float64(s.opts.RequestBurst)
		}
		switch {
		case tokens < 1:
			if req.RequestId > lastID {
				lastID = req.RequestId
			}
			res = errorResponse(req, uint32(frameworkv1.Code_CODE_RATE_LIMITED))
		case req.ProtocolVersion != 1 || req.Kind != frameworkv1.Kind_KIND_REQUEST || req.RequestId == 0 || req.RequestId <= lastID || req.Code != uint32(frameworkv1.Code_CODE_OK):
			tokens--
			res = errorResponse(req, uint32(frameworkv1.Code_CODE_BAD_REQUEST))
		default:
			lastID = req.RequestId
			tokens--
			s.requests.Add(1)
			ctx, cancel := context.WithTimeout(p.ctx, s.opts.RequestTimeout)
			res = s.invoke(ctx, p.session, req)
			cancel()
		}
		if err := p.enqueue(res); err != nil {
			s.log.Debug("关闭慢连接", "session_id", p.session.ID(), "error", err)
			return
		}
		if s.hooks.ResponseQueued != nil {
			s.hooks.ResponseQueued(p.session, res)
		}
	}
}

func (s *Server) invoke(ctx context.Context, sess *session.Session, req *frameworkv1.Envelope) (res *frameworkv1.Envelope) {
	defer func() {
		if recover() != nil {
			s.log.Error("请求处理 panic", "session_id", sess.ID(), "stack", string(debug.Stack()))
			res = errorResponse(req, uint32(frameworkv1.Code_CODE_INTERNAL))
		}
	}()
	res = s.handle(ctx, sess, req)
	if res == nil {
		res = errorResponse(req, uint32(frameworkv1.Code_CODE_INTERNAL))
	}
	return
}

func errorResponse(req *frameworkv1.Envelope, code uint32) *frameworkv1.Envelope {
	return &frameworkv1.Envelope{ProtocolVersion: 1, Command: req.Command, RequestId: req.RequestId, Kind: frameworkv1.Kind_KIND_RESPONSE, Code: code}
}

// Drain 停止接收新请求并等待活动连接排空，ctx 到期时关闭剩余连接。
func (s *Server) Drain(ctx context.Context) error {
	s.mu.Lock()
	if !s.draining {
		s.draining = true
		for _, stop := range s.stopAccepts {
			if stop != nil {
				_ = stop()
			}
		}
		for p := range s.peers {
			_ = p.conn.SetReadDeadline(time.Now())
			if p.handshaking {
				p.cancel()
				_ = p.conn.SetWriteDeadline(time.Now())
			}
		}
		go func() {
			s.wg.Wait()
			for _, closeListener := range s.closeListeners {
				if closeListener != nil {
					_ = closeListener()
				}
			}
			close(s.done)
		}()
	}
	s.mu.Unlock()
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		for p := range s.peers {
			p.session.Close()
			p.cancel()
			_ = p.conn.Close()
		}
		s.mu.Unlock()
		return ctx.Err()
	}
}

func (s *Server) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Stats{Connections: len(s.peers), Accepted: s.accepted.Load(), Rejected: s.rejected.Load(), Requests: s.requests.Load(), Draining: s.draining}
}
