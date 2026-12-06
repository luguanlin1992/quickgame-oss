package server

import (
	"context"
	"time"
)

// maintainPlayers 单循环执行有界回收，取消后不再启动下一轮。
func (a *Server) maintainPlayers(ctx context.Context) {
	defer close(a.lifecycleDone)
	interval := a.cfg.SweepInterval
	if p, ok := a.players.(interface{ FlushInterval() time.Duration }); ok {
		if d := p.FlushInterval(); d > 0 && d < interval {
			interval = d
		}
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if p, ok := a.players.(interface {
				FlushDue(context.Context, time.Time) error
			}); ok {
				if err := p.FlushDue(ctx, now); err != nil && ctx.Err() == nil {
					a.log.Warn("玩家定时保存失败，将重试", "error", err)
				}
			}
			sweepCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			err := a.players.Sweep(sweepCtx, now)
			cancel()
			if err != nil && ctx.Err() == nil {
				a.log.Warn("玩家回收未全部完成，将重试", "error", err)
			}
		}
	}
}
