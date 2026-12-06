package app

import (
	"context"
	"crypto/rand"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/bootstrap"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"pj0.local/server/gen/configdata"
	gamev1 "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/game/state"
	"pj0.local/server/internal/platform/config"
	"pj0.local/server/internal/projectmigration"
	"pj0.local/server/internal/storage/postgres"
	"pj0.local/server/models"
)

const testSetNickname uint32 = 0x0409001
const testReadNickname uint32 = 0x0409002
const testNicknameOperation = "test-nickname"

func TestPJ0BusinessUsesTablesAndEntities(t *testing.T) {
	databaseURL := os.Getenv("PJ0_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("设置 PJ0_TEST_DATABASE_URL 以使用独立 PostgreSQL 测试库")
	}
	admin, err := pgx.Connect(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	schema := pgx.Identifier{"pj0_profile_" + strings.ToLower(rand.Text())}.Sanitize()
	if _, err := admin.Exec(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		defer admin.Close(ctx)
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	databaseURL = u.String()
	if err := postgres.Migrate(t.Context(), databaseURL); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := projectmigration.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	pool.Close()

	registerTestRoutes := func(r *dispatch.Router[state.Player]) error {
		if err := dispatch.RegisterWrite(r, testSetNickname, func(ctx context.Context, p *state.Player, req *wrapperspb.StringValue) (*wrapperspb.BoolValue, error) {
			snapshot, ok := bootstrap.SnapshotFromContext[*configdata.Snapshot](ctx)
			if !ok {
				return nil, errors.New("config snapshot was not pinned")
			}
			item, ok := snapshot.LookupItem(1001)
			if !ok || item.Name == "" {
				return nil, errors.New("Item 1001 was not loaded")
			}
			profile, err := entity.Get[models.Role](p.Entities)
			if err != nil {
				return nil, err
			}
			profile.Nickname = req.Value
			return wrapperspb.Bool(true), nil
		}, func(*wrapperspb.StringValue) string { return testNicknameOperation }); err != nil {
			return err
		}
		return dispatch.RegisterRead(r, testReadNickname, func(_ context.Context, p *state.Player, _ *emptypb.Empty) (*wrapperspb.StringValue, error) {
			profile, err := entity.Get[models.Role](p.Entities)
			if err != nil {
				return nil, err
			}
			return wrapperspb.String(profile.Nickname), nil
		})
	}
	start := func() (func(uint64, uint32, []byte) *gamev1.Envelope, func()) {
		application, err := open(t.Context(), config.Config{DatabaseURL: databaseURL, ConfigDir: "../../../config/json"}, registerTestRoutes, func(o *player.Options[state.Player]) {
			o.Writeback = &player.WritebackOptions{Interval: 500 * time.Millisecond, BatchSize: 32, Timeout: 2 * time.Second}
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := application.Start(); err != nil {
			t.Fatal(err)
		}
		var once sync.Once
		stop := func() {
			once.Do(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := application.Shutdown(ctx); err != nil {
					t.Error(err)
				}
			})
		}
		t.Cleanup(stop)
		return testWebSocket(t, "ws://"+application.WebSocketAddr().String()+"/ws"), stop
	}
	login := func(send func(uint64, uint32, []byte) *gamev1.Envelope) {
		body, _ := proto.Marshal(&gamev1.QuickLoginRequest{Username: "普通资料"})
		if res := send(1, gamev1.CommandQuickLogin, body); res.Code != 0 {
			t.Fatal(res)
		}
	}
	send, stop := start()
	login(send)
	write, err := proto.Marshal(wrapperspb.String("狐狸"))
	if err != nil {
		t.Fatal(err)
	}
	if reply := send(2, testSetNickname, write); reply.Code != 0 {
		t.Fatal(reply)
	}
	if reply := send(3, testReadNickname, []byte{}); reply.Code != 0 {
		t.Fatal(reply)
	} else {
		got := new(wrapperspb.StringValue)
		if err := proto.Unmarshal(reply.Body, got); err != nil || got.Value != "狐狸" {
			t.Fatalf("立即读取昵称 %q, err %v", got.Value, err)
		}
	}
	checkPool, err := pgxpool.New(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	var before string
	if err := checkPool.QueryRow(t.Context(), `SELECT nickname FROM player_profiles WHERE realm_id=1 AND player_id=(SELECT player_id FROM pj0_accounts WHERE username='普通资料' AND NOT password_login)`).Scan(&before); err != pgx.ErrNoRows {
		t.Fatalf("延迟写入在刷盘前已出现在数据库: %q", before)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := checkPool.QueryRow(t.Context(), `SELECT nickname FROM player_profiles WHERE realm_id=1 AND player_id=(SELECT player_id FROM pj0_accounts WHERE username='普通资料' AND NOT password_login)`).Scan(&before)
		if err == nil {
			break
		}
		if err != pgx.ErrNoRows || time.Now().After(deadline) {
			t.Fatalf("定时写回未保存昵称: value=%q err=%v", before, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if before != "狐狸" {
		t.Fatalf("定时写回昵称 = %q", before)
	}
	checkPool.Close()
	stop()
	second, _ := start()
	login(second)
	if reply := second(2, testReadNickname, nil); reply.Code != 0 {
		t.Fatal(reply)
	} else {
		got := new(wrapperspb.StringValue)
		if err := proto.Unmarshal(reply.Body, got); err != nil || got.Value != "狐狸" {
			t.Fatalf("重启读取昵称 %q, err %v", got.Value, err)
		}
	}
	snapshot, err := configdata.LoadSnapshot(os.DirFS("../../../config/json"))
	if err != nil {
		t.Fatal(err)
	}
	var version string
	versionPool, err := pgxpool.New(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer versionPool.Close()
	if err := versionPool.QueryRow(t.Context(), `SELECT config_version FROM game_operations WHERE operation_id=$1`, testNicknameOperation).Scan(&version); err != nil || version != snapshot.Version() {
		t.Fatalf("operation config version=%q, want %q, err=%v", version, snapshot.Version(), err)
	}
}
