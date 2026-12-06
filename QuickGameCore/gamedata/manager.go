// Package gamedata 提供策划数据校验和整包快照发布，不包含具体业务表。
package gamedata

import (
	"errors"
	"sync"
	"sync/atomic"
)

// Manager 发布不可变快照。decode 必须每次创建独立对象，T 的查询接口
// 不得暴露共享可变容器。Current 返回值可以在整个请求期间保留。
type Manager[T any] struct {
	mu      sync.Mutex               // 串行化 reload，避免较早读取的数据晚发布。
	decode  func([]byte) (*T, error) // 每次创建独立、只读快照的解码器。
	current atomic.Pointer[T]        // 通过原子替换向读者发布当前版本。
}

// New 解码并校验初始数据包，成功后发布首个只读快照。
func New[T any](decode func([]byte) (*T, error), data []byte) (*Manager[T], error) {
	if decode == nil {
		return nil, errors.New("snapshot decoder is required")
	}
	m := &Manager[T]{decode: decode}
	if err := m.Reload(data); err != nil {
		return nil, err
	}
	return m, nil
}

// Current 返回值副本。T 内部共享容器应由其类型封装为只读接口。
func (m *Manager[T]) Current() T {
	p := m.current.Load()
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// Reload 串行化候选包解码和发布；解码失败时保留旧快照。
func (m *Manager[T]) Reload(data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next, err := m.decode(data)
	if err != nil {
		return err
	}
	if next == nil {
		return errors.New("decoder returned nil snapshot")
	}
	m.current.Store(next)
	return nil
}
