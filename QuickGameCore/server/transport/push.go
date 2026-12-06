package transport

import (
	"errors"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
)

var ErrDraining = errors.New("transport draining")

// Hooks 在连接读循环同步调用，禁止网络 I/O；注册后不得修改。
type Hooks struct {
	ResponseQueued func(*session.Session, *fw.Envelope) // 仅在响应成功入队后调用。
	Closed         func(*session.Session)               // 连接关闭后调用一次，旧连接清理不得影响新会话。
}

// Send 按进程内会话编号复制并投递；只接受主动推送，不能用于伪造请求响应。
func (s *Server) Send(id uint64, msg *fw.Envelope) error {
	if msg == nil || msg.Kind != fw.Kind_KIND_PUSH || msg.RequestId != 0 || msg.Code != 0 || msg.ProtocolVersion != 1 {
		return errors.New("invalid push envelope")
	}
	s.mu.Lock()
	p := s.byID[id]
	draining := s.draining
	s.mu.Unlock()
	if draining {
		return ErrDraining
	}
	if p == nil {
		return session.ErrClosed
	}
	if _, closed := p.session.ClosedAt(); closed {
		return session.ErrClosed
	}
	return p.enqueue(msg)
}
