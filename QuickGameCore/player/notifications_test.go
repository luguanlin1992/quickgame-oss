package player

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"testing"
)

func TestDeferredOnlyAfterSuccessfulHandler(t *testing.T) {
	for _, fail := range []bool{false, true} {
		r := notification.NewRegistry(64)
		r.Register(testPushCommand, &wrapperspb.StringValue{})
		r.Freeze()
		inside := false
		sent := 0
		s, a := setup(t, func(o *Options[score]) {
			o.Notifications = &NotificationOptions{Registry: r, Send: func(ctx context.Context, key ownership.Key, m notification.Message) error {
				if inside {
					t.Error("sent inside handler")
				}
				sent++
				return notification.ErrOffline
			}}
			o.Router = new(dispatch.Router[score])
			dispatch.Register(o.Router, testCommand, func(ctx context.Context, p *score, req *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
				inside = true
				defer func() { inside = false }()
				if err := notification.Defer(ctx, Key{RealmID: 1, PlayerID: 8}, testPushCommand, wrapperspb.String("notice")); err != nil {
					t.Error(err)
				}
				if fail {
					return nil, errors.New("abort")
				}
				return wrapperspb.Int64(1), nil
			})
		})
		res := call(s, authenticate(t, s, a, 1))
		if fail {
			if sent != 0 || res.Code == 0 {
				t.Fatal(sent, res)
			}
		} else if sent != 1 || res.Code != 0 {
			t.Fatal(sent, res)
		}
	}
}

// 用存储边界的可控结果验证框架何时允许外部副作用；真实存储的事务性另有数据库测试。
type effectsStore struct {
	err    error
	inside bool
	cached []byte
}

func (s *effectsStore) Execute(_ context.Context, _ persistence.Key, _ persistence.Operation, run func(*score) ([]byte, error)) ([]byte, error) {
	if s.cached != nil {
		return s.cached, nil
	}
	s.inside = true
	defer func() { s.inside = false }()
	body, err := run(&score{})
	if err != nil {
		return nil, err
	}
	if s.err != nil {
		return nil, s.err
	}
	s.cached = body
	return body, nil
}
func TestDeferredCommitUnknownAndReplay(t *testing.T) {
	for _, failure := range []error{nil, persistence.ErrResultUnknown, persistence.ErrResponseTooLarge} {
		store := &effectsStore{err: failure}
		r := notification.NewRegistry(64)
		r.Register(testPushCommand, &wrapperspb.StringValue{})
		r.Freeze()
		sent := 0
		s, a := setup(t, func(o *Options[score]) {
			o.Store = store
			o.MaxFrameBytes = 1024
			o.Notifications = &NotificationOptions{Registry: r, Send: func(context.Context, ownership.Key, notification.Message) error {
				if store.inside {
					t.Error("sent before store returned")
				}
				sent++
				return nil
			}}
			o.Router = new(dispatch.Router[score])
			dispatch.RegisterWrite(o.Router, testCommand, func(ctx context.Context, _ *score, _ *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
				if err := notification.Defer(ctx, Key{RealmID: 1, PlayerID: 2}, testPushCommand, wrapperspb.String("done")); err != nil {
					t.Fatal(err)
				}
				return wrapperspb.Int64(1), nil
			}, func(*wrapperspb.Int64Value) string { return "same-operation" })
		})
		sess := authenticate(t, s, a, 1)
		call(s, sess)
		call(s, sess)
		want := 0
		if failure == nil {
			want = 1
		}
		if sent != want {
			t.Fatalf("failure=%v sent=%d want=%d", failure, sent, want)
		}
	}
}
