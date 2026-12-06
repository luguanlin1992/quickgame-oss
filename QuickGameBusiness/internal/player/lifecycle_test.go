package player

import (
	"context"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"fmt"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/admission"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestOfflineReclaimAndReconnect(t *testing.T) {
	svc, signer := fixture(t)
	old := session.New(1)
	login(t, svc, signer, old, 42)
	svc.Handle(context.Background(), old, request(uint32(gamev1.CommandPing), &gamev1.PingRequest{}))
	old.Close()
	at, _ := old.ClosedAt()
	if err := svc.Sweep(context.Background(), at.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if svc.Stats().Keys != 1 {
		t.Fatal("early reclaim")
	}
	fresh := session.New(2)
	login(t, svc, signer, fresh, 42)
	if err := svc.Sweep(context.Background(), at.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if svc.Stats().Keys != 1 {
		t.Fatal("old close reclaimed new session")
	}
	fresh.Close()
	at, _ = fresh.ClosedAt()
	id, _ := fresh.Identity()
	if err := svc.Sweep(context.Background(), at.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if svc.Stats().Keys != 0 {
		t.Fatal(svc.Stats())
	}
	late := session.New(3)
	late.Bind(id)
	if res := svc.Handle(context.Background(), late, request(uint32(gamev1.CommandPing), &gamev1.PingRequest{})); res.Code != uint32(frameworkv1.Code_CODE_SESSION_REPLACED) {
		t.Fatal(res)
	}
	if svc.Stats().Keys != 0 {
		t.Fatal("late request recreated actor")
	}
	again := session.New(4)
	login(t, svc, signer, again, 42)
	next, _ := again.Identity()
	if next.Generation <= id.Generation {
		t.Fatal("generation reused")
	}
}

func TestTransientPinsEvenOnError(t *testing.T) {
	svc, signer := fixture(t)
	routes := new(dispatch.Router[state.Player])
	dispatch.Register(routes, gamev1.CommandPing, func(_ context.Context, p *state.Player, _ *gamev1.PingRequest) (*gamev1.PingResponse, error) {
		p.Counter++
		return nil, errors.New("after mutation")
	})
	for _, discard := range []bool{false, true} {
		s, err := NewWithRouter(signer, actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 4}, slog.New(slog.NewTextHandler(io.Discard, nil)), routes, WithLifecycle(LifecycleOptions{IdleTimeout: 5 * time.Minute, DiscardTransient: discard}))
		if err != nil {
			t.Fatal(err)
		}
		sess := session.New(1)
		login(t, s, signer, sess, 42)
		s.Handle(context.Background(), sess, request(gamev1.CommandPing, &gamev1.PingRequest{}))
		sess.Close()
		at, _ := sess.ClosedAt()
		if err = s.Sweep(context.Background(), at.Add(6*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if (s.Stats().Keys == 0) != discard {
			t.Fatal(discard, s.Stats())
		}
		s.Drain(context.Background())
	}
	_ = svc
}

// fakeOwners 可以阻塞任意数据库入口，验证名额由真正的执行者持有。
type fakeOwners struct {
	block   string
	entered chan struct{}
	release chan struct{}
}

func (f *fakeOwners) wait(name string) {
	if f.block == name {
		close(f.entered)
		<-f.release
	}
}
func (f *fakeOwners) Claim(context.Context, ownership.Key) (ownership.Token, error) {
	f.wait("claim")
	return ownership.Token{NodeID: "node", Epoch: 1}, nil
}
func (f *fakeOwners) Touch(context.Context, ownership.Key, ownership.Token) error {
	f.wait("touch")
	return nil
}
func (f *fakeOwners) Guard(_ context.Context, _ ownership.Key, _ ownership.Token, run func() ([]byte, error)) ([]byte, error) {
	f.wait("guard")
	return run()
}
func (f *fakeOwners) ReleasePlayer(context.Context, ownership.Key, ownership.Token) error { return nil }

func TestAcceptedLoginClosedBeforeBinding(t *testing.T) {
	_, signer := fixture(t)
	gate, _ := admission.New(1)
	f := &fakeOwners{block: "claim", entered: make(chan struct{}), release: make(chan struct{})}
	svc, err := New(signer, actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 4}, slog.New(slog.NewTextHandler(io.Discard, nil)), WithOwnership(f), WithAdmission(gate))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Drain(context.Background())
	sess := session.New(1)
	token, _ := signer.Sign(42, time.Now(), time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *frameworkv1.Envelope, 1)
	go func() {
		done <- svc.Handle(ctx, sess, request(uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token}))
	}()
	<-f.entered
	cancel()
	res := <-done
	if res.Code != uint32(frameworkv1.Code_CODE_RESULT_UNKNOWN) {
		t.Fatal(res)
	}
	if gate.Stats().InFlight != 1 {
		t.Fatal("early admission release")
	}
	other := session.New(2)
	token2, _ := signer.Sign(43, time.Now(), time.Minute)
	res = svc.Handle(context.Background(), other, request(uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token2}))
	if res.Code != uint32(frameworkv1.Code_CODE_BUSY) {
		t.Fatal(res)
	}
	close(f.release)
	deadline := time.Now().Add(time.Second)
	for svc.Stats().InFlight != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if svc.Stats().InFlight != 0 {
		t.Fatal("actor stuck")
	}
	if err = svc.Sweep(context.Background(), time.Now().Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if svc.Stats().Keys != 0 || gate.Stats().InFlight != 0 {
		t.Fatal(svc.Stats(), gate.Stats())
	}
}

type blockingStore struct{ owners *fakeOwners }

func (f blockingStore) Execute(_ context.Context, _ persistence.Key, _ persistence.Operation, run func(*state.Player) ([]byte, error)) ([]byte, error) {
	f.owners.wait("execute")
	return run(new(state.Player))
}

func TestDatabaseAdmissionAllPaths(t *testing.T) {
	for _, phase := range []string{"touch", "guard", "execute"} {
		t.Run(phase, func(t *testing.T) {
			_, signer := fixture(t)
			gate, _ := admission.New(1)
			f := &fakeOwners{entered: make(chan struct{}), release: make(chan struct{})}
			routes := new(dispatch.Router[state.Player])
			handler := func(context.Context, *state.Player, *gamev1.PingRequest) (*gamev1.PingResponse, error) {
				return &gamev1.PingResponse{}, nil
			}
			if phase == "execute" {
				dispatch.RegisterRead(routes, gamev1.CommandPing, handler)
			} else {
				dispatch.RegisterStateless(routes, gamev1.CommandPing, handler)
			}
			svc, err := NewWithRouter(signer, actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 4}, slog.New(slog.NewTextHandler(io.Discard, nil)), routes, WithOwnership(f), WithStore(blockingStore{f}, 1024), WithAdmission(gate))
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Drain(context.Background())
			a, b := session.New(1), session.New(2)
			login(t, svc, signer, a, 42)
			login(t, svc, signer, b, 43)
			f.block = phase
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan *frameworkv1.Envelope, 1)
			go func() { done <- svc.Handle(ctx, a, request(gamev1.CommandPing, &gamev1.PingRequest{})) }()
			select {
			case <-f.entered:
			case <-time.After(time.Second):
				t.Fatal("database path not reached")
			}
			if res := svc.Handle(context.Background(), b, request(gamev1.CommandPing, &gamev1.PingRequest{})); res.Code != uint32(frameworkv1.Code_CODE_BUSY) {
				t.Fatal(phase, res)
			}
			cancel()
			<-done
			if gate.Stats().InFlight != 1 {
				t.Fatal("cancellation released running operation")
			}
			close(f.release)
			if err = svc.Drain(context.Background()); err != nil {
				t.Fatal(err)
			}
			if gate.Stats().InFlight != 0 {
				t.Fatal("permit leaked")
			}
		})
	}
}

