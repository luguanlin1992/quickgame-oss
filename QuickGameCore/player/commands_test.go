package player

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"io"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const internalTestCommand = playercmd.InternalCommandMin + 17

type commandStore struct {
	mu                sync.Mutex
	state             map[Key]score
	flushes           int
	flushErr          error
	evictions         int
	evictErr          error
	flushEntered      chan struct{}
	flushRelease      chan struct{}
	flushOnce         sync.Once
	active, maxActive int
}

func newCommandStore() *commandStore { return &commandStore{state: make(map[Key]score)} }
func (s *commandStore) Execute(ctx context.Context, key Key, op persistence.Operation, run func(*score) ([]byte, error)) ([]byte, error) {
	return s.ExecuteWithPolicy(ctx, key, op, persistence.Durable, run)
}
func (s *commandStore) ExecuteWithPolicy(_ context.Context, key Key, _ persistence.Operation, _ persistence.Durability, run func(*score) ([]byte, error)) ([]byte, error) {
	s.mu.Lock()
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	working := s.state[key]
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.active--; s.mu.Unlock() }()
	body, err := run(&working)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.state[key] = working
	s.mu.Unlock()
	return body, nil
}
func (s *commandStore) Flush(ctx context.Context, _ Key, _ ownership.Token) error {
	s.mu.Lock()
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	s.flushes++
	err := s.flushErr
	entered, release := s.flushEntered, s.flushRelease
	s.active--
	s.mu.Unlock()
	if entered != nil {
		s.flushOnce.Do(func() { close(entered) })
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}
func (s *commandStore) Evict(Key, ownership.Token) error {
	s.mu.Lock()
	s.evictions++
	err := s.evictErr
	s.mu.Unlock()
	return err
}

type idleProbe struct {
	mu    sync.Mutex
	token ownership.Token
	err   error
	calls int
}

func (p *idleProbe) TryAcquireIdle(context.Context, ownership.Key) (ownership.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	return p.token, p.err
}

type ownerProbe struct {
	mu       sync.Mutex
	token    ownership.Token
	try      *idleProbe
	releases int
	released []ownership.Token
}

func (p *ownerProbe) Claim(context.Context, Key) (ownership.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.token.Epoch++
	p.token.NodeID = "local"
	return p.token, nil
}
func (p *ownerProbe) Touch(context.Context, Key, ownership.Token) error { return nil }
func (p *ownerProbe) Guard(_ context.Context, _ Key, _ ownership.Token, fn func() ([]byte, error)) ([]byte, error) {
	return fn()
}
func (p *ownerProbe) ReleasePlayer(_ context.Context, _ Key, token ownership.Token) error {
	p.mu.Lock()
	p.releases++
	p.released = append(p.released, token)
	p.mu.Unlock()
	return nil
}
func (p *ownerProbe) TryAcquireIdle(ctx context.Context, k ownership.Key) (ownership.Token, error) {
	return p.try.TryAcquireIdle(ctx, k)
}

func internalSetup(t *testing.T, owner ownership.Coordinator, idle ownership.IdleAcquirer, store *commandStore, extra func(*score, *wrapperspb.Int64Value) error) (*Service[score], *playercmd.Registry[score]) {
	return internalSetupWithActivation(t, owner, idle, store, extra, nil)
}

func internalSetupWithActivation(t *testing.T, owner ownership.Coordinator, idle ownership.IdleAcquirer, store *commandStore, extra func(*score, *wrapperspb.Int64Value) error, allowed func() bool) (*Service[score], *playercmd.Registry[score]) {
	t.Helper()
	if store == nil {
		store = newCommandStore()
	}
	if owner == nil {
		probe := &idleProbe{token: ownership.Token{NodeID: "local", Epoch: 1}, err: &ownership.OccupiedError{Token: ownership.Token{NodeID: "local", Epoch: 1}}}
		owner = &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
		if idle == nil {
			idle = probe
		}
	}
	r := new(dispatch.Router[score])
	if err := dispatch.RegisterWrite(r, testCommand, func(_ context.Context, state *score, req *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
		state.Value += req.Value
		return wrapperspb.Int64(state.Value), nil
	}, func(*wrapperspb.Int64Value) string { return "client-op" }); err != nil {
		t.Fatal(err)
	}
	registry := playercmd.NewRegistry[score](1024)
	if err := playercmd.Register(registry, internalTestCommand, new(wrapperspb.Int64Value), func(_ context.Context, state *score, req *wrapperspb.Int64Value) error {
		state.Value += req.Value
		if extra != nil {
			return extra(state, req)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options[score]{Authenticator: signer, Router: r, NewState: func(Key) *score { return new(score) }, Store: store, MaxFrameBytes: 4096, WritePolicy: func(uint32) persistence.Durability { return persistence.Deferred }, Ownership: owner, IdleOwnership: idle, NodeID: "local", Internal: registry, IdleActivationAllowed: allowed, Runtime: actor.Options{MailboxSize: 8, MailboxBytes: 4096, MaxKeys: 8}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Drain(context.Background()) })
	return s, registry
}

func TestInternalSerializesWithClientAndFlush(t *testing.T) {
	var running, max atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	store := newCommandStore()
	s, _ := internalSetup(t, nil, nil, store, func(state *score, req *wrapperspb.Int64Value) error {
		current := running.Add(1)
		for {
			old := max.Load()
			if current <= old || max.CompareAndSwap(old, current) {
				break
			}
		}
		close(started)
		<-release
		running.Add(-1)
		return nil
	})
	key := Key{RealmID: 1, PlayerID: 41}
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	sess := authenticate(t, s, signer, key.PlayerID)
	msg := validInternalMessage(key)
	done := make(chan error, 1)
	go func() {
		done <- s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: msg, Owner: ownership.Token{NodeID: "local", Epoch: 1}})
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("internal command did not start")
	}
	// 在同一 actor 里排队真实客户端写入及写回，二者只能等内部 handler 退出。
	clientDone := make(chan uint32, 1)
	go func() { clientDone <- call(s, sess).Code }()
	flushDone := make(chan error, 1)
	go func() { flushDone <- s.FlushDue(context.Background(), time.Now().Add(time.Hour)) }()
	deadline := time.Now().Add(time.Second)
	for s.Stats().Queued < 2 && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	if s.Stats().Queued < 2 {
		t.Fatal("client and flush were not queued behind internal work")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if code := <-clientDone; code != 0 {
		t.Fatalf("client request failed: %d", code)
	}
	if err := <-flushDone; err != nil {
		t.Fatal(err)
	}
	if max.Load() != 1 || store.maxActive != 1 {
		t.Fatalf("parallel execution: handlers=%d store=%d", max.Load(), store.maxActive)
	}
}

func TestOfflineActivateAndExecute(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 42}
	token := ownership.Token{NodeID: "local", Epoch: 8}
	idle := &idleProbe{token: token}
	s, _ := internalSetup(t, nil, idle, newCommandStore(), nil)
	got, err := s.ActivateIdle(context.Background(), key)
	if err != nil || got != token {
		t.Fatalf("activate token=%+v err=%v", got, err)
	}
	if err = s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: token}); err != nil {
		t.Fatal(err)
	}
	if s.Stats().Keys != 1 {
		t.Fatal("offline actor was not retained")
	}
}

