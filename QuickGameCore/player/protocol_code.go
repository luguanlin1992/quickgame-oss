package player

// ProtocolCode 将框架错误转换为客户端协议码，供自定义登录适配器复用默认映射。
func (s *Service[S]) ProtocolCode(err error) uint32 { return s.errorCode(err) }
