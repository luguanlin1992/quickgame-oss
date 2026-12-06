package app

import (
	"context"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/platform/config"
	"example.local/demo/internal/storage/postgres"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"google.golang.org/protobuf/proto"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func pushSettings(t *testing.T) config.Config {
	t.Helper()
	dbURL := os.Getenv("GAME_TEST_DATABASE_URL")
	endpoint := os.Getenv("GAME_TEST_ETCD_ENDPOINTS")
	if dbURL == "" || endpoint == "" {
		t.Skip("requires PostgreSQL and etcd")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal("database configuration")
	}
	name := fmt.Sprintf("push_test_%d", time.Now().UnixNano())
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, e := admin.Exec(context.Background(), "DROP SCHEMA "+pgx.Identifier{name}.Sanitize()+" CASCADE")
		if e != nil {
			t.Error(e)
		}
		admin.Close()
	})
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal("database URL")
	}
	q := u.Query()
	q.Set("search_path", name)
	u.RawQuery = q.Encode()
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal("database pool")
	}
	if err = postgres.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	pool.Close()
	cfg := settings(t)
	cfg.DatabaseURL = u.String()
	cfg.Push = config.PushConfig{Endpoints: []string{endpoint}, Namespace: "test/" + name, RPCKey: strings.Repeat("p", 32), LeaseTTL: 5, Timeout: time.Second, MaxInFlight: 8, MaxMessages: 16, MaxBytes: 256 << 10}
	return cfg
}
func startPushApp(t *testing.T, cfg config.Config) *App {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	cfg.Push.RPCAddr = addr
	cfg.Push.RPCAdvertise = "http://" + addr
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		if err := a.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	return a
}
func pushLogin(t *testing.T, a *App, id int64) net.Conn {
	t.Helper()
	signer, _ := auth.New([]byte(a.cfg.AuthKey), a.cfg.RealmID)
	ticket, _ := signer.Sign(id, time.Now(), time.Minute)
	c, err := net.Dial("tcp", a.TCPAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	res := exchange(t, c, 1, uint32(gamev1.Command_COMMAND_LOGIN), &fw.LoginRequest{Ticket: ticket, AcceptPush: true})
	var body fw.LoginResponse
	if res.Code != 0 || proto.Unmarshal(res.Body, &body) != nil || !body.PushEnabled {
		t.Fatal(res, &body)
	}
	exchange(t, c, 2, uint32(gamev1.CommandPing), &gamev1.PingRequest{})
	return c
}
func readNotice(t *testing.T, c net.Conn, want string) {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	res, err := wire.Read(c, 256<<10)
	if err != nil {
		t.Fatal(err)
	}
	var notice gamev1.NoticePush
	if res.Kind != fw.Kind_KIND_PUSH || res.RequestId != 0 || res.Command != uint32(gamev1.PushCommand_PUSH_NOTICE) || proto.Unmarshal(res.Body, &notice) != nil || notice.Text != want {
		t.Fatal(res, &notice)
	}
}
func TestCrossNodePushAndRelogin(t *testing.T) {
	cfg := pushSettings(t)
	a := startPushApp(t, cfg)
	b := startPushApp(t, cfg)
	ca := pushLogin(t, a, 41)
	cb := pushLogin(t, b, 42)
	ctx := context.Background()
	key := ownership.Key{RealmID: 1, PlayerID: 42}
	if err := a.Send(ctx, key, uint32(gamev1.PushCommand_PUSH_NOTICE), &gamev1.NoticePush{Text: "background"}); err != nil {
		t.Fatal(err)
	}
	readNotice(t, cb, "background")
	res := exchange(t, ca, 3, uint32(gamev1.CommandNotifySend), &gamev1.NotifySendRequest{RealmId: 1, PlayerId: 42, Text: "from A"})
	if res.Code != 0 {
		t.Fatal(res)
	}
	readNotice(t, cb, "from A")
	// 先把旧归属发布到目录，再在另一节点登录，验证陈旧路由安全刷新。
	if err := b.players.ReconcileRoutes(ctx, 32); err != nil {
		t.Fatal(err)
	}
	newer := pushLogin(t, a, 42)
	cb.Close()
	if err := b.Send(ctx, key, uint32(gamev1.PushCommand_PUSH_NOTICE), &gamev1.NoticePush{Text: "after move"}); err != nil {
		t.Fatal(err)
	}
	readNotice(t, newer, "after move")
}

func TestDelayedPublisherCannotRecreateStaleRoute(t *testing.T) {
	cfg := pushSettings(t)
	a := startPushApp(t, cfg)
	b := startPushApp(t, cfg)
	_ = pushLogin(t, a, 42)
	ctx := context.Background()
	key := ownership.Key{RealmID: 1, PlayerID: 42}
	old, err := a.push.owner.Lookup(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	route := discovery.Route{Key: key, Owner: old}
	if err := a.players.ReconcileRoutes(ctx, 32); err != nil {
		t.Fatal(err)
	}
	if err := a.push.directory.Remove(ctx, route); err != nil {
		t.Fatal(err)
	}
	_ = pushLogin(t, b, 42)
	called := false
	_, err = a.push.owner.Guard(ctx, key, old, func() ([]byte, error) { called = true; return nil, a.push.directory.Publish(ctx, route) })
	if !errors.Is(err, ownership.ErrLost) || called {
		t.Fatal("old owner published", called, err)
	}
	got, err := a.push.directory.Route(ctx, key)
	if err == nil && got.Owner == old {
		t.Fatal("stale route recreated")
	}
	if err != nil && !errors.Is(err, discovery.ErrNotFound) {
		t.Fatal(err)
	}
}
func TestPushStartupFailureCleansResources(t *testing.T) {
	cfg := pushSettings(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg.Push.RPCAddr = ln.Addr().String()
	cfg.Push.RPCAdvertise = "http://" + ln.Addr().String()
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Start(); err == nil {
		t.Fatal("occupied RPC port accepted")
	}
	select {
	case <-a.closed:
	case <-time.After(time.Second):
		t.Fatal("failed startup leaked resources")
	}
}
func TestLegacySessionRejectsPush(t *testing.T) {
	cfg := pushSettings(t)
	a := startPushApp(t, cfg)
	signer, _ := auth.New([]byte(cfg.AuthKey), cfg.RealmID)
	ticket, _ := signer.Sign(42, time.Now(), time.Minute)
	c, err := net.Dial("tcp", a.TCPAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	exchange(t, c, 1, uint32(gamev1.Command_COMMAND_LOGIN), &fw.LoginRequest{Ticket: ticket})
	exchange(t, c, 2, uint32(gamev1.CommandPing), &gamev1.PingRequest{})
	if err := a.Send(context.Background(), ownership.Key{RealmID: 1, PlayerID: 42}, uint32(gamev1.PushCommand_PUSH_NOTICE), &gamev1.NoticePush{Text: "legacy"}); !errors.Is(err, notification.ErrUnsupported) {
		t.Fatal(err)
	}
	exchange(t, c, 3, uint32(gamev1.CommandPing), &gamev1.PingRequest{})
}