func TestDisconnectedDirtyStateReused(t *testing.T) {
	store := newCommandStore()
	probe := &idleProbe{token: ownership.Token{NodeID: "local", Epoch: 1}, err: &ownership.OccupiedError{Token: ownership.Token{NodeID: "local", Epoch: 1}}}
	owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
	s, _ := internalSetup(t, owner, probe, store, nil)
	key := Key{RealmID: 1, PlayerID: 51}
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	sess := authenticate(t, s, signer, key.PlayerID)
	if res := call(s, sess); res.Code != 0 {
		t.Fatal(res)
	}
	sess.Close()
	// 断线仍保留同一 actor 与缓存，内部命令应追加到既有工作副本。
	msg := validInternalMessage(key)
	msg.Body, _ = proto.Marshal(wrapperspb.Int64(7))
	if err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: msg, Owner: ownership.Token{NodeID: "local", Epoch: 1}}); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	got := store.state[key].Value
	store.mu.Unlock()
	if got != 10 {
		t.Fatalf("offline execution lost dirty cache: got %d want 10", got)
	}
}

func TestInternalExistingOwnerWithoutActor(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 61}
	token := ownership.Token{NodeID: "local", Epoch: 4}
	probe := &idleProbe{token: token}
	s, _ := internalSetup(t, nil, probe, newCommandStore(), nil)
	if err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: token}); err != nil {
		t.Fatal(err)
	}
	if probe.calls != 1 || s.Stats().Keys != 1 {
		t.Fatalf("missing actor was not restored through ownership: calls=%d keys=%d", probe.calls, s.Stats().Keys)
	}
}

