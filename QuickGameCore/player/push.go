package player

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"sort"
)

// PushOptions 在启动前注入，Send 必须非阻塞且仅在成功入队时返回 nil。
// Guard 只能保护短入队回调；Directory 发布使用现有 Ownership.Guard。
type PushOptions struct {
	Registry  *notification.Registry
	Directory discovery.Directory // 可为 nil，允许仅本地投递测试或定制目录装配。
	Guard     ownership.DeliveryGuard
	NodeID    string
	Send      func(uint64, *fw.Envelope) error
	Healthy   func() bool // 本节点目录租约失效时拒绝推送。
}

// ResponseQueued 只有本次成功登录响应入队后才允许向该会话推送。
func (s *Service[S]) ResponseQueued(sess *session.Session, res *fw.Envelope) {
	if s.push == nil || res == nil || res.Command != 1 || res.Code != 0 {
		return
	}
	id, ok := sess.Identity()
	if !ok {
		return
	}
	enabled := sess.PushEnabled()
	s.lifecycleMu.Lock()
	defer s.lifecycleMu.Unlock()
	rec := s.records[Key{RealmID: id.RealmID, PlayerID: id.PlayerID}]
	if rec != nil && rec.session == sess && rec.generation == id.Generation {
		rec.pushReady = true
		rec.pushEnabled = enabled
	}
}

// ConnectionClosed 标记关闭事实；旧连接不触碰新记录，也不在网络读循环做目录 I/O。
func (s *Service[S]) ConnectionClosed(sess *session.Session) { sess.Close() }

// Accept 在数据库归属锁下重验当前会话并有界入队，不等待目标玩家 actor。
func (s *Service[S]) Accept(ctx context.Context, d notification.Delivery) error {
	if s.push == nil {
		return notification.ErrDisabled
	}
	if d.Owner.NodeID != s.push.NodeID || d.Owner.Epoch <= 0 {
		return notification.ErrStaleOwner
	}
	if err := s.push.Registry.Validate(d.Message); err != nil {
		return err
	}
	if !s.push.Healthy() {
		return notification.ErrUnavailable
	}
	release, ok := s.gate.TryAcquire()
	if !ok {
		return notification.ErrBackpressure
	}
	defer release()
	accepted, err := s.push.Guard.Admit(ctx, d.Key, d.Owner, func() error {
		s.lifecycleMu.Lock()
		defer s.lifecycleMu.Unlock()
		rec := s.records[d.Key]
		if rec == nil || rec.retiring || rec.poisoned || rec.session == nil {
			return notification.ErrOffline
		}
		if rec.owner != d.Owner {
			return notification.ErrStaleOwner
		}
		if _, closed := rec.session.ClosedAt(); closed {
			return notification.ErrOffline
		}
		if !rec.pushReady {
			return notification.ErrNotReady
		}
		if !rec.pushEnabled {
			return notification.ErrUnsupported
		}
		return s.push.Send(rec.session.ID(), &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_PUSH, Command: d.Message.Command, Body: d.Message.Body})
	})
	if accepted {
		if err != nil {
			s.log.Warn("通知已入队但归属保护清理失败", "error", err)
		}
		return nil
	}
	if errors.Is(err, ownership.ErrLost) {
		return notification.ErrStaleOwner
	}
	if err == nil {
		return notification.ErrResultUnknown
	}
	return err
}

// ReconcileRoutes 轮转扫描有限条记录；不在 lifecycleMu 下执行目录或数据库 I/O。
// 过期记录的键允许暂留到 lease 失效，目标端始终复核归属和会话。
func (s *Service[S]) ReconcileRoutes(ctx context.Context, limit int) error {
	if s.push == nil || s.push.Directory == nil || limit <= 0 {
		return nil
	}
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	if !s.push.Healthy() {
		return notification.ErrUnavailable
	}
	type candidate struct {
		serial uint64
		route  discovery.Route
		closed bool
	}
	s.lifecycleMu.Lock()
	list := make([]candidate, 0, len(s.records))
	for key, rec := range s.records {
		if rec.owner.Epoch > 0 && rec.session != nil {
			_, closed := rec.session.ClosedAt()
			list = append(list, candidate{rec.serial, discovery.Route{Key: key, Owner: rec.owner}, closed || rec.retiring || rec.poisoned || !rec.pushReady || !rec.pushEnabled})
		}
	}
	s.lifecycleMu.Unlock()
	sort.Slice(list, func(i, j int) bool { return list[i].serial < list[j].serial })
	start := sort.Search(len(list), func(i int) bool { return list[i].serial > s.routeCursor })
	var errs []error
	for n := 0; n < len(list) && n < limit; n++ {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		c := list[(start+n)%len(list)]
		s.routeCursor = c.serial
		if c.closed {
			if err := s.push.Directory.Remove(ctx, c.route); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		release, ok := s.gate.TryAcquire()
		if !ok {
			return notification.ErrBackpressure
		}
		_, err := s.owners.Guard(ctx, c.route.Key, c.route.Owner, func() ([]byte, error) { return nil, s.push.Directory.Publish(ctx, c.route) })
		release()
		if err != nil && !errors.Is(err, ownership.ErrLost) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
