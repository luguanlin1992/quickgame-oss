package notification

import (
	"context"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
	"testing"
)

func TestDeferredScopeOwnershipLimitsAndSeal(t *testing.T) {
	r := NewRegistry(64)
	r.Register(testPushCommand, &wrapperspb.StringValue{})
	r.Freeze()
	key := ownership.Key{RealmID: 1, PlayerID: 2}
	ctx, scope := NewScope(context.Background(), r, 1, 64)
	p := wrapperspb.String("before")
	if err := Defer(ctx, key, testPushCommand, p); err != nil {
		t.Fatal(err)
	}
	p.Value = "after"
	if err := Defer(ctx, key, testPushCommand, p); !errors.Is(err, ErrEffectLimit) {
		t.Fatal(err)
	}
	effects := scope.Seal(true)
	if len(effects) != 1 {
		t.Fatal(effects)
	}
	var got wrapperspb.StringValue
	proto.Unmarshal(effects[0].Message.Body, &got)
	if got.Value != "before" {
		t.Fatal(got.Value)
	}
	if err := Defer(ctx, key, testPushCommand, p); !errors.Is(err, ErrInHandler) {
		t.Fatal(err)
	}
	if len(scope.Seal(true)) != 0 {
		t.Fatal("sealed twice")
	}
	ctx, scope = NewScope(context.Background(), r, 1, 64)
	Defer(ctx, key, testPushCommand, p)
	if len(scope.Seal(false)) != 0 {
		t.Fatal("rollback emitted effect")
	}
}
