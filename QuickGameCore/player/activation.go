package player

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"time"
)

// ActivateIdle 在同一玩家 actor 中获取已存在玩家的空闲归属，并复用本节点已有的有效实例。
// 获取结果未知时只记录候选 token 供正常生命周期条件清理，绝不据此执行业务。
func (s *Service[S]) ActivateIdle(ctx context.Context, key ownership.Key) (ownership.Token, error) {
	if s.idleOwnership == nil || s.internal == nil || key.RealmID == 0 || key.PlayerID == 0 {
		return ownership.Token{}, playercmd.ErrDisabled
	}
	res, err := s.runtime.Call(ctx, key, command{activate: true}, 32)
	if err != nil {
		return res.owner, err
	}
	return res.owner, nil
}

// activateActor 只能由该玩家的串行 handler 调用；数据库归属检查不在 factory 中执行。
func (s *Service[S]) activateActor(ctx context.Context, key Key, rec *lifecycleRecord, owner *ownership.Token, state **S, expected ownership.Token) (ownership.Token, error) {
	if s.idleOwnership == nil {
		return ownership.Token{}, playercmd.ErrDisabled
	}
	release, ok := s.gate.TryAcquire()
	if !ok {
		return ownership.Token{}, actor.ErrBusy
	}
	if !s.idleActivationIsAllowed() {
		release()
		return ownership.Token{}, playercmd.ErrUnavailable
	}
	token, err := s.idleOwnership.TryAcquireIdle(ctx, key)
	defer release()
	if err != nil {
		var occupied *ownership.OccupiedError
		if errors.As(err, &occupied) {
			// 已知占用必须原样交给路由刷新；只有内部恢复携带匹配预期代次时才可继续。
			token = occupied.Token
			if expected.Epoch > 0 {
				if token != expected || token.NodeID != s.nodeID {
					return token, err
				}
			} else if *owner == (ownership.Token{}) || *owner == token || token.NodeID != s.nodeID {
				return token, err
			}
		} else {
			if token.Epoch > 0 {
				s.rememberUncertain(rec, token)
			}
			return token, err
		}
	}
	// 成功取得的新本地代次在校验和缓存换代完成前仍归此 actor 清理；早退或 Flush/Evict 失败都不能遗失它。
	if err == nil && token.NodeID == s.nodeID && token.Epoch > 0 && token != *owner {
		s.rememberUncertain(rec, token)
	}
	if token.NodeID != s.nodeID || token.Epoch <= 0 {
		return token, playercmd.ErrStaleOwner
	}
	if expected.Epoch > 0 && token != expected {
		return token, playercmd.ErrStaleOwner
	}
	if *owner != token {
		if *owner != (ownership.Token{}) {
			if token.Epoch <= owner.Epoch {
				return token, playercmd.ErrStaleOwner
			}
			if err := s.replaceLostEpoch(ctx, key, rec, owner, state, token); err != nil {
				return token, err
			}
		} else {
			*owner = token
			s.lifecycleMu.Lock()
			rec.owner, rec.uncertain = token, nil
			s.lifecycleMu.Unlock()
		}
	}
	s.lifecycleMu.Lock()
	rec.lastInternal = time.Now()
	s.lifecycleMu.Unlock()
	return token, nil
}

// idleActivationIsAllowed 在获取任何新离线归属前检查服务级准入；已绑定 owner 的正常命令不调用它。
func (s *Service[S]) idleActivationIsAllowed() bool {
	return s.idleActivationAllowed == nil || s.idleActivationAllowed()
}

// replaceLostEpoch 只在权威 acquirer 已返回新本地代次后调用；旧缓存必须先按旧 token 确认失效并逐出。
func (s *Service[S]) replaceLostEpoch(ctx context.Context, key Key, rec *lifecycleRecord, owner *ownership.Token, state **S, current ownership.Token) error {
	err := s.writeStore.Flush(ctx, key, *owner)
	if err != nil && !errors.Is(err, ownership.ErrLost) {
		return err
	}
	if evictErr := s.writeStore.Evict(key, *owner); evictErr != nil && !errors.Is(evictErr, ownership.ErrLost) {
		return evictErr
	}
	s.lifecycleMu.Lock()
	if rec.session != nil {
		rec.session.Close()
	}
	rec.session = nil
	rec.owner, rec.uncertain, rec.retained = current, nil, false
	s.lifecycleMu.Unlock()
	*state = newState(s.newState, key)
	*owner = current
	return nil
}
