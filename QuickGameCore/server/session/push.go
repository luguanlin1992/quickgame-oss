package session

// SetPushEnabled 在登录绑定完成后、登录响应入队前设置能力。
func (s *Session) SetPushEnabled(enabled bool) { s.mu.Lock(); s.pushEnabled = enabled; s.mu.Unlock() }

// PushEnabled 返回协商的能力；不代表连接仍在线或登录响应已入队。
func (s *Session) PushEnabled() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.pushEnabled }
