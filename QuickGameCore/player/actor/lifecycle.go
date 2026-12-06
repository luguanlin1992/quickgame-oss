package actor

import "context"

// Retire 在无排队/在途任务时关闭实体，退出后清理，成功才释放容量。
// eligible 在注册锁内调用，必须轻量且不得重入 runtime。cleanup 在锁外执行，
// 必须幂等、遵守 ctx；失败保留原清理闭包及占位，后续 Retire 重试。
// true 表示本次移除成功；false,nil 表示不存在、不符合回收条件或已有清理者。
func (r *Runtime[K, C, R]) Retire(ctx context.Context, key K, eligible func() bool, cleanup func(context.Context) error) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	r.mu.Lock()
	if r.draining {
		r.mu.Unlock()
		return false, ErrDraining
	}
	e, ok := r.entities[key]
	if !ok || e.cleaning || e.poisoned || e.pending != 0 || e.running != 0 {
		r.mu.Unlock()
		return false, nil
	}
	if !e.retiring {
		if eligible == nil || !eligible() {
			r.mu.Unlock()
			return false, nil
		}
		e.retiring = true
		e.cleanup = cleanup
		close(e.queue)
	}
	e.cleaning = true
	// 与 Drain 的置位共锁，Wait 开始后不会新增清理任务。
	r.wg.Add(1)
	r.mu.Unlock()
	defer r.wg.Done()
	var err error
	select {
	case <-e.done:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err == nil && e.cleanup != nil {
		err = e.cleanup(ctx)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e.cleaning = false
	if err != nil {
		r.counters.RetireFailures++
		return false, err
	}
	delete(r.entities, key)
	r.counters.Retired++
	return true, nil
}
