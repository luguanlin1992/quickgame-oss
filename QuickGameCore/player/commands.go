package player

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"time"
)

// ExecuteInternal 在目标玩家原有 actor 中执行一条内部命令；Deferred 工作副本发布成功后才返回 nil。
// 归属缺失时只尝试一次受控离线恢复，并始终要求实际 token 与投递预期 owner 完全相同。
func (s *Service[S]) ExecuteInternal(ctx context.Context, delivery playercmd.Delivery) error {
	if ctx == nil || s.internal == nil || delivery.Message.Target.RealmID == 0 || delivery.Message.Target.PlayerID == 0 || delivery.Owner.NodeID == "" || delivery.Owner.Epoch <= 0 {
		return playercmd.ErrInvalid
	}
	if delivery.Owner.NodeID != s.nodeID {
		return playercmd.ErrStaleOwner
	}
	key := delivery.Message.Target
	ctx = withoutRequestIdentity(ctx)
	delivery.Message.Body = append([]byte(nil), delivery.Message.Body...)
	_, err := s.runtime.CallExisting(ctx, key, command{internal: true, delivery: delivery}, len(delivery.Message.Body)+64)
	if err == nil || !errors.Is(err, actor.ErrNotFound) {
		return s.classifyInternalError(err)
	}
	// 仅内部投递可以从权威存储确认/取得归属后创建 actor；Retiring、容量和 Drain 均不走此恢复路径。
	token, activateErr := s.activateForDelivery(ctx, key, delivery.Owner)
	if activateErr != nil {
		return s.classifyInternalError(activateErr)
	}
	if token != delivery.Owner {
		return playercmd.ErrStaleOwner
	}
	_, err = s.runtime.CallExisting(ctx, key, command{internal: true, delivery: delivery}, len(delivery.Message.Body)+64)
	return s.classifyInternalError(err)
}

func (s *Service[S]) activateForDelivery(ctx context.Context, key Key, expected ownership.Token) (ownership.Token, error) {
	res, err := s.runtime.Call(ctx, key, command{activate: true, activationOwner: expected}, 32)
	return res.owner, err
}

func (s *Service[S]) executeInternalActor(ctx context.Context, key Key, state **S, rec *lifecycleRecord, owner *ownership.Token, delivery playercmd.Delivery) (result, error) {
	ctx = withoutRequestIdentity(ctx)
	message := delivery.Message
	if message.Target != key || delivery.Owner.NodeID != s.nodeID || delivery.Owner.Epoch <= 0 {
		return result{}, playercmd.ErrStaleOwner
	}
	release, ok := s.gate.TryAcquire()
	if !ok {
		return result{}, actor.ErrBusy
	}
	defer release()
	if *owner != delivery.Owner {
		if err := s.reconcileInternalEpoch(ctx, key, rec, owner, delivery.Owner, state); err != nil {
			return result{}, err
		}
	}
	// 持久化内部操作在任何业务逻辑前校验并续租 token；不创建登录会话或客户端 generation。
	if err := s.owners.Touch(ctx, key, *owner); err != nil {
		if errors.Is(err, ownership.ErrLost) {
			return result{}, playercmd.ErrStaleOwner
		}
		return result{}, err
	}
	commandContext := CommandContext{Context: ctx}
	if s.prepareContext != nil {
		prepared, err := s.prepareContext(ctx, key)
		if err != nil {
			return result{}, err
		}
		if prepared.Context == nil {
			return result{}, playercmd.ErrInvalid
		}
		commandContext = prepared
	}
	// 来源是已认证内部边界提供的身份，目标和来源均在业务快照钩子后注入，钩子不能覆盖可信值。
	commandCtx := notification.WithPlayer(commandContext.Context, key)
	commandCtx = playercmd.WithSource(commandCtx, message.Source)
	prepared, err := s.internal.Prepare(message)
	if err != nil {
		switch {
		case errors.Is(err, playercmd.ErrInvalid), errors.Is(err, dispatch.ErrBadRequest):
			return result{}, playercmd.ErrInvalid
		case errors.Is(err, dispatch.ErrUnknownCommand):
			return result{}, playercmd.ErrNotFound
		default:
			return result{}, playercmd.ErrInvalid
		}
	}
	if s.writeStore == nil {
		return result{}, persistence.ErrWritebackUnsupported
	}
	op := persistence.Operation{Owner: *owner, Command: message.Command, ID: prepared.OperationID, Digest: prepared.Digest, MaxResponseBytes: int(s.maxFrameBytes) - 64, ConfigVersion: commandContext.ConfigVersion}
	if op.MaxResponseBytes < 0 {
		return result{}, persistence.ErrResponseTooLarge
	}
	_, err = s.writeStore.ExecuteWithPolicy(commandCtx, key, op, persistence.Deferred, func(working *S) ([]byte, error) {
		if _, err := prepared.Run(commandCtx, working); err != nil {
			// 只有 handler 显式标记的业务拒绝才能永久归档；未知错误可能来自暂时性依赖故障。
			return nil, err
		}
		return []byte{}, nil
	})
	if err != nil {
		if errors.Is(err, playercmd.ErrBusinessRejected) {
			return result{}, playercmd.ErrBusinessRejected
		}
		return result{}, err
	}
	s.lifecycleMu.Lock()
	rec.lastInternal = time.Now()
	s.lifecycleMu.Unlock()
	return result{}, nil
}

