package app

import (
	"context"
	"encoding/json"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	generated "example.local/demo/gen/tables"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"google.golang.org/protobuf/proto"
)

func TestConfigurationReloadThroughTCP(t *testing.T) {
	t.Run("legacy", func(t *testing.T) { testConfigurationReloadThroughTCP(t, false) })
	t.Run("separate_tables", func(t *testing.T) { testConfigurationReloadThroughTCP(t, true) })
}

func testConfigurationReloadThroughTCP(t *testing.T, separate bool) {
	cfg := settings(t)
	dist := t.TempDir()
	initialDir, writeDir := dist, dist
	name := "game.json"
	selectRelease := func(dir string) {
		t.Helper()
		next := filepath.Join(dist, "next")
		if err := os.Symlink(filepath.Base(dir), next); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, filepath.Join(dist, "current")); err != nil {
			t.Fatal(err)
		}
	}
	if separate {
		name = gamedata.ManifestName
		initialDir = filepath.Join(dist, "v1")
		writeDir = initialDir
		cfg.GameDataFile = filepath.Join(dist, "current", name)
		selectRelease(initialDir)
	} else {
		cfg.GameDataFile = filepath.Join(dist, name)
	}
	write := func(data []byte, publish bool) {
		t.Helper()
		if err := os.MkdirAll(writeDir, 0755); err != nil {
			t.Fatal(err)
		}
		if separate && json.Valid(data) {
			var pkg gamedata.Package
			if err := json.Unmarshal(data, &pkg); err != nil {
				t.Fatal(err)
			}
			for name, rows := range pkg.Tables {
				table, err := json.Marshal(rows)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(writeDir, name+".json"), table, 0644); err != nil {
					t.Fatal(err)
				}
			}
			if !publish {
				return
			}
			index, err := json.Marshal(map[string]any{
				"format": 2, "schema": pkg.Schema, "version": pkg.Version,
				"tables": []string{"BattleRules", "Items", "Offers"},
			})
			if err != nil {
				t.Fatal(err)
			}
			data = index
		}
		if err := os.WriteFile(filepath.Join(writeDir, name), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	initialData := generated.Default()
	write(initialData, true)
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = a.Shutdown(ctx)
	}()
	conn, err := net.Dial("tcp", a.TCPAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	signer, _ := auth.New([]byte(cfg.AuthKey), cfg.RealmID)
	token, _ := signer.Sign(42, time.Now(), time.Minute)
	if res := exchange(t, conn, 1, uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token}); res.Code != uint32(frameworkv1.Code_CODE_OK) {
		t.Fatal(res)
	}
	id := uint64(1)
	query := func(want int64) string {
		t.Helper()
		id++
		res := exchange(t, conn, id, uint32(gamev1.CommandShopGet), &gamev1.ShopGetRequest{OfferId: 1001})
		var body gamev1.ShopGetResponse
		if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &body) != nil || body.Price != want || body.ItemName != "生命药水" || body.ConfigVersion == "" {
			t.Fatalf("shop: %v / %v", res, &body)
		}
		return body.ConfigVersion
	}
	old := query(10)
	if separate {
		if err := os.Remove(filepath.Join(filepath.Dir(cfg.GameDataFile), "Items.json")); err != nil {
			t.Fatal(err)
		}
	} else {
		write([]byte("broken"), true)
	}
	if err := a.ReloadGameData(); err == nil {
		t.Fatal("invalid package accepted")
	}
	if query(10) != old {
		t.Fatal("failed reload changed version")
	}
	raw, err := os.ReadFile("../../configs/schema/game.json")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := gamedata.DecodeSchema(raw)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := gamedata.Parse(schema, generated.Default())
	if err != nil {
		t.Fatal(err)
	}
	pkg.Tables["Offers"][0]["Price"] = json.RawMessage(`25`)
	data, err := gamedata.Build(schema, pkg.Tables)
	if err != nil {
		t.Fatal(err)
	}
	if separate {
		write(data, false)
		if err := a.ReloadGameData(); err == nil || query(10) != old {
			t.Fatal("reloaded changed tables with the previous manifest")
		}
		write(initialData, true)
		writeDir = filepath.Join(dist, "v2")
	}
	write(data, true)
	if separate {
		selectRelease(writeDir)
	}
	if err := a.ReloadGameData(); err != nil {
		t.Fatal(err)
	}
	if query(25) == old {
		t.Fatal("version unchanged")
	}
	pkg.Tables["Offers"] = []gamedata.Row{}
	data, err = gamedata.Build(schema, pkg.Tables)
	if err != nil {
		t.Fatal(err)
	}
	write(data, true)
	if err := a.ReloadGameData(); err != nil {
		t.Fatal(err)
	}
	id++
	res := exchange(t, conn, id, uint32(gamev1.CommandShopGet), &gamev1.ShopGetRequest{OfferId: 1001})
	if res.Code != uint32(gamev1.Code_CODE_NOT_FOUND) {
		t.Fatal("deleted offer survived", res)
	}
	if separate {
		selectRelease(initialDir)
		if err := a.ReloadGameData(); err != nil || query(10) != old {
			t.Fatalf("rollback did not restore original version: %v", err)
		}
	}
}
func TestRejectInvalidInitialConfiguration(t *testing.T) {
	cfg := settings(t)
	cfg.GameDataFile = filepath.Join(t.TempDir(), "missing.json")
	if _, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Fatal("missing explicit package silently replaced by embedded sample")
	}
}
