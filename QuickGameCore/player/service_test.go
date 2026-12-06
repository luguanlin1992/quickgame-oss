package player

import (
	"context"
	"errors"
	"fmt"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"io"
	"log/slog"
	"testing"
	"time"
)

const testCommand uint32 = 9001001
const testPushCommand uint32 = 9001002

type score struct{ Value int64 }

func setup(t *testing.T, change func(*Options[score])) (*Service[score], *auth.Signer) {
	t.Helper()
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	r := new(dispatch.Router[score])
	if err = dispatch.Register(r, testCommand, func(_ context.Context, s *score, req *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
		s.Value += req.Value
		return wrapperspb.Int64(s.Value), nil
	}); err != nil {
		t.Fatal(err)
	}
	o := Options[score]{Authenticator: signer, Router: r, NewState: func(Key) *score { return new(score) }, Runtime: actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 8}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if change != nil {
		change(&o)
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Drain(context.Background()) })
	return s, signer
}
func authenticate(t *testing.T, s *Service[score], a *auth.Signer, id int64) *session.Session {
	t.Helper()
	sess := session.New(uint64(id))
	ticket, err := a.Sign(id, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := proto.Marshal(&fw.LoginRequest{Ticket: ticket})
	res := s.Handle(context.Background(), sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: 1, RequestId: 1, Body: b})
	if res.Code != 0 {
		t.Fatalf("login: %v", res)
	}
	return sess
}
func call(s *Service[score], sess *session.Session) *fw.Envelope {
	b, _ := proto.Marshal(wrapperspb.Int64(3))
	return s.Handle(context.Background(), sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: testCommand, RequestId: 2, Body: b})
}
func TestIndependentPlayerState(t *testing.T) {
	s, a := setup(t, nil)
	x := authenticate(t, s, a, 1)
	y := authenticate(t, s, a, 2)
	for _, tt := range []struct {
		sess *session.Session
		want int64
	}{{x, 3}, {x, 6}, {y, 3}} {
		res := call(s, tt.sess)
		var v wrapperspb.Int64Value
		if res.Code != 0 || proto.Unmarshal(res.Body, &v) != nil || v.Value != tt.want {
			t.Fatalf("res=%v value=%d want=%d", res, v.Value, tt.want)
		}
	}
}
func TestNilStateFactory(t *testing.T) {
	s, a := setup(t, func(o *Options[score]) { o.NewState = func(Key) *score { return nil } })
	ticket, _ := a.Sign(1, time.Now(), time.Minute)
	b, _ := proto.Marshal(&fw.LoginRequest{Ticket: ticket})
	res := s.Handle(context.Background(), session.New(1), &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: 1, RequestId: 1, Body: b})
	if res.Code != 7 || s.Stats().Keys != 0 || s.LifecycleStats().Offline != 0 {
		t.Fatalf("nil factory: %v %+v", res, s.Stats())
	}
}
func TestClientCodePolicy(t *testing.T) {
	for _, code := range []uint32{0, 1, 7, 9, 13, 14, 10, 6001, 6002, 1 << 31, 1<<32 - 1} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			s, a := setup(t, func(o *Options[score]) {
				o.Router = new(dispatch.Router[score])
				o.AllowClientCode = func(c uint32) bool { return c != 6002 }
				dispatch.Register(o.Router, testCommand, func(context.Context, *score, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
					return nil, &dispatch.ClientError{Code: code}
				})
			})
			res := call(s, authenticate(t, s, a, 1))
			want := uint32(7)
			if code == 10 || code == 6001 || code >= 1<<31 {
				want = code
			}
			if res.Code != want {
				t.Fatalf("code %d mapped to %d want %d", code, res.Code, want)
			}
		})
	}
}
func TestPrepareContextFailure(t *testing.T) {
	for _, nilContext := range []bool{false, true} {
		called := false
		s, a := setup(t, func(o *Options[score]) {
			o.PrepareContext = func(context.Context, Key) (CommandContext, error) {
				if nilContext {
					return CommandContext{}, nil
				}
				return CommandContext{}, errors.New("prepare failed")
			}
			o.Router = new(dispatch.Router[score])
			dispatch.Register(o.Router, testCommand, func(context.Context, *score, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
				called = true
				return wrapperspb.Int64(0), nil
			})
		})
		if res := call(s, authenticate(t, s, a, 1)); res.Code != 7 || called {
			t.Fatalf("invalid prepare executed: %v %v", res, called)
		}
	}
}
func TestCommandSnapshotPinned(t *testing.T) {
	type key struct{}
	prepared := 0
	s, a := setup(t, func(o *Options[score]) {
		o.PrepareContext = func(ctx context.Context, _ Key) (CommandContext, error) {
			prepared++
			return CommandContext{Context: context.WithValue(ctx, key{}, prepared), ConfigVersion: "v1"}, nil
		}
		o.Router = new(dispatch.Router[score])
		dispatch.Register(o.Router, testCommand, func(ctx context.Context, _ *score, _ *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
			before := ctx.Value(key{}).(int)
			if before != prepared {
				t.Fatal("snapshot changed")
			}
			return wrapperspb.Int64(int64(before)), nil
		})
	})
	sess := authenticate(t, s, a, 1)
	for want := int64(1); want <= 2; want++ {
		res := call(s, sess)
		var v wrapperspb.Int64Value
		proto.Unmarshal(res.Body, &v)
		if res.Code != 0 || v.Value != want || prepared != int(want) {
			t.Fatalf("context not pinned: %v %d", res, prepared)
		}
	}
}

// 接管前的状态准备失败不能先夺走其他实例的归属。
type claimProbe struct{ claimed bool }

func (p *claimProbe) Claim(context.Context, Key) (ownership.Token, error) {
	p.claimed = true
	return ownership.Token{NodeID: "probe", Epoch: 1}, nil
}
func (*claimProbe) Touch(context.Context, Key, ownership.Token) error { return nil }
func (*claimProbe) Guard(_ context.Context, _ Key, _ ownership.Token, f func() ([]byte, error)) ([]byte, error) {
	return f()
}
func (*claimProbe) ReleasePlayer(context.Context, Key, ownership.Token) error { return nil }
func TestFailedReplacementFactoryDoesNotClaim(t *testing.T) {
	probe := new(claimProbe)
	count := 0
	s, a := setup(t, func(o *Options[score]) {
		o.Ownership = probe
		o.NewState = func(Key) *score {
			count++
			if count == 2 {
				panic("state unavailable")
			}
			return new(score)
		}
	})
	ticket, _ := a.Sign(1, time.Now(), time.Minute)
	b, _ := proto.Marshal(&fw.LoginRequest{Ticket: ticket})
	res := s.Handle(context.Background(), session.New(1), &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: 1, RequestId: 1, Body: b})
	if res.Code != 7 || probe.claimed {
		t.Fatalf("factory failure changed ownership: code=%d claimed=%v", res.Code, probe.claimed)
	}
}

func TestTicketLoginEnsuresPlayerWhenConfigured(t *testing.T) {
	var got []Key
	s, signer := setup(t, func(o *Options[score]) {
		o.EnsurePlayer = func(_ context.Context, key Key) error { got = append(got, key); return nil }
	})
	sess := authenticate(t, s, signer, 71)
	if len(got) != 1 || got[0] != (Key{RealmID: 1, PlayerID: 71}) {
		t.Fatalf("ensured=%v", got)
	}
	if _, bound := sess.Identity(); !bound {
		t.Fatal("ticket session was not bound")
	}
}