// reconcileInternalEpoch 仅在权威存储确认当前代次已失效后逐出旧缓存，并让同一 actor 丢弃旧状态。
// 有效旧 owner、未知获取结果或任何保存错误都会阻止新代业务执行。
func (s *Service[S]) reconcileInternalEpoch(ctx context.Context, key Key, rec *lifecycleRecord, owner *ownership.Token, expected ownership.Token, state **S) error {
	if s.idleOwnership == nil || s.writeStore == nil {
		return playercmd.ErrStaleOwner
	}
	if !s.idleActivationIsAllowed() {
		return playercmd.ErrUnavailable
	}
	current, err := s.idleOwnership.TryAcquireIdle(ctx, key)
	if err != nil {
		var occupied *ownership.OccupiedError
		if errors.As(err, &occupied) {
			// OccupiedError 给出了确定的当前归属，不得将其误记为本节点的未知候选。
			if occupied.Token != expected {
				return playercmd.ErrStaleOwner
			}
			current = occupied.Token
		} else {
			if current.Epoch > 0 {
				s.rememberUncertain(rec, current)
			}
			if errors.Is(err, ownership.ErrPlayerNotFound) {
				return playercmd.ErrNotFound
			}
			if current.Epoch > 0 {
				return playercmd.ErrResultUnknown
			}
			return playercmd.ErrStaleOwner
		}
	}
	// 成功取得的本地新 token 在检查预期代次或 Flush/Evict 失败前必须可由 Sweep 条件清理。
	if err == nil && current.NodeID == s.nodeID && current.Epoch > 0 && current != *owner {
		s.rememberUncertain(rec, current)
	}
	if current != expected || current.NodeID != s.nodeID {
		return playercmd.ErrStaleOwner
	}
	if current.Epoch <= owner.Epoch {
		// 归属代次单调递增；权威观察到的较早 epoch 不能复活本地较新缓存。
		return playercmd.ErrStaleOwner
	}
	return s.replaceLostEpoch(ctx, key, rec, owner, state, current)
}

func (s *Service[S]) classifyInternalError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, actor.ErrNotFound):
		// 本地 actor 不存在不能证明数据库玩家不存在；路由/恢复层应临时重试。
		return playercmd.ErrUnavailable
	case errors.Is(err, actor.ErrRetiring), errors.Is(err, actor.ErrBusy), errors.Is(err, actor.ErrCapacity):
		return playercmd.ErrBusy
	case errors.Is(err, actor.ErrDraining):
		return playercmd.ErrDraining
	case errors.Is(err, actor.ErrResultUnknown):
		return playercmd.ErrResultUnknown
	case errors.Is(err, ownership.ErrPlayerNotFound):
		return playercmd.ErrNotFound
	case errors.Is(err, ownership.ErrOccupied):
		return playercmd.ErrStaleOwner
	case errors.Is(err, dispatch.ErrUnknownCommand):
		return playercmd.ErrNotFound
	case errors.Is(err, dispatch.ErrBadRequest):
		return playercmd.ErrInvalid
	case errors.Is(err, playercmd.ErrStaleOwner), errors.Is(err, playercmd.ErrBusinessRejected), errors.Is(err, playercmd.ErrConflict), errors.Is(err, playercmd.ErrInvalid):
		return err
	case errors.Is(err, persistence.ErrConflict):
		return playercmd.ErrConflict
	case errors.Is(err, ownership.ErrLost):
		return playercmd.ErrStaleOwner
	case errors.Is(err, persistence.ErrUnavailable), errors.Is(err, persistence.ErrResultUnknown), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		return err
	}
}
