package player

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

const identityTestCommand uint32 = 1009001

func TestRequestIdentityUsesAuthenticatedSession(t *testing.T) {
	var got, prepareGot RequestIdentity
	entered := make(chan struct{})
	var cancelPrepared context.CancelFunc
	router := new(dispatch.Router[score])
	if err := dispatch.Register(router, identityTestCommand, func(ctx context.Context, _ *score, _ *wrapperspb.StringValue) (*wrapperspb.StringValue, error) {
		got, _ = IdentityFromContext(ctx)
		close(entered)
		<-ctx.Done()
		return wrapperspb.String(ctx.Err().Error()), nil
	}); err != nil {
		t.Fatal(err)
	}
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	owner := &ownerProbe{token: ownership.Token{NodeID: "local"}}
	svc, err := New(Options[score]{
		Authenticator: signer, Router: router, NewState: func(Key) *score { return new(score) },
		Store: newCommandStore(), MaxFrameBytes: 4096, Ownership: owner, NodeID: "local",
		PrepareContext: func(ctx context.Context, _ Key) (CommandContext, error) {
			prepareGot, _ = IdentityFromContext(ctx)
			derived, cancel := context.WithCancel(context.WithValue(ctx, identityContextTestKey{}, "prepared"))
			cancelPrepared = cancel
			return CommandContext{Context: derived}, nil
		},
		Runtime: actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 2},
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Drain(context.Background()) })
	sess := session.New(44)
	ticket, err := signer.Sign(44, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	login, _ := proto.Marshal(&fw.LoginRequest{Ticket: ticket})
	loginReply := svc.Handle(context.Background(), sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: 1, RequestId: 1, Body: login})
	if loginReply.Code != 0 {
		t.Fatalf("login failed: %v", loginReply)
	}
	b, _ := proto.Marshal(wrapperspb.String("forged realm/player/owner"))
	replyCh := make(chan *fw.Envelope, 1)
	go func() {
		replyCh <- svc.Handle(context.Background(), sess, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: identityTestCommand, RequestId: 2, Body: b})
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("handler did not start")
	}
	cancelPrepared()
	reply := <-replyCh
	if reply.Code != 0 {
		t.Fatalf("request failed: %v", reply)
	}
	authenticated, ok := sess.Identity()
	if !ok {
		t.Fatal("session identity missing")
	}
	want := RequestIdentity{Key: Key{RealmID: authenticated.RealmID, PlayerID: authenticated.PlayerID}, Owner: ownership.Token{NodeID: "local", Epoch: 1}, SessionID: sess.ID(), Generation: authenticated.Generation}
	if prepareGot != want {
		t.Fatalf("PrepareContext identity = %+v, want %+v", prepareGot, want)
	}
	if got != want {
		t.Fatalf("handler identity = %+v, want %+v", got, want)
	}
}

type identityContextTestKey struct{}

func TestRequestIdentityAbsentForInternalCommand(t *testing.T) {
	started := make(chan struct{})
	result := make(chan struct {
		identityPresent bool
		value           any
		err             error
	}, 1)
	store := newCommandStore()
	probe := &idleProbe{token: ownership.Token{NodeID: "local", Epoch: 1}, err: &ownership.OccupiedError{Token: ownership.Token{NodeID: "local", Epoch: 1}}}
	owner := &ownerProbe{token: ownership.Token{NodeID: "local"}, try: probe}
	router := new(dispatch.Router[score])
	if err := dispatch.RegisterWrite(router, testCommand, func(context.Context, *score, *wrapperspb.Int64Value) (*wrapperspb.Int64Value, error) {
		return wrapperspb.Int64(0), nil
	}, func(*wrapperspb.Int64Value) string { return "identity-context-client-op" }); err != nil {
		t.Fatal(err)
	}
	registry := playercmd.NewRegistry[score](1024)
	if err := playercmd.Register(registry, internalTestCommand, new(wrapperspb.Int64Value), func(ctx context.Context, _ *score, _ *wrapperspb.Int64Value) error {
		identity, present := IdentityFromContext(ctx)
		_ = identity
		close(started)
		<-ctx.Done()
		result <- struct {
			identityPresent bool
			value           any
			err             error
		}{present, ctx.Value(identityContextTestKey{}), ctx.Err()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(Options[score]{Authenticator: signer, Router: router, NewState: func(Key) *score { return new(score) }, Store: store, MaxFrameBytes: 4096, WritePolicy: func(uint32) persistence.Durability { return persistence.Deferred }, Ownership: owner, IdleOwnership: probe, NodeID: "local", Internal: registry, Runtime: actor.Options{MailboxSize: 8, MailboxBytes: 4096, MaxKeys: 4}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Drain(context.Background()) })
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	clientCtx := withRequestIdentity(context.WithValue(parent, identityContextTestKey{}, "preserved"), RequestIdentity{SessionID: 99})
	done := make(chan error, 1)
	key := Key{RealmID: 1, PlayerID: 77}
	go func() {
		done <- svc.ExecuteInternal(clientCtx, playercmd.Delivery{Message: validInternalMessage(key), Owner: ownership.Token{NodeID: "local", Epoch: 1}})
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("internal handler did not start")
	}
	cancel()
	observed := <-result
	if observed.identityPresent || observed.value != "preserved" || observed.err != context.Canceled {
		t.Fatalf("internal handler context identity=%v value=%v err=%v", observed.identityPresent, observed.value, observed.err)
	}
	if err := <-done; err != nil && !errors.Is(err, playercmd.ErrResultUnknown) {
		t.Fatalf("internal command failed unexpectedly: %v", err)
	}
}

func TestRequestIdentityRetainsCancellation(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := context.WithValue(parent, struct{}{}, "derived")
	identityCtx := withRequestIdentity(ctx, RequestIdentity{SessionID: 9})
	cancel()
	select {
	case <-identityCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("identity context lost parent cancellation")
	}
	if identityCtx.Err() != context.Canceled {
		t.Fatalf("identity context error = %v", identityCtx.Err())
	}
}