type retryOwners struct {
	fakeOwners
	failures int
	calls    int
}

func (f *retryOwners) ReleasePlayer(context.Context, ownership.Key, ownership.Token) error {
	f.calls++
	if f.calls <= f.failures {
		return errors.New("release unavailable")
	}
	return nil
}
func TestReclaimRetriesAndPreservesCapacity(t *testing.T) {
	_, signer := fixture(t)
	f := &retryOwners{failures: 1}
	svc, err := New(signer, actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 1}, slog.New(slog.NewTextHandler(io.Discard, nil)), WithOwnership(f))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Drain(context.Background())
	sess := session.New(1)
	login(t, svc, signer, sess, 42)
	sess.Close()
	at, _ := sess.ClosedAt()
	if err = svc.Sweep(context.Background(), at.Add(6*time.Minute)); err == nil {
		t.Fatal("expected cleanup error")
	}
	if svc.Stats().Retiring != 1 || svc.Stats().Keys != 1 {
		t.Fatal(svc.Stats())
	}
	next := session.New(2)
	ticket, _ := signer.Sign(43, time.Now(), time.Minute)
	if res := svc.Handle(context.Background(), next, request(uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: ticket})); res.Code != uint32(frameworkv1.Code_CODE_BUSY) {
		t.Fatal(res)
	}
	if err = svc.Sweep(context.Background(), at.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if svc.Stats().Keys != 0 || f.calls != 2 {
		t.Fatal(svc.Stats(), f.calls)
	}
}

