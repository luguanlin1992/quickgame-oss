package player

import (
	"context"
	"errors"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"io"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type verifiedStore struct {
	mu    sync.Mutex
	state map[Key]score
	op    persistence.Operation
	err   error
}

func (s *verifiedStore) Execute(_ context.Context, key Key, op persistence.Operation, run func(*score) ([]byte, error)) ([]byte, error) {
	s.mu.Lock()
	s.op = op
	working := s.state[key]
	s.mu.Unlock()
	body, err := run(&working)
	if err != nil {
		return nil, err
	}
	if s.err != nil {
		return nil, s.err
	}
	return body, nil
}

type verifiedOwner struct{}

func (verifiedOwner) ReleasePlayer(context.Context, ownership.Key, ownership.Token) error { return nil }
func (verifiedOwner) Claim(context.Context, ownership.Key) (ownership.Token, error) {
	return ownership.Token{}, nil
}
func (verifiedOwner) Touch(context.Context, ownership.Key, ownership.Token) error { return nil }
func (verifiedOwner) Guard(context.Context, ownership.Key, ownership.Token, func() ([]byte, error)) ([]byte, error) {
	return nil, nil
}

type gatedAuthenticator struct {
	key     Key
	entered chan struct{}
	release chan struct{}
}

func (a gatedAuthenticator) Authenticate(context.Context, string) (Key, error) {
	close(a.entered)
	<-a.release
	return a.key, nil
}

func verifiedSetup(t *testing.T, change func(*Options[score])) *Service[score] {
	t.Helper()
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	router := new(dispatch.Router[score])
	if err := dispatch.Register(router, testCommand, func(_ context.Context, state *score, req *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
		state.Value += req.Value
		return wrapperspb.Int64(state.Value), nil
	}); err != nil {
		t.Fatal(err)
	}
	o := Options[score]{Authenticator: signer, Router: router, NewState: func(Key) *score { return new(score) }, Runtime: actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 8}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if change != nil {
		change(&o)
	}
	svc, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Drain(context.Background()) })
	return svc
}