func TestInternalRetiring(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 62}
	token := ownership.Token{NodeID: "local", Epoch: 1}
	probe := &idleProbe{token: token}
	s, _ := internalSetup(t, nil, probe, newCommandStore(), nil)
	if _, err := s.ActivateIdle(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.runtime.Retire(context.Background(), key, func() bool { return true }, func(context.Context) error { close(entered); <-release; return nil })
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("retirement did not start")
	}
	err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: token})
	if !errors.Is(err, playercmd.ErrBusy) {
		t.Fatalf("retiring actor result: %v", err)
	}
	close(release)
	<-done
}

func TestInternalLoginEpochSwitch(t *testing.T) {
	store := newCommandStore()
	probe := &idleProbe{token: ownership.Token{NodeID: "local", Epoch: 1}, err: &ownership.OccupiedError{Token: ownership.Token{NodeID: "local", Epoch: 1}}}
	owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
	s, _ := internalSetup(t, owner, probe, store, nil)
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	first := authenticate(t, s, signer, 63)
	if res := call(s, first); res.Code != 0 {
		t.Fatal(res)
	}
	second := authenticate(t, s, signer, 63)
	if first == second || s.LifecycleStats().Online != 1 {
		t.Fatal("new login did not replace the session")
	}
	key := Key{RealmID: 1, PlayerID: 63}
	probe.mu.Lock()
	probe.token.Epoch = 2
	probe.err = &ownership.OccupiedError{Token: probe.token}
	probe.mu.Unlock()
	if err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: ownership.Token{NodeID: "local", Epoch: 1}}); !errors.Is(err, playercmd.ErrStaleOwner) {
		t.Fatalf("old epoch accepted: %v", err)
	}
	probe.mu.Lock()
	probe.token.Epoch = 2
	probe.err = &ownership.OccupiedError{Token: probe.token}
	probe.mu.Unlock()
	if err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: ownership.Token{NodeID: "local", Epoch: 2}}); err != nil {
		t.Fatal(err)
	}
}

func TestInternalUnknownActivation(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 64}
	probe := &idleProbe{token: ownership.Token{NodeID: "local", Epoch: 9}, err: persistence.ErrResultUnknown}
	s, _ := internalSetup(t, nil, probe, newCommandStore(), nil)
	if _, err := s.ActivateIdle(context.Background(), key); !errors.Is(err, persistence.ErrResultUnknown) {
		t.Fatalf("activation error=%v", err)
	}
	s.lifecycleMu.Lock()
	candidates := len(s.records[key].uncertain)
	s.lifecycleMu.Unlock()
	if candidates != 1 {
		t.Fatalf("unknown token was not retained for conditional cleanup: %d", candidates)
	}
	if s.Stats().InFlight != 0 {
		t.Fatal("unknown activation ran business work")
	}
}

func TestInternalIdleRetirement(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 65}
	token := ownership.Token{NodeID: "local", Epoch: 1}
	probe := &idleProbe{token: token}
	s, _ := internalSetup(t, nil, probe, newCommandStore(), nil)
	s.lifecycle.IdleTimeout = time.Minute
	if _, err := s.ActivateIdle(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	if err := s.Sweep(context.Background(), time.Now().Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if s.Stats().Keys != 1 {
		t.Fatal("recent activation was reclaimed early")
	}
	if err := s.Sweep(context.Background(), time.Now().Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if s.Stats().Keys != 0 {
		t.Fatal("idle offline actor was not reclaimed")
	}
}

func TestInternalAEqualsB(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 66}
	token := ownership.Token{NodeID: "local", Epoch: 1}
	probe := &idleProbe{token: token, err: &ownership.OccupiedError{Token: token}}
	s, _ := internalSetup(t, nil, probe, newCommandStore(), nil)
	msg := validInternalMessage(key)
	msg.Source = key
	if err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: msg, Owner: token}); err != nil {
		t.Fatal(err)
	}
}

func TestForeignOccupiedDoesNotBecomeCleanupCandidate(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 67}
	foreign := ownership.Token{NodeID: "other-node", Epoch: 12}
	probe := &idleProbe{token: foreign, err: &ownership.OccupiedError{Token: foreign}}
	owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
	s, _ := internalSetup(t, owner, probe, newCommandStore(), nil)
	got, err := s.ActivateIdle(context.Background(), key)
	if got != foreign || !errors.Is(err, ownership.ErrOccupied) {
		t.Fatalf("activation did not return current owner: token=%+v err=%v", got, err)
	}
	s.lifecycleMu.Lock()
	candidates := len(s.records[key].uncertain)
	s.lifecycleMu.Unlock()
	if candidates != 0 {
		t.Fatalf("known foreign owner recorded as uncertain: %d", candidates)
	}
	if err := s.Sweep(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	owner.mu.Lock()
	releases := owner.releases
	owner.mu.Unlock()
	if releases != 0 {
		t.Fatalf("foreign owner was conditionally released: %d", releases)
	}
}

