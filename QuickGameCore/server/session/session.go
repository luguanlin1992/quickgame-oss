// Package session 保存连接绑定的可信身份，不持有业务实体。
package session

import (
	"errors"
	"sync"
	"time"
)

var ErrClosed = errors.New("session closed")

var ErrAlreadyBound = errors.New("session already bound")

// ErrAuthenticationInProgress 表示会话身份正在由其他登录路径建立；调用方不应阻塞等待。
var ErrAuthenticationInProgress = errors.New("session authentication already in progress")

// Identity 是由登录票据确认的区服和玩家身份。
type Identity struct {
	RealmID    uint32 // 登录票据确认的区服。
	PlayerID   int64  // 登录票据确认的玩家。
	Generation uint64 // 玩家 actor 当前会话代次，用于拒绝旧连接请求。
}

// Session 保存一条连接的身份绑定和互斥状态。
type Session struct {
	id       uint64
	closeMu  sync.Mutex // 只保护关闭时间；Close 不等待 Authenticate 的业务回调。
	closedAt time.Time
	// mu 同时保护 identity 和 bound，并串行化登录身份建立。
	mu          sync.Mutex
	identity    Identity
	pushEnabled bool // 受 mu 保护，只在登录协商时设置。
	bound       bool // 一旦绑定即保持为 true，连接不能切换玩家身份。
}

// New 创建尚未绑定可信玩家身份的连接会话。
func New(id uint64) *Session { return &Session{id: id} }

// ID 返回当前服务实例内唯一的连接会话编号。
func (s *Session) ID() uint64 { return s.id }

// Identity 返回已绑定身份及其是否存在。
func (s *Session) Identity() (Identity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.identity, s.bound
}

// Bind 绑定身份一次；已绑定的会话不能更换身份。
func (s *Session) Bind(id Identity) error {
	return s.Authenticate(func() (Identity, error) { return id, nil })
}

// Authenticate 串行化身份建立；回调不得再次访问当前 Session。
func (s *Session) Authenticate(bind func() (Identity, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bindLocked(bind)
}

// TryBind 非阻塞地尝试建立会话身份，供已持有玩家 actor 的调用路径使用。
// 若另一登录流程持有 Session 锁，此方法返回 ErrAuthenticationInProgress，避免等待对方的 actor 调用。
func (s *Session) TryBind(id Identity) error {
	if !s.mu.TryLock() {
		return ErrAuthenticationInProgress
	}
	defer s.mu.Unlock()
	return s.bindLocked(func() (Identity, error) { return id, nil })
}

// bindLocked 与 Authenticate 共用绑定校验；调用方必须已持有 s.mu。
func (s *Session) bindLocked(bind func() (Identity, error)) error {
	if _, closed := s.ClosedAt(); closed {
		return ErrClosed
	}
	if s.bound {
		return ErrAlreadyBound
	}
	id, err := bind()
	if err != nil {
		return err
	}
	if id.RealmID == 0 || id.PlayerID == 0 || id.Generation == 0 {
		return errors.New("invalid session identity")
	}
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if !s.closedAt.IsZero() {
		return ErrClosed
	}
	s.identity = id
	s.bound = true
	return nil
}

// Close 记录不可逆的连接关闭事实，重复调用保留首次时间，不等待登录完成。
func (s *Session) Close() {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.closedAt.IsZero() {
		s.closedAt = time.Now()
	}
}

// ClosedAt 返回关闭时间；生命周期维护不需要读取或等待身份绑定。
func (s *Session) ClosedAt() (time.Time, bool) {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return s.closedAt, !s.closedAt.IsZero()
}
