package player

import (
	"context"
	"encoding/json"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	generated "example.local/demo/gen/tables"
	"example.local/demo/internal/game/state"
	gametables "example.local/demo/internal/game/tables"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"google.golang.org/protobuf/proto"
)

func TestCommandPinsConfigurationSnapshot(t *testing.T) {
	manager, err := gamedata.New(generated.Load, generated.Default())
	if err != nil {
		t.Fatal(err)
	}
	original := manager.Current().Version()
	entered := make(chan struct{})
	release := make(chan struct{})
	r := new(dispatch.Router[state.Player])
	if err := dispatch.Register(r, gamev1.CommandPing, func(ctx context.Context, _ *state.Player, _ *gamev1.PingRequest) (*gamev1.PingResponse, error) {
		before := gametables.FromContext(ctx)
		close(entered)
		<-release
		if before.Version() != gametables.FromContext(ctx).Version() {
			t.Error("request changed configuration snapshot")
		}
		offer, _ := gametables.FromContext(ctx).Offers(1001)
		return &gamev1.PingResponse{ServerUnixMilli: offer.Price}, nil
	}); err != nil {
		t.Fatal(err)
	}
	signer, _ := auth.New([]byte(strings.Repeat("k", 32)), 1)
	svc, err := NewWithRouter(signer, actor.Options{MailboxSize: 64, MailboxBytes: 1024 * 1024, MaxKeys: 10}, slog.New(slog.NewTextHandler(io.Discard, nil)), r, WithTables(manager))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Drain(context.Background())
	s := session.New(1)
	login(t, svc, signer, s, 42)
	result := make(chan *frameworkv1.Envelope, 1)
	go func() {
		result <- svc.Handle(context.Background(), s, request(gamev1.CommandPing, &gamev1.PingRequest{}))
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("handler not entered")
	}
	// 使用发布包中的 schema 指纹不够重建包，读取本项目 schema 并通过统一 Build 重新生成。
	schemaBytes, err := os.ReadFile("../../configs/schema/game.json")
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	schema, err := gamedata.DecodeSchema(schemaBytes)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	pkg, err := gamedata.Parse(schema, generated.Default())
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	pkg.Tables["Offers"][0]["Price"] = json.RawMessage(`25`)
	next, err := gamedata.Build(schema, pkg.Tables)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	if err := manager.Reload(next); err != nil {
		close(release)
		t.Fatal(err)
	}
	close(release)
	res := <-result
	var body gamev1.PingResponse
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &body) != nil || body.ServerUnixMilli != 10 {
		t.Fatal(res)
	}
	if manager.Current().Version() == original {
		t.Fatal("reload did not publish new version")
	}
	offer, _ := manager.Current().Offers(1001)
	if offer.Price != 25 {
		t.Fatal(offer)
	}
}