func TestInternalExpectedOwnerMismatchTracksAcquiredTokenForSweep(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 76}
	acquired := ownership.Token{NodeID: "local", Epoch: 9}
	probe := &idleProbe{token: acquired}
	owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
	s, _ := internalSetup(t, owner, probe, newCommandStore(), nil)

	err := s.ExecuteInternal(context.Background(), playercmd.Delivery{
		Message: validInternalMessage(key),
		Owner:   ownership.Token{NodeID: "local", Epoch: 8},
	})
	if !errors.Is(err, playercmd.ErrStaleOwner) {
		t.Fatalf("stale delivery error=%v", err)
	}
	s.lifecycleMu.Lock()
	rec := s.records[key]
	ownerToken, candidates := rec.owner, append([]ownership.Token(nil), rec.uncertain...)
	s.lifecycleMu.Unlock()
	if ownerToken != (ownership.Token{}) || len(candidates) != 1 || candidates[0] != acquired {
		t.Fatalf("unbound acquired token not tracked: owner=%+v uncertain=%+v", ownerToken, candidates)
	}

	if err := s.Sweep(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	owner.mu.Lock()
	released := append([]ownership.Token(nil), owner.released...)
	owner.mu.Unlock()
	if len(released) != 1 || released[0] != acquired {
		t.Fatalf("sweep released tokens=%+v want only acquired token %+v", released, acquired)
	}
}

