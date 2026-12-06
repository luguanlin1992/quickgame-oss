package player

import (
	"context"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"runtime"
	"testing"
	"time"
)

type policyStore struct {
	effectsStore
	policy persistence.Durability
	calls  int
}

func (s *policyStore) ExecuteWithPolicy(ctx context.Context, key persistence.Key, op persistence.Operation, policy persistence.Durability, run func(*score) ([]byte, error)) ([]byte, error) {
	s.policy = policy
	s.calls++
	return s.Execute(ctx, key, op, run)
}
func (*policyStore) Flush(context.Context, persistence.Key, ownership.Token) error { return nil }
func (*policyStore) Evict(persistence.Key, ownership.Token) error                  { return nil }
func TestWritePolicyDefaultDurable(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		store := new(policyStore)
		s, a := setup(t, func(o *Options[score]) {
			o.Store = store
			o.MaxFrameBytes = 1024
			if deferred {
				o.WritePolicy = func(uint32) persistence.Durability { return persistence.Deferred }
			}
			o.Router = new(dispatch.Router[score])
			dispatch.RegisterWrite(o.Router, testCommand, func(context.Context, *score, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
				return wrapperspb.Int64(1), nil
			}, func(*wrapperspb.Int64Value) string { return "policy" })
		})
		if res := call(s, authenticate(t, s, a, 1)); res.Code != 0 {
			t.Fatal(res)
		}
		want := persistence.Durable
		if deferred {
			want = persistence.Deferred
		}
		if store.calls != 1 || store.policy != want {
			t.Fatalf("calls=%d policy=%d", store.calls, store.policy)
		}
	}
}
func TestDeferredRequiresWritebackStore(t *testing.T) {
	store := new(effectsStore)
	s, a := setup(t, func(o *Options[score]) {
		o.Store = store
		o.MaxFrameBytes = 1024
		o.WritePolicy = func(uint32) persistence.Durability { return persistence.Deferred }
		o.Router = new(dispatch.Router[score])
		dispatch.RegisterWrite(o.Router, testCommand, func(context.Context, *score, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
			t.Error("handler ran without writeback support")
			return wrapperspb.Int64(1), nil
		}, func(*wrapperspb.Int64Value) string { return "policy" })
	})
	if res := call(s, authenticate(t, s, a, 1)); res.Code == 0 {
		t.Fatal("deferred silently accepted")
	}
}

type maintenanceStore struct {
	policyStore
	flushes []Key
	fail    bool
}

