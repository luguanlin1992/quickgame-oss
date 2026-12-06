package player

import (
	"context"
	"errors"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

const submissionTestCommand uint32 = 9001101

type blockingSender struct {
	started chan struct{}
	release chan struct{}
	err     error
	mu      sync.Mutex
	calls   int
	got     []playercmd.Message
}

func (s *blockingSender) Submit(ctx context.Context, m playercmd.Message) (playercmd.Receipt, error) {
	s.mu.Lock()
	s.calls++
	block := s.calls == 1
	s.mu.Unlock()
	select {
	case s.started <- struct{}{}:
	default:
	}
	if block {
		select {
		case <-s.release:
		case <-ctx.Done():
			return playercmd.Receipt{}, ctx.Err()
		}
	}
	s.mu.Lock()
	s.got = append(s.got, m)
	s.mu.Unlock()
	return playercmd.Receipt{EntryID: "1-0"}, s.err
}

func newSubmissionTestService(t *testing.T, sender playercmd.Sender, timeout time.Duration, flags ...bool) (*Service[score], *session.Session) {
	t.Helper()
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	r := new(dispatch.Router[score])
	handler := func(ctx context.Context, s *score, req *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
		if err := playercmd.DeferSubmit(ctx, ownership.Key{RealmID: 1, PlayerID: 1}, playercmd.InternalCommandMin, "stable-operation", wrapperspb.String("payload")); err != nil {
			return nil, err
		}
		if len(flags) > 1 && flags[1] {
			return nil, errors.New("handler failed after collecting submission")
		}
		return wrapperspb.Int64(req.Value), nil
	}
	var registerErr error
	if len(flags) > 0 && !flags[0] {
		registerErr = dispatch.Register(r, submissionTestCommand, handler)
	} else {
		registerErr = dispatch.RegisterStateless(r, submissionTestCommand, handler)
	}
	if registerErr != nil {
		t.Fatal(registerErr)
	}
	o := Options[score]{Authenticator: signer, Router: r, NewState: func(Key) *score { return new(score) }, Runtime: actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 8}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if sender != nil {
		o.Submissions = &SubmissionOptions{Sender: sender, Context: context.Background(), Timeout: timeout, MaxBodyBytes: 1024}
	}
	svc, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Drain(context.Background()) })
	sess := session.New(101)
	ticket, err := signer.Sign(1, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := proto.Marshal(&fw.LoginRequest{Ticket: ticket})
	res := svc.Handle(context.Background(), sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: 1, RequestId: 1, Body: body})
	if res.Code != 0 {
		t.Fatalf("login failed: %v", res)
	}
	return svc, sess
}

func submissionCall(s *Service[score], sess *session.Session, id uint64) *fw.Envelope {
	body, _ := proto.Marshal(wrapperspb.Int64(1))
	return s.Handle(context.Background(), sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: submissionTestCommand, RequestId: id, Body: body})
}

func TestSubmitAfterActorReleased(t *testing.T) {
	sender := &blockingSender{started: make(chan struct{}, 1), release: make(chan struct{})}
	s, sess := newSubmissionTestService(t, sender, time.Second)
	first := make(chan *fw.Envelope, 1)
	go func() { first <- submissionCall(s, sess, 2) }()
	select {
	case <-sender.started:
	case <-time.After(time.Second):
		t.Fatal("sender was not called")
	}
	second := make(chan *fw.Envelope, 1)
	go func() { second <- submissionCall(s, sess, 3) }()
	select {
	case res := <-second:
		if res.Code != uint32(fw.Code_CODE_OK) {
			t.Fatalf("next actor command failed while sender blocked: %v", res.Code)
		}
	case <-time.After(time.Second):
		t.Fatal("actor remained blocked by sender")
	}
	select {
	case res := <-first:
		t.Fatalf("handler response escaped before queue acceptance: %d", res.Code)
	default:
	}
	close(sender.release)
	if res := <-first; res.Code != uint32(fw.Code_CODE_OK) {
		t.Fatalf("first command: %v", res.Code)
	} else {
		var response wrapperspb.Int64Value
		if err := proto.Unmarshal(res.Body, &response); err != nil || response.Value != 1 {
			t.Fatalf("successful enqueue must preserve handler response: value=%d err=%v", response.Value, err)
		}
	}
}

