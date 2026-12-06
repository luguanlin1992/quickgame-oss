package app

import (
	"context"
	"encoding/json"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/platform/config"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"google.golang.org/protobuf/proto"
)

func settings(t *testing.T) config.Config {
	t.Helper()
	t.Setenv("GAME_DATABASE_URL", "")
	t.Setenv("GAME_DATA_FILE", "")
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("k", 32))
	t.Setenv("GAME_TCP_ADDR", "127.0.0.1:0")
	t.Setenv("GAME_HTTP_ADDR", "127.0.0.1:0")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func exchange(t *testing.T, c net.Conn, id uint64, cmd uint32, msg proto.Message) *frameworkv1.Envelope {
	t.Helper()
	body, err := proto.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if err := wire.Write(c, &frameworkv1.Envelope{ProtocolVersion: 1, Command: cmd, RequestId: id, Kind: frameworkv1.Kind_KIND_REQUEST, Body: body}, 256*1024); err != nil {
		t.Fatal(err)
	}
	res, err := wire.Read(c, 256*1024)
	if err != nil {
		t.Fatal(err)
	}
	if res.RequestId != id || res.Command != cmd || res.Kind != frameworkv1.Kind_KIND_RESPONSE {
		t.Fatalf("bad correlation: %v", res)
	}
	return res
}

func TestEndToEndLoginReconnectAndShutdown(t *testing.T) {
	cfg := settings(t)
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = a.Shutdown(ctx)
	})
	signer, _ := auth.New([]byte(cfg.AuthKey), cfg.RealmID)
	token, _ := signer.Sign(42, time.Now(), time.Minute)
	old, err := net.Dial("tcp", a.TCPAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if res := exchange(t, old, 1, uint32(gamev1.CommandCounterGet), &gamev1.CounterGetRequest{}); res.Code != uint32(frameworkv1.Code_CODE_UNAUTHENTICATED) {
		t.Fatalf("%v", res)
	}
	if res := exchange(t, old, 2, uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token}); res.Code != uint32(frameworkv1.Code_CODE_OK) {
		t.Fatalf("%v", res)
	}
	res := exchange(t, old, 3, uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: 7})
	var added gamev1.CounterAddResponse
	var counter gamev1.CounterGetResponse
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &added) != nil || added.Value != 7 {
		t.Fatalf("%v", res)
	}
	fresh, err := net.Dial("tcp", a.TCPAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if res := exchange(t, fresh, 1, uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token}); res.Code != uint32(frameworkv1.Code_CODE_OK) {
		t.Fatalf("%v", res)
	}
	if res := exchange(t, old, 4, uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: 70}); res.Code != uint32(frameworkv1.Code_CODE_SESSION_REPLACED) {
		t.Fatalf("%v", res)
	}
	old.Close()
	res = exchange(t, fresh, 2, uint32(gamev1.CommandCounterGet), &gamev1.CounterGetRequest{})
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &counter) != nil || counter.Value != 7 {
		t.Fatalf("%v", res)
	}
	res = exchange(t, fresh, 3, uint32(gamev1.CommandCounterReset), &gamev1.CounterResetRequest{})
	var reset gamev1.CounterResetResponse
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &reset) != nil || reset.Value != 0 {
		t.Fatalf("reset: %v", res)
	}
	res = exchange(t, fresh, 4, uint32(gamev1.CommandCounterGet), &gamev1.CounterGetRequest{})
	if res.Code != uint32(frameworkv1.Code_CODE_OK) || proto.Unmarshal(res.Body, &counter) != nil || counter.Value != 0 {
		t.Fatalf("get after reset: %v", res)
	}
	adminTransport := http.DefaultTransport.(*http.Transport).Clone()
	if res := exchange(t, fresh, 5, uint32(gamev1.CommandAssetsGet), &gamev1.AssetsGetRequest{}); res.Code != uint32(frameworkv1.Code_CODE_STORAGE_UNAVAILABLE) {
		t.Fatalf("missing database: %v", res)
	}
	t.Cleanup(adminTransport.CloseIdleConnections)
	client := &http.Client{Timeout: time.Second, Transport: adminTransport}
	for _, path := range []string{"/healthz", "/readyz", "/debug/stats"} {
		resp, err := client.Get("http://" + a.HTTPAddr().String() + path)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
		if path == "/debug/stats" {
			var v map[string]json.RawMessage
			if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || v["transport"] == nil || v["players"] == nil {
				t.Fatalf("%v %v", v, err)
			}
		}
		// 完整消费响应后再复用连接；关闭未读 body 可能触发并行补建连接，
		// 遗留的 StateNew 连接会使 1 秒的优雅停机测试偶发超时。
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			resp.Body.Close()
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	adminTransport.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := a.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := net.DialTimeout("tcp", a.TCPAddr().String(), time.Second); err == nil {
		t.Fatal("listener still alive")
	}
}

func TestStartRollsBackListenerOnAdminFailure(t *testing.T) {
	cfg := settings(t)
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.TCPAddr = reserved.Addr().String()
	reserved.Close()
	cfg.HTTPAddr = occupied.Addr().String()
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Start(); err == nil {
		t.Fatal("started with occupied admin address")
	}
	reopened, err := net.Listen("tcp", cfg.TCPAddr)
	if err != nil {
		t.Fatalf("TCP listener leaked: %v", err)
	}
	reopened.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := a.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestAppPProfFollowsConfig(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "enabled"}[enabled], func(t *testing.T) {
			cfg := settings(t)
			cfg.PProf = enabled
			a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			if err := a.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				_ = a.Shutdown(ctx)
			})
			resp, err := http.Get("http://" + a.HTTPAddr().String() + "/debug/pprof/")
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			want := http.StatusNotFound
			if enabled {
				want = http.StatusOK
			}
			if resp.StatusCode != want {
				t.Fatalf("pprof status=%d, want %d", resp.StatusCode, want)
			}
		})
	}
}
