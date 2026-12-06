package playercmd

import (
	"context"
	"errors"
	"testing"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestScopeCopiesAndSeals(t *testing.T) {
	source := ownership.Key{RealmID: 3, PlayerID: 7}
	ctx, scope := NewScope(context.Background(), source, 32)
	body := wrapperspb.String("before")
	target := ownership.Key{RealmID: 4, PlayerID: 9}
	if err := DeferSubmit(ctx, target, InternalCommandMin, "client-op", body); err != nil {
		t.Fatal(err)
	}
	body.Value = "after"
	if err := DeferSubmit(ctx, target, InternalCommandMin, "second-op", wrapperspb.String("x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("second append: %v", err)
	}
	got := scope.Seal(true)
	if len(got) != 1 || got[0].Source != source || got[0].Target != target || got[0].OperationID != "client-op" {
		t.Fatalf("unexpected sealed messages: %#v", got)
	}
	want := mustMarshal(t, wrapperspb.String("before"))
	if string(got[0].Body) != string(want) {
		t.Fatalf("body changed after caller mutation: %v", got[0].Body)
	}
	if err := DeferSubmit(ctx, target, InternalCommandMin, "third-op", wrapperspb.String("x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("append after seal: %v", err)
	}
}

func TestScopeFailureSealDiscardsCommand(t *testing.T) {
	ctx, scope := NewScope(context.Background(), ownership.Key{RealmID: 1, PlayerID: 1}, 32)
	if err := DeferSubmit(ctx, ownership.Key{RealmID: 1, PlayerID: 2}, InternalCommandMin, "op", wrapperspb.String("x")); err != nil {
		t.Fatal(err)
	}
	if messages := scope.Seal(false); len(messages) != 0 {
		t.Fatalf("failed request produced effects: %#v", messages)
	}
}

func TestDeferSubmitRequiresFrameworkContext(t *testing.T) {
	err := DeferSubmit(context.Background(), ownership.Key{RealmID: 1, PlayerID: 2}, InternalCommandMin, "op", wrapperspb.String("x"))
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
}

func TestSourceDoesNotRequireSubmissionScope(t *testing.T) {
	want := ownership.Key{RealmID: 8, PlayerID: 13}
	ctx := WithSource(context.Background(), want)
	got, ok := Source(ctx)
	if !ok || got != want {
		t.Fatalf("source=%+v ok=%v", got, ok)
	}
	if err := DeferSubmit(ctx, ownership.Key{RealmID: 8, PlayerID: 21}, InternalCommandMin, "op", wrapperspb.String("x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("trusted source context alone must not permit command submission: %v", err)
	}
}

func TestScopeRejectsCommandOutsideInternalRange(t *testing.T) {
	ctx, _ := NewScope(context.Background(), ownership.Key{RealmID: 1, PlayerID: 1}, 32)
	for _, command := range []uint32{InternalCommandMin - 1, InternalCommandMax + 1, ^uint32(0)} {
		if err := DeferSubmit(ctx, ownership.Key{RealmID: 1, PlayerID: 2}, command, "op", wrapperspb.String("x")); !errors.Is(err, ErrInvalid) {
			t.Fatalf("command %08x got %v", command, err)
		}
	}
	ctxMax, _ := NewScope(context.Background(), ownership.Key{RealmID: 1, PlayerID: 1}, 32)
	if err := DeferSubmit(ctxMax, ownership.Key{RealmID: 1, PlayerID: 2}, InternalCommandMax, "op", wrapperspb.String("x")); err != nil {
		t.Fatalf("maximum internal command rejected: %v", err)
	}
}