func TestReplacementCleanupFailureTracksAcquiredTokenUntilSweep(t *testing.T) {
	for _, failure := range []string{"flush", "evict"} {
		t.Run(failure, func(t *testing.T) {
			key := Key{RealmID: 1, PlayerID: 77}
			old := ownership.Token{NodeID: "local", Epoch: 1}
			next := ownership.Token{NodeID: "local", Epoch: 2}
			probe := &idleProbe{token: old}
			owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
			store := newCommandStore()
			s, _ := internalSetup(t, owner, probe, store, nil)
			if _, err := s.ActivateIdle(context.Background(), key); err != nil {
				t.Fatal(err)
			}
			store.mu.Lock()
			if failure == "flush" {
				store.flushErr = persistence.ErrUnavailable
			} else {
				store.evictErr = errors.New("temporary eviction failure")
			}
			store.mu.Unlock()
			probe.mu.Lock()
			probe.token = next
			probe.err = nil // nil 表示本次已成功取得本地新代。
			probe.mu.Unlock()
			if _, err := s.ActivateIdle(context.Background(), key); err == nil {
				t.Fatal("expected replacement cleanup failure")
			}
			s.lifecycleMu.Lock()
			candidates := append([]ownership.Token(nil), s.records[key].uncertain...)
			s.lifecycleMu.Unlock()
			if len(candidates) != 1 || candidates[0] != next {
				t.Fatalf("new acquired token not retained for cleanup: %+v", candidates)
			}

			store.mu.Lock()
			store.flushErr, store.evictErr = nil, nil
			store.mu.Unlock()
			if err := s.Sweep(context.Background(), time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			owner.mu.Lock()
			released := append([]ownership.Token(nil), owner.released...)
			owner.mu.Unlock()
			found := false
			for _, token := range released {
				if token == next {
					found = true
				}
			}
			if !found {
				t.Fatalf("sweep did not release acquired replacement token: %+v", released)
			}
		})
	}
}

func TestSuccessfulReplacementClearsAcquiredCleanupCandidate(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 78}
	old := ownership.Token{NodeID: "local", Epoch: 1}
	next := ownership.Token{NodeID: "local", Epoch: 2}
	probe := &idleProbe{token: old}
	owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
	store := newCommandStore()
	s, _ := internalSetup(t, owner, probe, store, nil)
	if _, err := s.ActivateIdle(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	store.flushErr = persistence.ErrUnavailable
	store.mu.Unlock()
	probe.mu.Lock()
	probe.token = next
	probe.err = nil
	probe.mu.Unlock()
	if _, err := s.ActivateIdle(context.Background(), key); !errors.Is(err, persistence.ErrUnavailable) {
		t.Fatalf("first replacement error=%v", err)
	}
	s.lifecycleMu.Lock()
	firstCandidates := append([]ownership.Token(nil), s.records[key].uncertain...)
	s.lifecycleMu.Unlock()
	if len(firstCandidates) != 1 || firstCandidates[0] != next {
		t.Fatalf("replacement token was not tracked before retry: %+v", firstCandidates)
	}
	store.mu.Lock()
	store.flushErr = nil
	store.mu.Unlock()
	probe.mu.Lock()
	probe.err = &ownership.OccupiedError{Token: next}
	probe.mu.Unlock()
	if got, err := s.ActivateIdle(context.Background(), key); err != nil || got != next {
		t.Fatalf("replacement retry token=%+v err=%v", got, err)
	}
	s.lifecycleMu.Lock()
	rec := s.records[key]
	ownerToken, candidates := rec.owner, append([]ownership.Token(nil), rec.uncertain...)
	s.lifecycleMu.Unlock()
	if ownerToken != next || len(candidates) != 0 {
		t.Fatalf("adopted token remains uncertain: owner=%+v uncertain=%+v", ownerToken, candidates)
	}
	if err := s.Sweep(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	owner.mu.Lock()
	released := append([]ownership.Token(nil), owner.released...)
	owner.mu.Unlock()
	count := 0
	for _, token := range released {
		if token == next {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("adopted token release count=%d want exactly once, all=%+v", count, released)
	}
}

func TestUnadoptedAcquisitionCandidatesRemainBounded(t *testing.T) {
	s := &Service[score]{}
	confirmed := ownership.Token{NodeID: "local", Epoch: 1}
	rec := &lifecycleRecord{owner: confirmed}
	for epoch := int64(2); epoch <= 7; epoch++ {
		s.rememberUncertain(rec, ownership.Token{NodeID: "local", Epoch: epoch})
	}
	if rec.owner != confirmed {
		t.Fatalf("remembering cleanup candidates replaced confirmed owner: %+v", rec.owner)
	}
	if len(rec.uncertain) != 2 || rec.uncertain[0].Epoch != 6 || rec.uncertain[1].Epoch != 7 {
		t.Fatalf("unadopted candidates are not bounded to latest predecessor and token: %+v", rec.uncertain)
	}
}

func TestInternalReconcileTracksSuccessfulAcquisitionBeforeOwnerValidation(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 82}
	old := ownership.Token{NodeID: "local", Epoch: 1}
	acquired := ownership.Token{NodeID: "local", Epoch: 2}
	probe := &idleProbe{token: old}
	owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
	s, _ := internalSetup(t, owner, probe, newCommandStore(), nil)
	if _, err := s.ActivateIdle(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	probe.mu.Lock()
	probe.token = acquired
	probe.mu.Unlock()
	expected := ownership.Token{NodeID: "local", Epoch: 3}
	if err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: expected}); !errors.Is(err, playercmd.ErrStaleOwner) {
		t.Fatalf("mismatched expected owner error=%v", err)
	}
	s.lifecycleMu.Lock()
	candidates := append([]ownership.Token(nil), s.records[key].uncertain...)
	s.lifecycleMu.Unlock()
	if len(candidates) != 1 || candidates[0] != acquired {
		t.Fatalf("reconcile dropped successful acquisition candidate: %+v", candidates)
	}
	if err := s.Sweep(context.Background(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	owner.mu.Lock()
	released := append([]ownership.Token(nil), owner.released...)
	owner.mu.Unlock()
	if !containsOwnershipToken(released, acquired) {
		t.Fatalf("sweep did not release reconciled acquired token: %+v", released)
	}
}

func TestInternalReconcileCleanupFailureRetainsAcquiredToken(t *testing.T) {
	for _, failure := range []string{"flush", "evict"} {
		t.Run(failure, func(t *testing.T) {
			key := Key{RealmID: 1, PlayerID: 83}
			old := ownership.Token{NodeID: "local", Epoch: 1}
			next := ownership.Token{NodeID: "local", Epoch: 2}
			probe := &idleProbe{token: old}
			owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
			store := newCommandStore()
			s, _ := internalSetup(t, owner, probe, store, nil)
			if _, err := s.ActivateIdle(context.Background(), key); err != nil {
				t.Fatal(err)
			}
			store.mu.Lock()
			if failure == "flush" {
				store.flushErr = persistence.ErrUnavailable
			} else {
				store.evictErr = errors.New("temporary eviction failure")
			}
			store.mu.Unlock()
			probe.mu.Lock()
			probe.token = next
			probe.mu.Unlock()
			if err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: next}); err == nil {
				t.Fatal("expected reconcile cleanup failure")
			}
			s.lifecycleMu.Lock()
			candidates := append([]ownership.Token(nil), s.records[key].uncertain...)
			s.lifecycleMu.Unlock()
			if len(candidates) != 1 || candidates[0] != next {
				t.Fatalf("reconcile cleanup failure lost new token: %+v", candidates)
			}
			store.mu.Lock()
			store.flushErr, store.evictErr = nil, nil
			store.mu.Unlock()
			if err := s.Sweep(context.Background(), time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			owner.mu.Lock()
			released := append([]ownership.Token(nil), owner.released...)
			owner.mu.Unlock()
			if !containsOwnershipToken(released, next) {
				t.Fatalf("sweep did not release retained reconciled token: %+v", released)
			}
		})
	}
}

func containsOwnershipToken(tokens []ownership.Token, want ownership.Token) bool {
	for _, token := range tokens {
		if token == want {
			return true
		}
	}
	return false
}

func TestIdleActivationGateBlocksThenAllowsOfflineAcquisition(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 79}
	var allowed atomic.Bool
	probe := &idleProbe{token: ownership.Token{NodeID: "local", Epoch: 1}}
	s, _ := internalSetupWithActivation(t, nil, probe, newCommandStore(), nil, allowed.Load)
	if _, err := s.ActivateIdle(context.Background(), key); !errors.Is(err, playercmd.ErrUnavailable) {
		t.Fatalf("disabled activation error=%v", err)
	}
	if probe.calls != 0 {
		t.Fatalf("disabled activation reached ownership store: calls=%d", probe.calls)
	}
	allowed.Store(true)
	if got, err := s.ActivateIdle(context.Background(), key); err != nil || got != probe.token {
		t.Fatalf("enabled activation token=%+v err=%v", got, err)
	}
}

func TestExecuteInternalGateBlocksOfflineRPCRecovery(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 80}
	var allowed atomic.Bool
	probe := &idleProbe{token: ownership.Token{NodeID: "local", Epoch: 4}}
	store := newCommandStore()
	s, _ := internalSetupWithActivation(t, nil, probe, store, nil, allowed.Load)
	delivery := playercmd.Delivery{Message: validInternalMessage(key), Owner: probe.token}
	if err := s.ExecuteInternal(context.Background(), delivery); !errors.Is(err, playercmd.ErrUnavailable) {
		t.Fatalf("disabled direct receiver recovery error=%v", err)
	}
	if probe.calls != 0 {
		t.Fatalf("disabled recovery reached ownership store: calls=%d", probe.calls)
	}
	store.mu.Lock()
	value := store.state[key].Value
	store.mu.Unlock()
	if value != 0 {
		t.Fatalf("disabled recovery executed business logic: value=%d", value)
	}

	allowed.Store(true)
	if err := s.ExecuteInternal(context.Background(), delivery); err != nil {
		t.Fatalf("enabled direct receiver recovery failed: %v", err)
	}
	store.mu.Lock()
	value = store.state[key].Value
	store.mu.Unlock()
	if value != 2 {
		t.Fatalf("enabled recovery state=%d want 2", value)
	}
}

