package notification

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/protobuf/proto"
	"sync"
	"sync/atomic"
	"time"
)

// Options 是发送服务的不可变依赖，所有借用资源必须活到 Drain 完成。
type Options struct {
	Registry    *Registry
	Directory   discovery.Directory
	Locator     ownership.Locator
	Local       Receiver
	Forwarder   Forwarder
	NodeID      string
	Timeout     time.Duration
	MaxInFlight int
}

// Stats 记录入队而非客户端送达；在途数包括解析与网络调用。
type Stats struct {
	Attempts, Accepted, Offline, Backpressure, Unknown, RouteFailures uint64
	InFlight                                                          int64
}

// Service 并发安全，服务级预算立即拒绝超额发送，不创建后台消息队列。
type Service struct {
	opts                                                              Options
	mu                                                                sync.Mutex // 串行化接纳与排空，确保 Wait 前停止 Add。
	draining                                                          bool
	wg                                                                sync.WaitGroup
	done                                                              chan struct{}
	life                                                              context.Context
	cancel                                                            context.CancelFunc
	slots                                                             chan struct{}
	attempts, accepted, offline, backpressure, unknown, routeFailures atomic.Uint64
	inFlight                                                          atomic.Int64
}

// New 构造发送服务，不进行外部 I/O。
func New(o Options) (*Service, error) {
	if o.Registry == nil || o.Directory == nil || o.Locator == nil || o.Local == nil || o.Forwarder == nil || o.NodeID == "" || o.Timeout <= 0 || o.MaxInFlight <= 0 {
		return nil, errors.New("invalid notification options")
	}
	life, cancel := context.WithCancel(context.Background())
	o.Registry.Freeze()
	return &Service{opts: o, life: life, cancel: cancel, slots: make(chan struct{}, o.MaxInFlight), done: make(chan struct{})}, nil
}

// Send 同步复制 protobuf 后发送；只能由后台或事务外调用。
func (s *Service) Send(ctx context.Context, key ownership.Key, command uint32, p proto.Message) error {
	if inHandler(ctx) {
		return ErrInHandler
	}
	m, err := s.opts.Registry.Encode(command, p)
	if err != nil {
		return err
	}
	return s.SendEncoded(ctx, key, m)
}

// SendEncoded 校验并复制正文，调用方不得在本次调用期间修改输入。
func (s *Service) SendEncoded(ctx context.Context, key ownership.Key, m Message) (err error) {
	if inHandler(ctx) {
		return ErrInHandler
	}
	if key.RealmID == 0 || key.PlayerID == 0 {
		return ErrInvalidMessage
	}
	if err = s.opts.Registry.Validate(m); err != nil {
		return err
	}
	s.mu.Lock()
	if s.draining {
		s.mu.Unlock()
		return ErrDraining
	}
	select {
	case s.slots <- struct{}{}:
	default:
		s.mu.Unlock()
		s.backpressure.Add(1)
		return ErrBackpressure
	}
	s.wg.Add(1)
	s.mu.Unlock()
	s.inFlight.Add(1)
	s.attempts.Add(1)
	defer func() {
		s.inFlight.Add(-1)
		<-s.slots
		s.wg.Done()
		switch {
		case err == nil:
			s.accepted.Add(1)
		case errors.Is(err, ErrOffline):
			s.offline.Add(1)
		case errors.Is(err, ErrBackpressure):
			s.backpressure.Add(1)
		case errors.Is(err, ErrResultUnknown):
			s.unknown.Add(1)
		case errors.Is(err, ErrUnavailable):
			s.routeFailures.Add(1)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, s.opts.Timeout)
	defer cancel()
	stop := context.AfterFunc(s.life, cancel)
	defer stop()
	m.Body = append([]byte(nil), m.Body...)
	route, e := s.opts.Directory.Route(ctx, key)
	if errors.Is(e, discovery.ErrNotFound) {
		route, e = s.authority(ctx, key)
	}
	if e != nil {
		return normalizeLookup(e)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if ctx.Err() != nil {
			return ErrUnavailable
		}
		d := Delivery{Key: key, Owner: route.Owner, Message: m}
		if route.Owner.NodeID == s.opts.NodeID {
			err = s.opts.Local.Accept(ctx, d)
		} else {
			node, e := s.opts.Directory.Node(ctx, route.Owner.NodeID)
			if e != nil {
				return ErrUnavailable
			}
			err = s.opts.Forwarder.Forward(ctx, node, d)
		}
		if !errors.Is(err, ErrStaleOwner) || attempt == 1 {
			return err
		}
		route, e = s.authority(ctx, key)
		if e != nil {
			return normalizeLookup(e)
		}
	}
	return err
}
func (s *Service) authority(ctx context.Context, key ownership.Key) (discovery.Route, error) {
	token, err := s.opts.Locator.Lookup(ctx, key)
	return discovery.Route{Key: key, Owner: token}, err
}
func normalizeLookup(err error) error {
	if errors.Is(err, ownership.ErrLost) {
		return ErrOffline
	}
	return ErrUnavailable
}

// StopAdmission 拒绝新发送但不取消已经接纳的请求。
func (s *Service) StopAdmission() {
	s.mu.Lock()
	if !s.draining {
		s.draining = true
		go func() { s.wg.Wait(); close(s.done) }()
	}
	s.mu.Unlock()
}

// Drain 等待已接纳发送；超时取消它们，但资源所有者仍须等待后续 Drain 真正完成。
func (s *Service) Drain(ctx context.Context) error {
	s.StopAdmission()
	select {
	case <-s.done:
		s.cancel()
		return nil
	case <-ctx.Done():
		s.cancel()
		return ctx.Err()
	}
}

// Stats 返回并发统计快照，不暴露玩家身份和消息内容。
func (s *Service) Stats() Stats {
	return Stats{s.attempts.Load(), s.accepted.Load(), s.offline.Load(), s.backpressure.Load(), s.unknown.Load(), s.routeFailures.Load(), s.inFlight.Load()}
}