func (s *maintenanceStore) Flush(_ context.Context, k Key, _ ownership.Token) error {
	s.flushes = append(s.flushes, k)
	if s.fail {
		return persistence.ErrUnavailable
	}
	return nil
}
func TestFlushIntervalAndRoundRobin(t *testing.T) {
	store := new(maintenanceStore)
	s, a := setup(t, func(o *Options[score]) {
		o.Store = store
		o.MaxFrameBytes = 1024
		o.Writeback = &WritebackOptions{BatchSize: 1}
	})
	authenticate(t, s, a, 1)
	authenticate(t, s, a, 2)
	now := time.Now()
	if err := s.FlushDue(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if len(store.flushes) != 0 {
		t.Fatal("flushed before one minute")
	}
	store.fail = true
	if err := s.FlushDue(context.Background(), now.Add(time.Minute)); err == nil {
		t.Fatal("missing failure")
	}
	store.fail = false
	if err := s.FlushDue(context.Background(), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(store.flushes) != 2 || store.flushes[0] == store.flushes[1] {
		t.Fatal(store.flushes)
	}
}
func TestRetireFlushFailureRetainsPlayer(t *testing.T) {
	store := &maintenanceStore{fail: true}
	s, a := setup(t, func(o *Options[score]) {
		o.Store = store
		o.MaxFrameBytes = 1024
		o.Writeback = &WritebackOptions{}
		o.Lifecycle.IdleTimeout = time.Second
	})
	sess := authenticate(t, s, a, 1)
	sess.Close()
	if err := s.Sweep(context.Background(), time.Now().Add(time.Minute)); err == nil {
		t.Fatal("expected save error")
	}
	if s.Stats().Keys != 1 {
		t.Fatal("lost dirty player")
	}
	store.fail = false
	if err := s.Sweep(context.Background(), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if s.Stats().Keys != 0 {
		t.Fatal("not reclaimed")
	}
}

// 通过真实 runtime 验证维护任务占据同一玩家队列，其他玩家仍可执行。
type blockingMaintenance struct {
	policyStore
	entered, release chan struct{}
}

func (s *blockingMaintenance) Flush(ctx context.Context, key Key, _ ownership.Token) error {
	if key.PlayerID == 1 {
		close(s.entered)
		select {
		case <-s.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
func TestFlushSerializedWithCommands(t *testing.T) {
	store := &blockingMaintenance{entered: make(chan struct{}), release: make(chan struct{})}
	s, a := setup(t, func(o *Options[score]) {
		o.Store = store
		o.MaxFrameBytes = 1024
		o.Writeback = &WritebackOptions{BatchSize: 1, Timeout: time.Second}
	})
	first := authenticate(t, s, a, 1)
	second := authenticate(t, s, a, 2)
	done := make(chan error, 1)
	go func() { done <- s.FlushDue(context.Background(), time.Now().Add(time.Minute)) }()
	select {
	case <-store.entered:
	case <-time.After(time.Second):
		t.Fatal("flush not started")
	}
	if res := call(s, second); res.Code != 0 {
		t.Fatal("other player blocked", res)
	}
	commandDone := make(chan uint32, 1)
	go func() { commandDone <- call(s, first).Code }()
	deadline := time.Now().Add(time.Second)
	for s.Stats().Queued == 0 && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	if s.Stats().Queued == 0 {
		t.Fatal("same player did not queue")
	}
	select {
	case <-commandDone:
		t.Fatal("command bypassed flush")
	default:
	}
	close(store.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if code := <-commandDone; code != 0 {
		t.Fatal(code)
	}
}
func TestPoisonedPlayerFlushesPublishedState(t *testing.T) {
	store := new(maintenanceStore)
	s, a := setup(t, func(o *Options[score]) {
		o.Store = store
		o.MaxFrameBytes = 1024
		o.Writeback = &WritebackOptions{}
		o.Router = new(dispatch.Router[score])
		dispatch.Register(o.Router, testCommand, func(context.Context, *score, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
			panic("isolated")
		})
	})
	if res := call(s, authenticate(t, s, a, 1)); res.Code == 0 {
		t.Fatal("panic succeeded")
	}
	if err := s.FlushDue(context.Background(), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(store.flushes) != 1 {
		t.Fatal("quarantined player not saved")
	}
}

// 可选的维护参数遗漏时，也必须为有缓存的存储建立默认保存／回收流程。
func TestWritebackAutomaticallyEnablesMaintenance(t *testing.T) {
	store := new(maintenanceStore)
	s, a := setup(t, func(o *Options[score]) { o.Store = store; o.MaxFrameBytes = 1024 })
	if s.FlushInterval() != time.Minute {
		t.Fatal("managed store has no default maintenance")
	}
	sess := authenticate(t, s, a, 1)
	sess.Close()
	if err := s.Sweep(context.Background(), time.Now().Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(store.flushes) != 1 {
		t.Fatal("cache not flushed on retire")
	}
}

type epochMaintenance struct {
	policyStore
	cached  ownership.Token
	evicted int
}

func (s *epochMaintenance) Flush(_ context.Context, _ Key, token ownership.Token) error {
	if s.cached.Epoch != 0 && s.cached != token {
		return ownership.ErrLost
	}
	return nil
}
func (s *epochMaintenance) Evict(_ Key, token ownership.Token) error {
	if s.cached.Epoch != 0 && s.cached != token {
		return ownership.ErrLost
	}
	s.cached = ownership.Token{}
	s.evicted++
	return nil
}
func TestReloginEvictsPreviousEpochBeforeIdle(t *testing.T) {
	store := new(epochMaintenance)
	s, a := setup(t, func(o *Options[score]) {
		o.Store = store
		o.MaxFrameBytes = 1024
		o.Writeback = &WritebackOptions{}
		o.Ownership = &pushOwner{}
	})
	authenticate(t, s, a, 1)
	s.lifecycleMu.Lock()
	store.cached = s.records[Key{RealmID: 1, PlayerID: 1}].owner
	s.lifecycleMu.Unlock()
	latest := authenticate(t, s, a, 1)
	latest.Close()
	if err := s.Sweep(context.Background(), time.Now().Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if store.cached.Epoch != 0 {
		t.Fatalf("retired actor leaked old cache: %+v", store.cached)
	}
}
