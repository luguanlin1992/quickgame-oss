package player

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"sort"
	"time"
)

// WritebackOptions 指定有界写回扫描；零字段分别采用一分钟、32 个玩家、2 秒。
type WritebackOptions struct {
	Interval  time.Duration
	BatchSize int
	Timeout   time.Duration
}

func (o WritebackOptions) normalized() (WritebackOptions, error) {
	if o.Interval == 0 {
		o.Interval = time.Minute
	}
	if o.BatchSize == 0 {
		o.BatchSize = 32
	}
	if o.Timeout == 0 {
		o.Timeout = 2 * time.Second
	}
	if o.Interval < 0 || o.BatchSize < 1 || o.Timeout < 0 {
		return o, errors.New("writeback settings must be positive")
	}
	return o, nil
}

// FlushInterval 返回扫描需求，零表示未启用；维护器应以不大于此值的 tick 调用 FlushDue。
func (s *Service[S]) FlushInterval() time.Duration {
	if s.writeback == nil {
		return 0
	}
	return s.writeback.Interval
}

// FlushDue 有界轮转扫描，通过内部命令让保存与业务串行，禁止后台读取业务指针。
// 每次尝试推进该玩家时间，失败玩家不会饿死后续玩家；失败仍保留脏状态。
func (s *Service[S]) FlushDue(ctx context.Context, now time.Time) error {
	if s.writeback == nil {
		return nil
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.lifecycleMu.Lock()
	records := make([]*lifecycleRecord, 0, len(s.records))
	for _, r := range s.records {
		if !r.retiring && !now.Before(r.lastFlush.Add(s.writeback.Interval)) {
			records = append(records, r)
		}
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].lastFlush.Equal(records[j].lastFlush) {
			return records[i].serial < records[j].serial
		}
		return records[i].lastFlush.Before(records[j].lastFlush)
	})
	if len(records) > s.writeback.BatchSize {
		records = records[:s.writeback.BatchSize]
	}
	s.lifecycleMu.Unlock()
	var errs []error
	for _, r := range records {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		s.lifecycleMu.Lock()
		r.lastFlush = now
		token := r.owner
		poisoned := r.poisoned
		s.lifecycleMu.Unlock()
		saveCtx, cancel := context.WithTimeout(ctx, s.writeback.Timeout)
		var err error
		if poisoned {
			// panic 后运行时不再调用业务 handler；Store 的玩家锁还会等待正在退出的调用。
			err = s.flushPlayer(saveCtx, r.key, token)
		} else {
			_, err = s.runtime.CallExisting(saveCtx, r.key, command{flush: true}, 0)
		}
		cancel()
		if err != nil && !errors.Is(err, actor.ErrNotFound) && !errors.Is(err, actor.ErrRetiring) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
func (s *Service[S]) flushPlayer(ctx context.Context, key Key, token ownership.Token) error {
	if s.writeStore == nil {
		return nil
	}
	release, ok := s.gate.TryAcquire()
	if !ok {
		return actor.ErrBusy
	}
	defer release()
	err := s.writeStore.Flush(ctx, key, token)
	if errors.Is(err, ownership.ErrLost) {
		// 旧归属只能丢弃未保存普通操作；WritebackStore.Flush 负责使失效缓存可释放。
		if evictErr := s.writeStore.Evict(key, token); evictErr != nil && !errors.Is(evictErr, ownership.ErrLost) {
			return errors.Join(err, evictErr)
		}
		s.log.Warn("归属已变化，旧玩家缓存不再写回", "realm_id", key.RealmID, "player_id", key.PlayerID)
		return nil
	}
	return err
}

// FlushAll 只能在 Drain 完成后调用；包括 panic 隔离玩家的最后已发布状态。
// 每玩家有超时，失败汇总返回；失败不清理脏缓存，允许再次调用重试。
func (s *Service[S]) FlushAll(ctx context.Context) error {
	if s.writeback == nil {
		return nil
	}
	if !s.runtime.Stats().Draining {
		return errors.New("drain players before flushing all")
	}
	if err := s.runtime.Drain(ctx); err != nil {
		return err
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.lifecycleMu.Lock()
	type target struct {
		key   Key
		token ownership.Token
	}
	targets := make([]target, 0, len(s.records))
	for _, r := range s.records {
		targets = append(targets, target{r.key, r.owner})
	}
	s.lifecycleMu.Unlock()
	var errs []error
	for _, t := range targets {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		saveCtx, cancel := context.WithTimeout(ctx, s.writeback.Timeout)
		err := s.flushPlayer(saveCtx, t.key, t.token)
		cancel()
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
