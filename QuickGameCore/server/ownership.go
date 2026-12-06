package server

import (
	"context"
	"time"
)

// renewOwnership 按租约周期续期；失败会标记归属不健康并记录日志，恢复后重新就绪。
func (a *Server) renewOwnership(ctx context.Context) {
	defer close(a.ownerDone)
	ticker := time.NewTicker(a.cfg.RenewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := a.owner.Renew(renewCtx)
			cancel()
			a.ownerHealthy.Store(err == nil)
			if err != nil && ctx.Err() == nil {
				a.log.Error("玩家归属续租失败，数据库校验将拒绝过期写入", "error", err)
			}
		}
	}
}