func TestActivationGateBlocksEpochReconcileButKeepsActiveOwnerWork(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 81}
	old := ownership.Token{NodeID: "local", Epoch: 1}
	next := ownership.Token{NodeID: "local", Epoch: 2}
	var allowed atomic.Bool
	allowed.Store(true)
	probe := &idleProbe{token: old}
	store := newCommandStore()
	s, _ := internalSetupWithActivation(t, nil, probe, store, nil, allowed.Load)
	if got, err := s.ActivateIdle(context.Background(), key); err != nil || got != old {
		t.Fatalf("initial activation token=%+v err=%v", got, err)
	}
	probe.mu.Lock()
	probe.token = next
	probe.mu.Unlock()
	allowed.Store(false)
	if err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: next}); !errors.Is(err, playercmd.ErrUnavailable) {
		t.Fatalf("disabled epoch reconcile error=%v", err)
	}
	if probe.calls != 1 {
		t.Fatalf("disabled epoch reconcile reached ownership store: calls=%d", probe.calls)
	}
	if err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: old}); err != nil {
		t.Fatalf("active owner work was blocked by activation gate: %v", err)
	}
	store.mu.Lock()
	value := store.state[key].Value
	store.mu.Unlock()
	if value != 2 {
		t.Fatalf("active owner work state=%d want 2", value)
	}
}

