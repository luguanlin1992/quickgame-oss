package app

import (
	"context"
	"crypto/rand"
	gamev1 "example.local/demo/gen/client/v1"
	generated "example.local/demo/gen/tables"
	"example.local/demo/internal/storage/postgres"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"google.golang.org/protobuf/proto"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPurchasePersistsAcrossRestart(t *testing.T) {
	databaseURL := os.Getenv("GAME_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("requires GAME_TEST_DATABASE_URL")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, strings.TrimSpace(databaseURL))
	if err != nil {
		t.Fatal("database config failed")
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("game_app_test_%x", random)
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	dbconfig, err := pgxpool.ParseConfig(strings.TrimSpace(databaseURL))
	if err != nil {
		t.Fatal("database config failed")
	}
	dbconfig.ConnConfig.RuntimeParams["search_path"] = name
	pool, err := pgxpool.NewWithConfig(ctx, dbconfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, err := admin.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{name}.Sanitize()+" CASCADE")
		if err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	if err := postgres.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := postgres.New(pool).InitPlayer(ctx, persistence.Key{RealmID: 1, PlayerID: 42}, 1000); err != nil {
		t.Fatal(err)
	}
	cfg := settings(t)
	// ConnString 保留解析时的原始字符串，不包含之后修改的 RuntimeParams。
	u, err := url.Parse(strings.TrimSpace(databaseURL))
	if err != nil {
		t.Fatal("invalid test database URL")
	}
	params := u.Query()
	params.Set("search_path", name)
	u.RawQuery = params.Encode()
	cfg.DatabaseURL = u.String()
	start := func() (*App, net.Conn) {
		t.Helper()
		a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { stop, cancel := context.WithTimeout(ctx, 3*time.Second); defer cancel(); _ = a.Shutdown(stop) })
		c, err := net.Dial("tcp", a.TCPAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		signer, _ := auth.New([]byte(cfg.AuthKey), 1)
		token, _ := signer.Sign(42, time.Now(), time.Minute)
		if res := exchange(t, c, 1, uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token}); res.Code != uint32(frameworkv1.Code_CODE_OK) {
			t.Fatal(res)
		}
		return a, c
	}
	a, conn := start()
	// 第二个真实 TCP 实例使用相同库与认证密钥接管同一玩家。
	renameReq := &gamev1.ProfileRenameRequest{OperationId: "rename-1", Nickname: "跨实例玩家"}
	rename := exchange(t, conn, 2, uint32(gamev1.CommandProfileRename), renameReq)
	if rename.Code != uint32(frameworkv1.Code_CODE_OK) {
		t.Fatal(rename)
	}
	// 普通资料修改默认延迟；跨节点强制接管前显式触发保存，验证已保存数据恢复。
	if err := a.players.FlushDue(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	_, second := start()
	if rejected := exchange(t, conn, 3, uint32(gamev1.CommandShopBuy), &gamev1.ShopBuyRequest{OperationId: "stale", OfferId: 1001, Quantity: 1}); rejected.Code != uint32(frameworkv1.Code_CODE_SESSION_REPLACED) {
		t.Fatal("old owner wrote", rejected)
	}
	if rejected := exchange(t, conn, 4, uint32(gamev1.CommandPing), &gamev1.PingRequest{}); rejected.Code != uint32(frameworkv1.Code_CODE_SESSION_REPLACED) {
		t.Fatal("old owner transient ran", rejected)
	}
	stopOld, cancelOld := context.WithTimeout(ctx, 3*time.Second)
	if err := a.Shutdown(stopOld); err != nil {
		t.Fatal(err)
	}
	cancelOld()
	conn.Close()
	// 旧实例的停机释放不能清掉新实例归属。
	profile := exchange(t, second, 2, uint32(gamev1.CommandProfileGet), &gamev1.ProfileGetRequest{})
	var currentProfile gamev1.ProfileGetResponse
	if profile.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(profile.Body, &currentProfile) != nil || currentProfile.Nickname != "跨实例玩家" {
		t.Fatal("profile migration failed", profile)
	}
	second.Close()
	// 再连接第三个实例，验证已保存的资料操作可以跨 owner 重放。
	a, conn = start()
	replayedRename := exchange(t, conn, 2, uint32(gamev1.CommandProfileRename), renameReq)
	if replayedRename.Code != uint32(frameworkv1.Code_CODE_OK) || string(replayedRename.Body) != string(rename.Body) {
		t.Fatal("rename replay failed", replayedRename)
	}
	req := &gamev1.ShopBuyRequest{OperationId: "purchase-1", OfferId: 1001, Quantity: 2}
	first := exchange(t, conn, 3, uint32(gamev1.CommandShopBuy), req)
	var bought gamev1.ShopBuyResponse
	if first.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(first.Body, &bought) != nil || bought.Balance != 980 || bought.ItemCount != 2 {
		t.Fatalf("purchase %v / %v", first, &bought)
	}
	// 成功响应和后续读请求看到内存余额，但扫描前业务表仍保留旧值。
	var persistedCoins int64
	if err := pool.QueryRow(ctx, "SELECT coins FROM game_players WHERE realm_id=1 AND player_id='42'").Scan(&persistedCoins); err != nil || persistedCoins != 1000 {
		t.Fatal("purchase saved before scan", persistedCoins, err)
	}
	live := exchange(t, conn, 4, uint32(gamev1.CommandAssetsGet), &gamev1.AssetsGetRequest{})
	var liveAssets gamev1.AssetsGetResponse
	if live.Code != 0 || proto.Unmarshal(live.Body, &liveAssets) != nil || liveAssets.Balance != 980 {
		t.Fatal("read missed cached purchase", live)
	}
	// 扣款后背包容量校验失败，整笔回滚。
	full := exchange(t, conn, 5, uint32(gamev1.CommandShopBuy), &gamev1.ShopBuyRequest{OperationId: "full", OfferId: 1001, Quantity: 98})
	if full.Code != uint32(gamev1.Code_CODE_INVENTORY_FULL) {
		t.Fatal(full)
	}
	// 离线回收释放归属；同一进程重建 actor 后资产与幂等结果仍完整。
	conn.Close()
	deadline := time.Now().Add(time.Second)
	for a.TransportStats().Connections != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if a.TransportStats().Connections != 0 {
		t.Fatal("connection did not close")
	}
	if err = a.players.Sweep(ctx, time.Now().Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if a.players.Stats().Keys != 0 {
		t.Fatal("persistent actor not reclaimed")
	}
	var ownerNode string
	if err = pool.QueryRow(ctx, "SELECT owner_node FROM game_players WHERE realm_id=1 AND player_id='42'").Scan(&ownerNode); err != nil || ownerNode != "" {
		t.Fatal("owner not released", err)
	}
	conn, err = net.Dial("tcp", a.TCPAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	signer, _ := auth.New([]byte(cfg.AuthKey), 1)
	ticket, _ := signer.Sign(42, time.Now(), time.Minute)
	if res := exchange(t, conn, 1, uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: ticket}); res.Code != uint32(frameworkv1.Code_CODE_OK) {
		t.Fatal(res)
	}
	if replay := exchange(t, conn, 2, uint32(gamev1.CommandShopBuy), req); replay.Code != uint32(frameworkv1.Code_CODE_OK) || string(replay.Body) != string(first.Body) {
		t.Fatal("reclaimed actor lost replay", replay)
	}
	// 制造新脏资料，验证停服本身保存，而不是依赖之前的离线回收。
	if renamed := exchange(t, conn, 3, uint32(gamev1.CommandProfileRename), &gamev1.ProfileRenameRequest{OperationId: "shutdown-rename", Nickname: "停服保存"}); renamed.Code != 0 {
		t.Fatal(renamed)
	}
	stop, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := a.Shutdown(stop); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	var savedName string
	if err := pool.QueryRow(ctx, "SELECT nickname FROM player_profiles WHERE realm_id=1 AND player_id='42'").Scan(&savedName); err != nil || savedName != "停服保存" {
		t.Fatal("shutdown did not flush", savedName, err)
	}
	// 重启时商品已下架，已提交操作仍须重放，不能再走购买规则。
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
	pkg.Tables["Offers"] = []gamedata.Row{}
	changed, err := gamedata.Build(schema, pkg.Tables)
	if err != nil {
		t.Fatal(err)
	}
	cfg.GameDataFile = filepath.Join(t.TempDir(), "changed.json")
	if err := os.WriteFile(cfg.GameDataFile, changed, 0600); err != nil {
		t.Fatal(err)
	}
	_, conn = start()
	replay := exchange(t, conn, 2, uint32(gamev1.CommandShopBuy), req)
	if replay.Code != uint32(frameworkv1.Code_CODE_OK) || string(replay.Body) != string(first.Body) {
		t.Fatalf("replay: %v", replay)
	}
	conflict := exchange(t, conn, 3, uint32(gamev1.CommandShopBuy), &gamev1.ShopBuyRequest{OperationId: "purchase-1", OfferId: 1001, Quantity: 3})
	if conflict.Code != uint32(frameworkv1.Code_CODE_OPERATION_CONFLICT) {
		t.Fatal(conflict)
	}
	res := exchange(t, conn, 4, uint32(gamev1.CommandAssetsGet), &gamev1.AssetsGetRequest{})
	var assets gamev1.AssetsGetResponse
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &assets) != nil || assets.Balance != 980 || len(assets.Items) != 1 || assets.Items[0].Quantity != 2 {
		t.Fatalf("assets: %v / %v", res, &assets)
	}
	if res := exchange(t, conn, 5, uint32(gamev1.CommandShopGet), &gamev1.ShopGetRequest{OfferId: 1001}); res.Code != uint32(gamev1.Code_CODE_NOT_FOUND) {
		t.Fatal("offer not removed", res)
	}
}
