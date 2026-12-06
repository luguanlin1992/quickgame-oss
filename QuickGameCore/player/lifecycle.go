package player

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/admission"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"math"
	"sort"
	"time"
)

// LifecycleOptions 指定离线保留期及显式临时状态丢弃策略。
type LifecycleOptions struct {
	IdleTimeout      time.Duration
	DiscardTransient bool
}

// LifecycleStats 区分在线、离线、回收占位及因临时状态不能回收的实体。
type LifecycleStats struct{ Online, Offline, Retiring, Retained, Poisoned int }

type lifecycleRecord struct {
	lastFlush                        time.Time // 最近写回尝试时间，受 lifecycleMu 保护；失败仍推进以保证公平。
	lastInternal                     time.Time // 最近内部业务活动；无会话和断线演员据此延后回收。
	generation                       uint64    // 当前会话代次，受 lifecycleMu 保护。
	pushReady, pushEnabled, poisoned bool      // 登录响应入队、能力和隔离标记，同锁保护。
	key                              Key
	serial                           uint64            // 实例序号用于轮转扫描和重建身份区分，不复用。
	created                          time.Time         // 登录未开始或失败的占位从创建时计离线保留期。
	session                          *session.Session  // 只跟踪最新成功/提交结果不确定的登录连接，旧连接不影响它。
	uncertain                        []ownership.Token // 条件清理候选：提交结果不确定或已获取但尚未绑定的新代次；最多保留最新候选及其前代。
	owner                            ownership.Token   // 清理只释放此代次，不能释放新归属。
	retained, retiring               bool              // 由 Service.lifecycleMu 保护，回收不清除未知内存状态。
}

// 新建记录只能由 runtime 的轻量 factory 调用。锁序始终 runtime → lifecycle。
func (s *Service[S]) newRecord(key Key) *lifecycleRecord {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.serial == math.MaxUint64 {
		panic("actor instance sequence exhausted")
	}
	s.serial++
	rec := &lifecycleRecord{key: key, serial: s.serial, created: time.Now(), lastFlush: time.Now()}
	s.records[key] = rec
	return rec
}

func (s *Service[S]) nextGeneration() (uint64, error) {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	if s.generation == math.MaxUint64 {
		return 0, errors.New("session generation exhausted")
	}
	s.generation++
	return s.generation, nil
}

// eligibleLocked 只用于 lifecycleMu 下；关闭时间独立于 Session.Authenticate 锁。
func (s *Service[S]) eligibleLocked(rec *lifecycleRecord, now time.Time) bool {
	if rec.retiring {
		return true
	}
	if rec.retained && !s.lifecycle.DiscardTransient {
		return false
	}
	at := rec.created
	if rec.session != nil {
		var closed bool
		at, closed = rec.session.ClosedAt()
		if !closed {
			return false
		}
	}
	if rec.lastInternal.After(at) {
		at = rec.lastInternal
	}
	return !now.Before(at.Add(s.lifecycle.IdleTimeout))
}

// Sweep 用单个维护调用有界回收；每轮最多 32 个清理，每个最多 1 秒。
// 清理失败保留 runtime 占位及原 token；轮转起点避免坏 key 饿死后续候选。
func (s *Service[S]) Sweep(ctx context.Context, now time.Time) error {
	s.sweepMu.Lock()
	defer s.sweepMu.Unlock()
	s.lifecycleMu.Lock()
	candidates := make([]*lifecycleRecord, 0, len(s.records))
	for _, rec := range s.records {
		if s.eligibleLocked(rec, now) {
			candidates = append(candidates, rec)
		}
	}
	s.lifecycleMu.Unlock()
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].serial < candidates[j].serial })
	start := sort.Search(len(candidates), func(i int) bool { return candidates[i].serial > s.cursor })
	var errs []error
	for n := 0; n < len(candidates) && n < 32; n++ {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		rec := candidates[(start+n)%len(candidates)]
		s.cursor = rec.serial
		cleanupCtx, cancel := context.WithTimeout(ctx, time.Second)
		removed, err := s.runtime.Retire(cleanupCtx, rec.key, func() bool {
			s.lifecycleMu.Lock()
			defer s.lifecycleMu.Unlock()
			if s.records[rec.key] != rec || !s.eligibleLocked(rec, now) {
				return false
			}
			rec.retiring = true
			return true
		}, func(ctx context.Context) error {
			// 回收占位已禁止新命令，确认 token 与候选 token 均不会再变化。
			if err := s.flushPlayer(ctx, rec.key, rec.owner); err != nil {
				return err
			}
			if s.writeStore != nil {
				if err := s.writeStore.Evict(rec.key, rec.owner); err != nil && !errors.Is(err, ownership.ErrLost) {
					return err
				}
			}
			if s.owners != nil {
				tokens := append([]ownership.Token{rec.owner}, rec.uncertain...)
				for _, token := range tokens {
					if token.Epoch > 0 {
						if err := s.owners.ReleasePlayer(ctx, ownership.Key{RealmID: rec.key.RealmID, PlayerID: rec.key.PlayerID}, token); err != nil {
							return err
						}
					}
				}
			}
			return nil
		})
		cancel()
		if err != nil {
			errs = append(errs, err)
		}
		if removed {
			s.lifecycleMu.Lock()
			if s.records[rec.key] == rec {
				delete(s.records, rec.key)
			}
			s.lifecycleMu.Unlock()
		}
	}
	return errors.Join(errs...)
}

// LifecycleStats 返回生命周期快照，不返回玩家身份信息。
func (s *Service[S]) LifecycleStats() LifecycleStats {
	s.lifecycleMu.Lock()
	var stats LifecycleStats
	for _, rec := range s.records {
		if rec.retiring {
			stats.Retiring++
			continue
		}
		if rec.retained && !s.lifecycle.DiscardTransient {
			stats.Retained++
		}
		if rec.session != nil {
			if _, closed := rec.session.ClosedAt(); !closed {
				stats.Online++
				continue
			}
		}
		stats.Offline++
	}
	s.lifecycleMu.Unlock()
	stats.Poisoned = s.runtime.Stats().Poisoned
	return stats
}

// AdmissionStats 返回进程内玩家数据库请求准入统计。
func (s *Service[S]) AdmissionStats() admission.Stats { return s.gate.Stats() }

// rememberUncertain 不替换仍有效的已确认会话。候选包括 Claim 提交结果不确定的 token，
// 以及 TryAcquireIdle 已成功但因预期不匹配或旧缓存清理失败而尚未绑定的本地 token。
// Claim 在行锁内单调递增 epoch；最新候选 E 表示事务读到 E-1，因此小于 E-1 的未确认 token
// 已不可能持有归属。保留已观察的 E-1 与 E（最多两个），同时独立保留确认 token，避免无界增长。
func (s *Service[S]) rememberUncertain(rec *lifecycleRecord, token ownership.Token) {
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	kept := make([]ownership.Token, 0, 2)
	for _, old := range rec.uncertain {
		if old.Epoch >= token.Epoch-1 && old != token {
			kept = append(kept, old)
		}
	}
	rec.uncertain = append(kept, token)
}
