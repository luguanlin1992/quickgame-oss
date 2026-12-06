package app

import (
	"context"
	gamev1 "example.local/demo/gen/client/v1"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"
)

func TestConnectionLifecycleReclaimsPlayer(t *testing.T) {
	cfg := settings(t)
	cfg.PlayerIdleTimeout = 20 * time.Millisecond
	cfg.PlayerSweepInterval = 5 * time.Millisecond
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		a.Shutdown(ctx)
	})
	signer, _ := auth.New([]byte(cfg.AuthKey), cfg.RealmID)
	ticket, _ := signer.Sign(42, time.Now(), time.Minute)
	for range 2 {
		c, err := net.Dial("tcp", a.TCPAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		if res := exchange(t, c, 1, uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: ticket}); res.Code != uint32(frameworkv1.Code_CODE_OK) {
			t.Fatal(res)
		}
		c.Close()
		deadline := time.Now().Add(time.Second)
		for a.players.Stats().Keys != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if a.players.Stats().Keys != 0 {
			t.Fatal("player not reclaimed", a.players.Stats())
		}
	}
	if a.players.Stats().Retired != 2 {
		t.Fatal(a.players.Stats())
	}
}

func TestStartupFailureDoesNotStartMaintenance(t *testing.T) {
	cfg := settings(t)
	ln, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg.HTTPAddr = ln.Addr().String()
	a, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Start(); err == nil {
		t.Fatal("expected occupied HTTP port")
	}
	if a.TCPAddr() != nil {
		t.Fatal("maintenance started before listeners bound")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = a.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}
