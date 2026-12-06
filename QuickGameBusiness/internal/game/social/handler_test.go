package social

import (
	"context"
	"errors"
	"math"
	"testing"

	gamev1 "example.local/demo/gen/client/v1"
	commandv1 "example.local/demo/gen/command/v1"
	"example.local/demo/internal/game/state"
	"example.local/demo/models"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"google.golang.org/protobuf/proto"
)

func TestLikeAcceptedAndApplied(t *testing.T) {
	source := ownership.Key{RealmID: 1, PlayerID: 10}
	target := ownership.Key{RealmID: 2, PlayerID: 20}
	ctx, scope := playercmd.NewScope(context.Background(), source, 1024)
	response, err := SocialLike(ctx, new(state.Player), &gamev1.SocialLikeRequest{RealmId: target.RealmID, PlayerId: target.PlayerID, OperationId: "like-1"})
	if err != nil || response == nil || !response.Accepted {
		t.Fatalf("submit response=%v err=%v", response, err)
	}
	messages := scope.Seal(true)
	if len(messages) != 1 || messages[0].Source != source || messages[0].Target != target || messages[0].Command != LikeReceivedCommand {
		t.Fatalf("unexpected queued command: %#v", messages)
	}
	var body commandv1.LikeReceived
	if err := proto.Unmarshal(messages[0].Body, &body); err != nil { // 确认内部载荷为空，来源只在可信信封中。
		t.Fatal(err)
	}
	session := socialSession(t)
	defer session.Close()
	player := &state.Player{Entities: session}
	if err := LikeReceived(playercmd.WithSource(context.Background(), source), player, &commandv1.LikeReceived{}); err != nil {
		t.Fatal(err)
	}
	got, err := entity.Get[models.Social](session)
	if err != nil || got.Likes != 1 {
		t.Fatalf("likes=%v err=%v", got, err)
	}
}

func TestLikeOperationReplay(t *testing.T) {
	source := ownership.Key{RealmID: 1, PlayerID: 10}
	target := ownership.Key{RealmID: 1, PlayerID: 20}
	first, scope := playercmd.NewScope(context.Background(), source, 1024)
	if _, err := SocialLike(first, new(state.Player), &gamev1.SocialLikeRequest{RealmId: target.RealmID, PlayerId: target.PlayerID, OperationId: "repeat-1"}); err != nil {
		t.Fatal(err)
	}
	a := scope.Seal(true)[0]
	second, scope := playercmd.NewScope(context.Background(), source, 1024)
	if _, err := SocialLike(second, new(state.Player), &gamev1.SocialLikeRequest{RealmId: target.RealmID, PlayerId: target.PlayerID, OperationId: "repeat-1"}); err != nil {
		t.Fatal(err)
	}
	b := scope.Seal(true)[0]
	aid, adigest, err := playercmd.Operation(a)
	if err != nil {
		t.Fatal(err)
	}
	bid, bdigest, err := playercmd.Operation(b)
	if err != nil || aid != bid || adigest != bdigest {
		t.Fatalf("replay operation identity differs: %q %q %v", aid, bid, err)
	}
	other, otherScope := playercmd.NewScope(context.Background(), source, 1024)
	if _, err := SocialLike(other, new(state.Player), &gamev1.SocialLikeRequest{RealmId: target.RealmID, PlayerId: target.PlayerID + 1, OperationId: "repeat-1"}); err != nil {
		t.Fatal(err)
	}
	c := otherScope.Seal(true)[0]
	cid, _, err := playercmd.Operation(c)
	if err != nil || cid == aid {
		t.Fatalf("same raw operation on a different target reused key: %q %q %v", aid, cid, err)
	}
}

func TestLikeOverflow(t *testing.T) {
	session := socialSession(t)
	defer session.Close()
	model, err := entity.Get[models.Social](session)
	if err != nil {
		t.Fatal(err)
	}
	model.Likes = math.MaxInt64
	player := &state.Player{Entities: session}
	err = LikeReceived(playercmd.WithSource(context.Background(), ownership.Key{RealmID: 1, PlayerID: 10}), player, &commandv1.LikeReceived{})
	if !errors.Is(err, playercmd.ErrBusinessRejected) {
		t.Fatalf("overflow error=%v want explicit permanent rejection", err)
	}
	if model.Likes != math.MaxInt64 {
		t.Fatalf("failed like published partial state: %d", model.Likes)
	}
}

func TestLikeReceivedEntityBackendErrorRemainsRetryable(t *testing.T) {
	transient := errors.New("temporary entity database failure")
	registry := new(entity.Registry)
	if err := models.RegisterEntities(registry); err != nil {
		t.Fatal(err)
	}
	session := entity.NewSession(context.Background(), registry, failingSocialEntities{err: transient}, false)
	defer session.Close()
	player := &state.Player{Entities: session}
	err := LikeReceived(playercmd.WithSource(context.Background(), ownership.Key{RealmID: 1, PlayerID: 10}), player, &commandv1.LikeReceived{})
	if !errors.Is(err, transient) {
		t.Fatalf("entity read error=%v want original retryable error", err)
	}
	if errors.Is(err, playercmd.ErrBusinessRejected) {
		t.Fatalf("temporary entity read error became permanent rejection: %v", err)
	}
}

func TestLikeReceivedRequiresTrustedSource(t *testing.T) {
	session := socialSession(t)
	defer session.Close()
	player := &state.Player{Entities: session}
	if err := LikeReceived(context.Background(), player, &commandv1.LikeReceived{}); err == nil {
		t.Fatal("internal command without trusted source was accepted")
	}
	model, err := entity.Get[models.Social](session)
	if err != nil || model.Likes != 0 {
		t.Fatalf("missing source changed model: likes=%v err=%v", model, err)
	}
}

func socialSession(t *testing.T) *entity.Session {
	t.Helper()
	registry := new(entity.Registry)
	if err := models.RegisterEntities(registry); err != nil {
		t.Fatal(err)
	}
	return entity.NewSession(context.Background(), registry, emptySocialEntities{}, false)
}

type emptySocialEntities struct{}

func (emptySocialEntities) Load(context.Context, entity.Schema) ([]byte, bool, error) {
	return nil, false, nil
}
func (emptySocialEntities) Save(context.Context, entity.Schema, []byte) error { return nil }

type failingSocialEntities struct{ err error }

func (b failingSocialEntities) Load(context.Context, entity.Schema) ([]byte, bool, error) {
	return nil, false, b.err
}
func (failingSocialEntities) Save(context.Context, entity.Schema, []byte) error { return nil }