// uncertainOwners 模拟 Commit 的响应丢失，数据库可能提交，也可能回滚。
type uncertainOwners struct {
	fakeOwners
	epoch             int64
	uncertain, commit bool
	released          []int64
}

func (f *uncertainOwners) Claim(context.Context, ownership.Key) (ownership.Token, error) {
	token := ownership.Token{NodeID: "node", Epoch: f.epoch + 1}
	if !f.uncertain || f.commit {
		f.epoch = token.Epoch
	}
	if f.uncertain {
		return token, persistence.ErrResultUnknown
	}
	return token, nil
}
func (f *uncertainOwners) ReleasePlayer(_ context.Context, _ ownership.Key, token ownership.Token) error {
	f.released = append(f.released, token.Epoch)
	if f.epoch == token.Epoch {
		f.epoch = 0
	}
	return nil
}

func TestUncertainClaimPreservesConfirmedSessionAndCleansTokens(t *testing.T) {
	for _, commit := range []bool{false, true} {
		t.Run(fmt.Sprint(commit), func(t *testing.T) {
			_, signer := fixture(t)
			f := &uncertainOwners{}
			svc, err := New(signer, actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 1}, slog.New(slog.NewTextHandler(io.Discard, nil)), WithOwnership(f))
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Drain(context.Background())
			old := session.New(1)
			login(t, svc, signer, old, 42)
			f.uncertain = true
			f.commit = commit
			token, _ := signer.Sign(42, time.Now(), time.Minute)
			for i := uint64(2); i < 6; i++ {
				sess := session.New(i)
				res := svc.Handle(context.Background(), sess, request(uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token}))
				if res.Code != uint32(frameworkv1.Code_CODE_RESULT_UNKNOWN) {
					t.Fatal(res)
				}
			}
			// 最新一次失败再模拟回滚，不能丢失之前实际提交的中间 epoch。
			f.commit = false
			res := svc.Handle(context.Background(), session.New(9), request(uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token}))
			if res.Code != uint32(frameworkv1.Code_CODE_RESULT_UNKNOWN) {
				t.Fatal(res)
			}
			if err = svc.Sweep(context.Background(), time.Now().Add(6*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if svc.Stats().Keys != 1 || len(f.released) != 0 {
				t.Fatal("unconfirmed login displaced open confirmed session", svc.Stats(), f.released)
			}
			old.Close()
			if err = svc.Sweep(context.Background(), time.Now().Add(6*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if svc.Stats().Keys != 0 || f.epoch != 0 {
				t.Fatal("orphan ownership", svc.Stats(), f.epoch, f.released)
			}
			if len(f.released) > 3 {
				t.Fatal("uncertain token tracking not bounded", f.released)
			}
		})
	}
}
