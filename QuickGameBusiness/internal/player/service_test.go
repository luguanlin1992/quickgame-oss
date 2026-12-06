package player

import (
	"context"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"google.golang.org/protobuf/proto"
)

func fixture(t *testing.T) (*Service, *auth.Signer) {
	t.Helper()
	signer, _ := auth.New([]byte(strings.Repeat("k", 32)), 1)
	service, err := New(signer, actor.Options{MailboxSize: 64, MailboxBytes: 1024 * 1024, MaxKeys: 100}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Drain(context.Background()) })
	return service, signer
}

func request(cmd uint32, body proto.Message) *frameworkv1.Envelope {
	data, _ := proto.Marshal(body)
	return &frameworkv1.Envelope{ProtocolVersion: 1, Command: cmd, RequestId: 1, Kind: frameworkv1.Kind_KIND_REQUEST, Body: data}
}

func login(t *testing.T, svc *Service, signer *auth.Signer, s *session.Session, playerID int64) {
	t.Helper()
	token, _ := signer.Sign(playerID, time.Now(), time.Minute)
	res := svc.Handle(context.Background(), s, request(uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token}))
	if res.Code != uint32(frameworkv1.Code_CODE_OK) {
		t.Fatalf("login: %v", res)
	}
}

func TestAuthenticationAndCounterIsolation(t *testing.T) {
	svc, signer := fixture(t)
	s := session.New(1)
	res := svc.Handle(context.Background(), s, request(uint32(gamev1.CommandCounterGet), &gamev1.CounterGetRequest{}))
	if res.Code != uint32(frameworkv1.Code_CODE_UNAUTHENTICATED) {
		t.Fatalf("%v", res)
	}
	login(t, svc, signer, s, 42)
	res = svc.Handle(context.Background(), s, request(uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: 7}))
	var added gamev1.CounterAddResponse
	var count gamev1.CounterGetResponse
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &added) != nil || added.Value != 7 {
		t.Fatalf("%v", res)
	}
	another := session.New(2)
	login(t, svc, signer, another, 99)
	res = svc.Handle(context.Background(), another, request(uint32(gamev1.CommandCounterGet), &gamev1.CounterGetRequest{}))
	if proto.Unmarshal(res.Body, &count) != nil || count.Value != 0 {
		t.Fatal("shared player state")
	}
	res = svc.Handle(context.Background(), s, request(uint32(gamev1.CommandPing), &gamev1.PingRequest{}))
	if res.Code != uint32(frameworkv1.Code_CODE_OK) {
		t.Fatalf("%v", res)
	}
}

func TestNewSessionReplacesOldSessionWithoutResettingState(t *testing.T) {
	svc, signer := fixture(t)
	old := session.New(1)
	fresh := session.New(2)
	login(t, svc, signer, old, 42)
	svc.Handle(context.Background(), old, request(uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: 5}))
	login(t, svc, signer, fresh, 42)
	res := svc.Handle(context.Background(), old, request(uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: 50}))
	if res.Code != uint32(frameworkv1.Code_CODE_SESSION_REPLACED) {
		t.Fatalf("%v", res)
	}
	res = svc.Handle(context.Background(), fresh, request(uint32(gamev1.CommandCounterGet), &gamev1.CounterGetRequest{}))
	var count gamev1.CounterGetResponse
	if proto.Unmarshal(res.Body, &count) != nil || count.Value != 5 {
		t.Fatalf("%v", res)
	}
}

func TestRejectInvalidPlayerCommands(t *testing.T) {
	svc, signer := fixture(t)
	s := session.New(1)
	login(t, svc, signer, s, 42)
	for _, tt := range []struct {
		req  *frameworkv1.Envelope
		code uint32
	}{
		{request(999, nil), uint32(frameworkv1.Code_CODE_UNKNOWN_COMMAND)},
		{request(uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: 0}), uint32(frameworkv1.Code_CODE_BAD_REQUEST)},
		{request(uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: 1000001}), uint32(frameworkv1.Code_CODE_BAD_REQUEST)},
		{request(uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{}), uint32(frameworkv1.Code_CODE_BAD_REQUEST)},
	} {
		if got := svc.Handle(context.Background(), s, tt.req); got.Code != tt.code {
			t.Fatalf("got %v want %v", got, tt.code)
		}
	}
	malformed := request(uint32(gamev1.CommandCounterAdd), nil)
	malformed.Body = []byte{255}
	if got := svc.Handle(context.Background(), s, malformed); got.Code != uint32(frameworkv1.Code_CODE_BAD_REQUEST) {
		t.Fatalf("%v", got)
	}
	if got := svc.Handle(context.Background(), session.New(9), request(uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: "bad"})); got.Code != uint32(frameworkv1.Code_CODE_UNAUTHENTICATED) {
		t.Fatalf("%v", got)
	}
}

func TestCounterResetExtension(t *testing.T) {
	svc, signer := fixture(t)
	s := session.New(1)
	login(t, svc, signer, s, 42)
	svc.Handle(context.Background(), s, request(uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: 7}))
	res := svc.Handle(context.Background(), s, request(uint32(gamev1.CommandCounterReset), &gamev1.CounterResetRequest{}))
	var reset gamev1.CounterResetResponse
	var count gamev1.CounterGetResponse
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &reset) != nil || reset.Value != 0 {
		t.Fatalf("reset: %v", res)
	}
	res = svc.Handle(context.Background(), s, request(uint32(gamev1.CommandCounterGet), &gamev1.CounterGetRequest{}))
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &count) != nil || count.Value != 0 {
		t.Fatalf("get: %v", res)
	}
	fresh := session.New(2)
	login(t, svc, signer, fresh, 42)
	svc.Handle(context.Background(), fresh, request(uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: 9}))
	if res = svc.Handle(context.Background(), s, request(uint32(gamev1.CommandCounterReset), &gamev1.CounterResetRequest{})); res.Code != uint32(frameworkv1.Code_CODE_SESSION_REPLACED) {
		t.Fatal(res)
	}
	res = svc.Handle(context.Background(), fresh, request(uint32(gamev1.CommandCounterGet), nil))
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &count) != nil || count.Value != 9 {
		t.Fatal(res)
	}
}
