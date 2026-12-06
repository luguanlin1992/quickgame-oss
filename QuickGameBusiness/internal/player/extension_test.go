package player

import (
	"context"
	"errors"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"google.golang.org/protobuf/proto"
)

func TestCustomHandlerErrorsAndPanicIsolation(t *testing.T) {
	r := new(dispatch.Router[state.Player])
	err := dispatch.Register(r, gamev1.CommandCounterAdd, func(_ context.Context, p *state.Player, req *gamev1.CounterAddRequest) (*gamev1.CounterAddResponse, error) {
		switch req.Delta {
		case -1:
			return nil, dispatch.ErrBadRequest
		case -2:
			return nil, errors.New("private database address")
		case -3:
			panic("broken player")
		case -4:
			return nil, &dispatch.ClientError{Code: 0}
		case -5:
			return nil, &dispatch.ClientError{Code: 9999}
		}
		p.Counter += req.Delta
		return &gamev1.CounterAddResponse{Value: p.Counter}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := auth.New([]byte(strings.Repeat("k", 32)), 1)
	svc, err := NewWithRouter(signer, actor.Options{MailboxSize: 64, MailboxBytes: 1024 * 1024, MaxKeys: 100}, slog.New(slog.NewTextHandler(io.Discard, nil)), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Drain(context.Background()) })
	s := session.New(1)
	login(t, svc, signer, s, 42)
	for _, tt := range []struct {
		delta int64
		code  uint32
	}{{-1, uint32(frameworkv1.Code_CODE_BAD_REQUEST)}, {-2, uint32(frameworkv1.Code_CODE_INTERNAL)}, {-4, uint32(frameworkv1.Code_CODE_INTERNAL)}, {-5, uint32(frameworkv1.Code_CODE_INTERNAL)}, {-3, uint32(frameworkv1.Code_CODE_INTERNAL)}, {1, uint32(frameworkv1.Code_CODE_INTERNAL)}} {
		res := svc.Handle(context.Background(), s, request(gamev1.CommandCounterAdd, &gamev1.CounterAddRequest{Delta: tt.delta}))
		if res.Code != tt.code || len(res.Body) != 0 || res.Message != "" {
			t.Fatalf("delta %d: %v", tt.delta, res)
		}
	}
	another := session.New(2)
	login(t, svc, signer, another, 99)
	res := svc.Handle(context.Background(), another, request(gamev1.CommandCounterAdd, &gamev1.CounterAddRequest{Delta: 7}))
	var result gamev1.CounterAddResponse
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &result) != nil || result.Value != 7 {
		t.Fatal(res)
	}
	if err := dispatch.Register(r, gamev1.CommandPing, func(context.Context, *state.Player, *gamev1.PingRequest) (*gamev1.PingResponse, error) {
		return &gamev1.PingResponse{}, nil
	}); !errors.Is(err, dispatch.ErrFrozen) {
		t.Fatal(err)
	}
}

func TestRegisteredCounterCommandsRemainSerial(t *testing.T) {
	svc, signer := fixture(t)
	s := session.New(1)
	login(t, svc, signer, s, 42)
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			res := svc.Handle(context.Background(), s, request(uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: 1}))
			if res.Code != uint32(frameworkv1.Code_CODE_OK) {
				t.Errorf("%v", res)
			}
		})
	}
	wg.Wait()
	res := svc.Handle(context.Background(), s, request(uint32(gamev1.CommandCounterGet), nil))
	var result gamev1.CounterGetResponse
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &result) != nil || result.Value != 32 {
		t.Fatal(res)
	}
}