func TestActivateIdleReplacesEpochWithoutDirtyCache(t *testing.T) {
	for _, cacheState := range []string{"unloaded", "clean"} {
		t.Run(cacheState, func(t *testing.T) {
			key := Key{RealmID: 1, PlayerID: 68}
			old := ownership.Token{NodeID: "local", Epoch: 1}
			next := ownership.Token{NodeID: "local", Epoch: 2}
			probe := &idleProbe{token: old}
			store := newCommandStore()
			if cacheState == "clean" {
				store.state[key] = score{Value: 5}
			}
			s, _ := internalSetup(t, nil, probe, store, nil)
			if got, err := s.ActivateIdle(context.Background(), key); err != nil || got != old {
				t.Fatalf("first activation token=%+v err=%v", got, err)
			}
			probe.mu.Lock()
			probe.token = next
			probe.err = &ownership.OccupiedError{Token: next}
			probe.mu.Unlock()
			got, err := s.ActivateIdle(context.Background(), key)
			if err != nil || got != next {
				t.Fatalf("replacement token=%+v err=%v", got, err)
			}
			store.mu.Lock()
			evictions := store.evictions
			store.mu.Unlock()
			if evictions != 1 {
				t.Fatalf("old cache evictions=%d", evictions)
			}
		})
	}
}

func TestActivateIdleFlushFailureKeepsOldEpoch(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 69}
	old := ownership.Token{NodeID: "local", Epoch: 1}
	next := ownership.Token{NodeID: "local", Epoch: 2}
	probe := &idleProbe{token: old}
	store := newCommandStore()
	s, _ := internalSetup(t, nil, probe, store, nil)
	if _, err := s.ActivateIdle(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	store.flushErr = persistence.ErrUnavailable
	probe.mu.Lock()
	probe.token = next
	probe.err = &ownership.OccupiedError{Token: next}
	probe.mu.Unlock()
	if got, err := s.ActivateIdle(context.Background(), key); got != next || !errors.Is(err, persistence.ErrUnavailable) {
		t.Fatalf("activation token=%+v err=%v", got, err)
	}
	s.lifecycleMu.Lock()
	owner := s.records[key].owner
	s.lifecycleMu.Unlock()
	store.mu.Lock()
	evictions := store.evictions
	store.mu.Unlock()
	if owner != old || evictions != 0 {
		t.Fatalf("failed flush changed generation: owner=%+v evictions=%d", owner, evictions)
	}
}

func TestActivateIdleEvictFailureKeepsOldEpoch(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 72}
	old := ownership.Token{NodeID: "local", Epoch: 1}
	next := ownership.Token{NodeID: "local", Epoch: 2}
	probe := &idleProbe{token: old}
	store := newCommandStore()
	s, _ := internalSetup(t, nil, probe, store, nil)
	if _, err := s.ActivateIdle(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	store.evictErr = errors.New("dirty cache remains")
	probe.mu.Lock()
	probe.token = next
	probe.err = &ownership.OccupiedError{Token: next}
	probe.mu.Unlock()
	if got, err := s.ActivateIdle(context.Background(), key); got != next || err == nil {
		t.Fatalf("activation token=%+v err=%v", got, err)
	}
	s.lifecycleMu.Lock()
	owner := s.records[key].owner
	s.lifecycleMu.Unlock()
	if owner != old {
		t.Fatalf("eviction failure replaced owner: %+v", owner)
	}
}

func TestExecuteInternalForeignOwnerIsStale(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 70}
	probe := &idleProbe{token: ownership.Token{NodeID: "local", Epoch: 1}, err: &ownership.OccupiedError{Token: ownership.Token{NodeID: "local", Epoch: 1}}}
	store := newCommandStore()
	s, _ := internalSetup(t, nil, probe, store, nil)
	err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: ownership.Token{NodeID: "other-node", Epoch: 3}})
	if !errors.Is(err, playercmd.ErrStaleOwner) {
		t.Fatalf("foreign owner classified as %v", err)
	}
	store.mu.Lock()
	flushes := store.flushes
	store.mu.Unlock()
	if s.Stats().Keys != 0 || probe.calls != 0 || flushes != 0 {
		t.Fatalf("foreign owner touched runtime/store: keys=%d acquisitions=%d flushes=%d", s.Stats().Keys, probe.calls, flushes)
	}
}