func TestSubmitSamePlayer(t *testing.T) {
	sender := &blockingSender{started: make(chan struct{}, 1), release: make(chan struct{})}
	s, sess := newSubmissionTestService(t, sender, time.Second)
	result := make(chan *fw.Envelope, 1)
	go func() { result <- submissionCall(s, sess, 2) }()
	select {
	case <-sender.started:
	case <-time.After(time.Second):
		t.Fatal("same-player command deadlocked before enqueue")
	}
	close(sender.release)
	if res := <-result; res.Code != uint32(fw.Code_CODE_OK) {
		t.Fatalf("same-player enqueue: %d", res.Code)
	}
	sender.mu.Lock()
	defer sender.mu.Unlock()
	if len(sender.got) != 1 || sender.got[0].Source.PlayerID != sender.got[0].Target.PlayerID {
		t.Fatalf("expected A=B submission, got %+v", sender.got)
	}
}

func TestAcceptedRequiresEnqueue(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want uint32
	}{{"busy", playercmd.ErrBusy, uint32(fw.Code_CODE_BUSY)}, {"unknown", errors.New("unclassified sender error"), uint32(fw.Code_CODE_RESULT_UNKNOWN)}} {
		t.Run(tc.name, func(t *testing.T) {
			sender := &blockingSender{started: make(chan struct{}, 1), release: make(chan struct{}), err: tc.err}
			s, sess := newSubmissionTestService(t, sender, time.Second)
			close(sender.release)
			res := submissionCall(s, sess, 2)
			if res.Code != tc.want {
				t.Fatalf("response code=%d, want %d", res.Code, tc.want)
			}
		})
	}
}

func TestSubmitClientDisconnect(t *testing.T) {
	sender := &blockingSender{started: make(chan struct{}, 1), release: make(chan struct{})}
	s, sess := newSubmissionTestService(t, sender, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan *fw.Envelope, 1)
	go func() {
		done <- s.Handle(ctx, sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: submissionTestCommand, RequestId: 2, Body: mustProto(t, wrapperspb.Int64(1))})
	}()
	select {
	case <-sender.started:
	case <-time.After(time.Second):
		t.Fatal("sender was not called")
	}
	cancel()
	close(sender.release)
	select {
	case res := <-done:
		if res.Code != uint32(fw.Code_CODE_OK) {
			t.Fatalf("service lifecycle submission followed client cancellation: %d", res.Code)
		}
	case <-time.After(time.Second):
		t.Fatal("request did not complete")
	}
}

func TestSubmitForbiddenScope(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		s, sess := newSubmissionTestService(t, nil, 0)
		if res := submissionCall(s, sess, 2); res.Code != uint32(fw.Code_CODE_INTERNAL) {
			t.Fatalf("DeferSubmit without configured scope should fail handler, got %d", res.Code)
		}
	})
	t.Run("retains state", func(t *testing.T) {
		sender := &blockingSender{started: make(chan struct{}, 1), release: make(chan struct{})}
		close(sender.release)
		s, sess := newSubmissionTestService(t, sender, time.Second, false)
		if res := submissionCall(s, sess, 2); res.Code != uint32(fw.Code_CODE_INTERNAL) {
			t.Fatalf("DeferSubmit in retained-state handler should fail, got %d", res.Code)
		}
		select {
		case <-sender.started:
			t.Fatal("forbidden handler submitted a command")
		default:
		}
	})
}

func TestHandlerFailureDiscardsSubmission(t *testing.T) {
	sender := &blockingSender{started: make(chan struct{}, 1), release: make(chan struct{})}
	close(sender.release)
	s, sess := newSubmissionTestService(t, sender, time.Second, true, true)
	if res := submissionCall(s, sess, 2); res.Code == uint32(fw.Code_CODE_OK) {
		t.Fatal("failed handler reported success")
	}
	select {
	case <-sender.started:
		t.Fatal("failed handler submitted a command")
	default:
	}
}

func TestDrainSubmissionsWaitsForSenderAndRejectsNew(t *testing.T) {
	sender := &blockingSender{started: make(chan struct{}, 1), release: make(chan struct{})}
	s, sess := newSubmissionTestService(t, sender, time.Second)
	request := make(chan *fw.Envelope, 1)
	go func() { request <- submissionCall(s, sess, 2) }()
	<-sender.started
	drained := make(chan error, 1)
	go func() { drained <- s.DrainSubmissions(context.Background()) }()
	select {
	case err := <-drained:
		t.Fatalf("drain returned before sender exited: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(sender.release)
	if err := <-drained; err != nil {
		t.Fatal(err)
	}
	if res := submissionCall(s, sess, 3); res.Code != uint32(fw.Code_CODE_SHUTTING_DOWN) {
		t.Fatalf("new submission code=%d", res.Code)
	}
	<-request
}

func TestDisabledSubmissionsLifecycleNoop(t *testing.T) {
	s, _ := newSubmissionTestService(t, nil, 0)
	s.StopSubmissions()
	if err := s.DrainSubmissions(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func mustProto(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
