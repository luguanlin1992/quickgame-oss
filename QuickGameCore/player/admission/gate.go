// Package admission 为共享资源提供不排队的进程内并发准入。
package admission

import (
	"errors"
	"sync"
)

// Stats 是准入占用和累计拒绝快照。
type Stats struct {
	Limit, InFlight int
	Rejected        uint64
}

// Gate 限制实际执行数量；等待方取消不能提前释放正在执行的名额。
type Gate struct {
	mu    sync.Mutex
	stats Stats
}

// New 创建正容量准入器。
func New(limit int) (*Gate, error) {
	if limit <= 0 {
		return nil, errors.New("admission limit must be positive")
	}
	return &Gate{stats: Stats{Limit: limit}}, nil
}

// TryAcquire 立即接受或拒绝；执行方必须在真正结束时调用幂等 release。
func (g *Gate) TryAcquire() (release func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stats.InFlight >= g.stats.Limit {
		g.stats.Rejected++
		return nil, false
	}
	g.stats.InFlight++
	var once sync.Once
	return func() { once.Do(func() { g.mu.Lock(); g.stats.InFlight--; g.mu.Unlock() }) }, true
}

// Stats 返回一致的准入快照。
func (g *Gate) Stats() Stats { g.mu.Lock(); defer g.mu.Unlock(); return g.stats }