func TestReconcileForeignOccupiedDoesNotRecordCandidate(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 71}
	old := ownership.Token{NodeID: "local", Epoch: 1}
	expected := ownership.Token{NodeID: "local", Epoch: 2}
	foreign := ownership.Token{NodeID: "other-node", Epoch: 8}
	probe := &idleProbe{token: foreign, err: &ownership.OccupiedError{Token: foreign}}
	owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
	s, _ := internalSetup(t, owner, probe, newCommandStore(), nil)
	if _, err := s.ActivateIdle(context.Background(), key); err == nil {
		t.Fatal("expected foreign owner")
	}
	// 用正常内部激活获得本地旧代，再模拟投递到新代时权威存储报告其他 owner。
	probe.mu.Lock()
	probe.token = old
	probe.err = nil
	probe.mu.Unlock()
	if _, err := s.ActivateIdle(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	probe.mu.Lock()
	probe.token = foreign
	probe.err = &ownership.OccupiedError{Token: foreign}
	probe.mu.Unlock()
	err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: expected})
	if !errors.Is(err, playercmd.ErrStaleOwner) {
		t.Fatalf("reconcile error=%v", err)
	}
	s.lifecycleMu.Lock()
	candidates := len(s.records[key].uncertain)
	s.lifecycleMu.Unlock()
	if candidates != 0 {
		t.Fatalf("known foreign token recorded as candidate: %d", candidates)
	}
	owner.mu.Lock()
	releases := owner.releases
	owner.mu.Unlock()
	if releases != 0 {
		t.Fatalf("foreign token may be released: %d", releases)
	}
}

func TestOwnerSwitchInvalidatesQueuedSessionWhenInternalFails(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 73}
	old := ownership.Token{NodeID: "local", Epoch: 1}
	next := ownership.Token{NodeID: "local", Epoch: 2}
	probe := &idleProbe{token: old, err: &ownership.OccupiedError{Token: old}}
	owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
	store := newCommandStore()
	store.flushEntered, store.flushRelease = make(chan struct{}), make(chan struct{})
	s, _ := internalSetup(t, owner, probe, store, nil)
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	sess := authenticate(t, s, signer, key.PlayerID)
	probe.mu.Lock()
	probe.token = next
	probe.err = &ownership.OccupiedError{Token: next}
	probe.mu.Unlock()
	s.prepareContext = func(context.Context, Key) (CommandContext, error) {
		return CommandContext{}, errors.New("configuration snapshot failed")
	}
	internalDone := make(chan error, 1)
	go func() {
		internalDone <- s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: next})
	}()
	select {
	case <-store.flushEntered:
	case <-time.After(time.Second):
		t.Fatal("old epoch flush did not start")
	}
	clientDone := make(chan uint32, 1)
	go func() { clientDone <- call(s, sess).Code }()
	deadline := time.Now().Add(time.Second)
	for s.Stats().Queued == 0 && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	if s.Stats().Queued == 0 {
		t.Fatal("old client request was not queued before session closure")
	}
	close(store.flushRelease)
	if err := <-internalDone; err == nil {
		t.Fatal("expected internal command to fail after epoch replacement")
	}
	if code := <-clientDone; code != 3 {
		t.Fatalf("queued old-session request code=%d want SESSION_REPLACED", code)
	}
	store.mu.Lock()
	value := store.state[key].Value
	store.mu.Unlock()
	if value != 0 {
		t.Fatalf("queued old-session handler executed after owner switch: state=%d", value)
	}
}

func TestInternalHandlerInfrastructureErrorRemainsRetryable(t *testing.T) {
	transient := errors.New("temporary entity backend failure")
	s, _ := internalSetup(t, nil, nil, newCommandStore(), func(*score, *wrapperspb.Int64Value) error {
		return transient
	})
	key := Key{RealmID: 1, PlayerID: 74}
	err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: ownership.Token{NodeID: "local", Epoch: 1}})
	if !errors.Is(err, transient) {
		t.Fatalf("handler error=%v want original retryable error", err)
	}
	if errors.Is(err, playercmd.ErrBusinessRejected) {
		t.Fatalf("transient handler error became permanent rejection: %v", err)
	}
}

func TestInternalHandlerCanExplicitlyRejectBusiness(t *testing.T) {
	s, _ := internalSetup(t, nil, nil, newCommandStore(), func(*score, *wrapperspb.Int64Value) error {
		return errors.Join(playercmd.ErrBusinessRejected, errors.New("business limit reached"))
	})
	key := Key{RealmID: 1, PlayerID: 75}
	err := s.ExecuteInternal(context.Background(), playercmd.Delivery{Message: validInternalMessage(key), Owner: ownership.Token{NodeID: "local", Epoch: 1}})
	if !errors.Is(err, playercmd.ErrBusinessRejected) {
		t.Fatalf("explicit business rejection was lost: %v", err)
	}
}

func validInternalMessage(key Key) playercmd.Message {
	body, _ := proto.Marshal(wrapperspb.Int64(2))
	return playercmd.Message{Version: playercmd.Version, Source: Key{RealmID: 1, PlayerID: 999}, Target: key, Command: internalTestCommand, OperationID: "internal-op", CreatedAt: time.Now(), Body: body}
}
