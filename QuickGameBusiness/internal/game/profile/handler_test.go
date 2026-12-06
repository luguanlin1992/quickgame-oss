package profile

import (
	"context"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"example.local/demo/models"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"testing"
)

func TestRenameGeneratedModel(t *testing.T) {
	r := new(entity.Registry)
	if err := models.RegisterEntities(r); err != nil {
		t.Fatal(err)
	}
	session := entity.NewSession(context.Background(), r, emptyEntities{}, false)
	defer session.Close()
	p := &state.Player{Entities: session}
	profile, err := entity.Get[models.Profile](session)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ProfileRename(context.Background(), p, &gamev1.ProfileRenameRequest{Nickname: "猫", OperationId: "rename-1"})
	if err != nil || got.Nickname != "猫" || profile.Nickname != "猫" {
		t.Fatal(got, err)
	}
	if _, err := ProfileRename(context.Background(), p, &gamev1.ProfileRenameRequest{Nickname: " "}); err == nil {
		t.Fatal("empty nickname")
	}
	if profile.Nickname != "猫" {
		t.Fatal("failed request changed model")
	}
}

type emptyEntities struct{}

func (emptyEntities) Load(context.Context, entity.Schema) ([]byte, bool, error) {
	return nil, false, nil
}
func (emptyEntities) Save(context.Context, entity.Schema, []byte) error { return nil }