func TestBindVerifiedEnsuresThenCompletesReadOnlyBeforeBinding(t *testing.T) {
	key := Key{RealmID: 4, PlayerID: 9}
	store := &verifiedStore{state: map[Key]score{key: {Value: 12}}}
	var order []string
	svc := verifiedSetup(t, func(o *Options[score]) {
		o.Store = store
		o.MaxFrameBytes = 4096
		o.PrepareContext = func(ctx context.Context, _ Key) (CommandContext, error) {
			return CommandContext{Context: ctx, ConfigVersion: "cfg-v7"}, nil
		}
		o.EnsurePlayer = func(_ context.Context, got Key) error {
			if got != key {
				t.Fatalf("ensure key = %+v", got)
			}
			order = append(order, "ensure")
			return nil
		}
	})
	sess := session.New(71)
	body, err := svc.BindVerified(context.Background(), sess, key, func(_ context.Context, state *score) ([]byte, error) {
		order = append(order, "complete")
		return []byte{byte(state.Value)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != 1 || body[0] != 12 {
		t.Fatalf("body = %v", body)
	}
	if got := strings.Join(order, ","); got != "ensure,complete" {
		t.Fatalf("order = %s", got)
	}
	id, ok := sess.Identity()
	if !ok || id.RealmID != key.RealmID || id.PlayerID != key.PlayerID {
		t.Fatalf("identity = %+v, bound=%t", id, ok)
	}
	store.mu.Lock()
	op := store.op
	store.mu.Unlock()
	if !op.ReadOnly || op.MaxResponseBytes != 4032 || op.ConfigVersion != "cfg-v7" {
		t.Fatalf("completion operation = %+v", op)
	}
}

func TestBindVerifiedFailureDoesNotReplaceCurrentSession(t *testing.T) {
	key := Key{RealmID: 1, PlayerID: 2}
	failure := errors.New("completion unavailable")
	store := &verifiedStore{state: map[Key]score{}, err: failure}
	var ensureCalls int
	svc := verifiedSetup(t, func(o *Options[score]) {
		o.Store = store
		o.MaxFrameBytes = 4096
		o.EnsurePlayer = func(context.Context, Key) error { ensureCalls++; return nil }
	})
	old := session.New(1)
	if _, err := svc.BindVerified(context.Background(), old, key, nil); err != nil {
		t.Fatal(err)
	}
	newer := session.New(2)
	body, err := svc.BindVerified(context.Background(), newer, key, func(context.Context, *score) ([]byte, error) { return []byte("x"), nil })
	if !errors.Is(err, failure) {
		t.Fatalf("error = %v, want %v", err, failure)
	}
	if body != nil {
		t.Fatalf("failed completion returned body %q", body)
	}
	if _, ok := newer.Identity(); ok {
		t.Fatal("failed login bound its session")
	}
	if ensureCalls != 2 {
		t.Fatalf("ensure calls = %d", ensureCalls)
	}
	if response := call(svc, old); response.Code != 0 {
		t.Fatalf("old session failed after rejected login: %v", response)
	}
}

func TestBindVerifiedCloseBeforePublicationDoesNotReplaceCurrentSession(t *testing.T) {
	key := Key{RealmID: 5, PlayerID: 8}
	svc := verifiedSetup(t, nil)
	old := session.New(51)
	if _, err := svc.BindVerified(context.Background(), old, key, nil); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	svc.verifiedBeforePublish = func() { close(entered); <-release }
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	newer := session.New(52)
	type outcome struct {
		body []byte
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		body, err := svc.BindVerified(context.Background(), newer, key, nil)
		done <- outcome{body: body, err: err}
	}()
	<-entered
	newer.Close()
	unblock()
	result := <-done
	if result.err == nil || result.body != nil {
		t.Fatalf("result = (%v, %v), want error with nil body", result.body, result.err)
	}
	if response := call(svc, old); response.Code != 0 {
		t.Fatalf("old session was invalidated: %v", response)
	}
}

func TestBindVerifiedCancellationBeforePublicationDoesNotReplaceCurrentSession(t *testing.T) {
	key := Key{RealmID: 5, PlayerID: 9}
	svc := verifiedSetup(t, nil)
	old := session.New(61)
	if _, err := svc.BindVerified(context.Background(), old, key, nil); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	svc.verifiedBeforePublish = func() { close(entered); <-release }
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	newer := session.New(62)
	ctx, cancel := context.WithCancel(context.Background())
	type outcome struct {
		body []byte
		err  error
	}
	done := make(chan outcome, 1)
	go func() { body, err := svc.BindVerified(ctx, newer, key, nil); done <- outcome{body: body, err: err} }()
	<-entered
	cancel()
	result := <-done // 调用方不等待 actor 的同步点释放。
	if result.err == nil || result.body != nil {
		t.Fatalf("result = (%v, %v), want error with nil body", result.body, result.err)
	}
	unblock()
	if response := call(svc, old); response.Code != 0 {
		t.Fatalf("old session was invalidated: %v", response)
	}
}

func TestBindVerifiedRejectsOwnershipAndZeroKey(t *testing.T) {
	svc := verifiedSetup(t, func(o *Options[score]) { o.Ownership = verifiedOwner{} })
	if _, err := svc.BindVerified(context.Background(), session.New(1), Key{RealmID: 1, PlayerID: 2}, nil); !errors.Is(err, ErrVerifiedLoginUnsupported) {
		t.Fatalf("ownership error = %v", err)
	}
	plain := verifiedSetup(t, nil)
	if _, err := plain.BindVerified(context.Background(), session.New(2), Key{}, nil); !errors.Is(err, ErrInvalidVerifiedKey) {
		t.Fatalf("zero key error = %v", err)
	}
}

func TestVerifiedAndTicketLoginOnSameSessionResolveWithoutDeadlock(t *testing.T) {
	key := Key{RealmID: 7, PlayerID: 11}
	authEntered, authRelease := make(chan struct{}), make(chan struct{})
	var authOnce sync.Once
	openAuth := func() { authOnce.Do(func() { close(authRelease) }) }
	defer openAuth()
	ensureEntered, ensureRelease := make(chan struct{}), make(chan struct{})
	beforePublish, publishRelease := make(chan struct{}), make(chan struct{})
	var ensureMu sync.Mutex
	ensureCalls := 0
	svc := verifiedSetup(t, func(o *Options[score]) {
		o.Authenticator = gatedAuthenticator{key: key, entered: authEntered, release: authRelease}
		o.EnsurePlayer = func(context.Context, Key) error {
			ensureMu.Lock()
			ensureCalls++
			first := ensureCalls == 1
			ensureMu.Unlock()
			if first {
				close(ensureEntered)
				<-ensureRelease
			}
			return nil
		}
	})
	svc.verifiedBeforePublish = func() { close(beforePublish); <-publishRelease }
	var ensureOnce, publishOnce sync.Once
	openEnsure := func() { ensureOnce.Do(func() { close(ensureRelease) }) }
	openPublish := func() { publishOnce.Do(func() { close(publishRelease) }) }
	defer func() { openEnsure(); openPublish() }()
	sess := session.New(70)
	type verifiedResult struct {
		body []byte
		err  error
	}
	verifiedDone := make(chan verifiedResult, 1)
	go func() {
		body, err := svc.BindVerified(context.Background(), sess, key, nil)
		verifiedDone <- verifiedResult{body: body, err: err}
	}()
	<-ensureEntered
	ticketContext, cancelTicket := context.WithCancel(context.Background())
	defer cancelTicket()
	ticketBody, _ := proto.Marshal(&fw.LoginRequest{Ticket: "test-ticket"})
	ticketDone := make(chan *fw.Envelope, 1)
	go func() {
		ticketDone <- svc.Handle(ticketContext, sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: 1, RequestId: 71, Body: ticketBody})
	}()
	<-authEntered
	openAuth()
	// 零身份不会修改 session；此冲突只会在 ticket Authenticate 持有 session 锁时返回。
	lockDeadline := time.NewTimer(2 * time.Second)
	defer lockDeadline.Stop()
	for {
		err := sess.TryBind(session.Identity{})
		if errors.Is(err, session.ErrAuthenticationInProgress) {
			break
		}
		select {
		case <-lockDeadline.C:
			t.Fatal("ticket login did not enter session authentication")
		default:
			runtime.Gosched()
		}
	}
	openEnsure()
	<-beforePublish
	openPublish()
	var verified verifiedResult
	select {
	case verified = <-verifiedDone:
	case <-time.After(2 * time.Second):
		cancelTicket() // 仅解除故障实现的相互等待；超时本身始终判测试失败。
		t.Fatal("verified login deadlocked behind ticket authentication")
	}
	if !errors.Is(verified.err, session.ErrAuthenticationInProgress) || verified.body != nil {
		t.Fatalf("verified login = (%q, %v), want authentication conflict and nil body", verified.body, verified.err)
	}
	select {
	case reply := <-ticketDone:
		if reply.Code != 0 {
			t.Fatalf("ticket login failed after winning session lock: %v", reply)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ticket login did not finish after verified conflict")
	}
	ensureMu.Lock()
	calls := ensureCalls
	ensureMu.Unlock()
	if calls != 2 {
		t.Fatalf("EnsurePlayer called %d times, want verified and ticket paths", calls)
	}
	if identity, bound := sess.Identity(); !bound || identity.PlayerID != key.PlayerID {
		t.Fatalf("bound identity = %+v, bound=%t", identity, bound)
	}
}
