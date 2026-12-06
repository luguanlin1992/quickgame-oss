package app

// databaseStats 显式选择安全的池统计，不暴露连接配置或玩家身份。
func (a *App) databaseStats() map[string]any {
	if a.database == nil {
		return nil
	}
	s := a.database.Stat()
	return map[string]any{"max_connections": s.MaxConns(), "total_connections": s.TotalConns(), "acquired_connections": s.AcquiredConns(), "idle_connections": s.IdleConns(), "acquire_count": s.AcquireCount(), "empty_acquire_count": s.EmptyAcquireCount(), "canceled_acquire_count": s.CanceledAcquireCount(), "acquire_duration_ms": s.AcquireDuration().Milliseconds()}
}
