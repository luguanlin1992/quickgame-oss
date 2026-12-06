package minimal_test

import (
	"bytes"
	"context"
	api "example.local/minimal/gen/client/v1"
	"example.local/minimal/internal/game"
	"example.local/minimal/internal/game/state"
	"example.local/minimal/models"
	"github.com/gorilla/websocket"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence/memory"
	"google.golang.org/protobuf/proto"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"
)

func TestMinimalTCP(t *testing.T) {
	a, _ := auth.New([]byte("01234567890123456789012345678901"), 1)
	s, err := game.NewServer("127.0.0.1:0", "127.0.0.1:0", a, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Shutdown(context.Background()) })
	exchange := func(c net.Conn, id uint64, cmd uint32, m proto.Message) *fw.Envelope {
		t.Helper()
		b, e := proto.Marshal(m)
		if e != nil {
			t.Fatal(e)
		}
		c.SetDeadline(time.Now().Add(time.Second))
		if e = wire.Write(c, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: cmd, RequestId: id, Body: b}, 4096); e != nil {
			t.Fatal(e)
		}
		r, e := wire.Read(c, 4096)
		if e != nil {
			t.Fatal(e)
		}
		if r.RequestId != id || r.Command != cmd || r.Kind != fw.Kind_KIND_RESPONSE {
			t.Fatal("response association")
		}
		return r
	}
	login := func(id uint64) net.Conn {
		t.Helper()
		c, e := net.Dial("tcp", s.TCPAddr().String())
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { c.Close() })
		ticket, e := a.Sign(int64(id), time.Now(), time.Minute)
		if e != nil {
			t.Fatal(e)
		}
		if r := exchange(c, 1, 1, &fw.LoginRequest{Ticket: ticket}); r.Code != 0 {
			t.Fatal(r)
		}
		return c
	}
	x, y := login(1), login(2)
	for _, tt := range []struct {
		c    net.Conn
		id   uint64
		want int64
	}{{x, 2, 3}, {x, 3, 6}, {y, 2, 3}} {
		r := exchange(tt.c, tt.id, 4001001, &api.AddScoreRequest{Delta: 3})
		var v api.AddScoreResponse
		if r.Code != 0 || proto.Unmarshal(r.Body, &v) != nil || v.Score != tt.want {
			t.Fatalf("score=%v response=%v", &v, r)
		}
	}
	_ = login(1)
	if r := exchange(x, 4, 4001001, &api.AddScoreRequest{Delta: 1}); r.Code != 3 {
		t.Fatalf("old session accepted: %v", r)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.Done():
	default:
		t.Fatal("server not drained")
	}
}

func TestBootstrapTicketWriteFlushAndExcelSnapshot(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	signer, err := auth.New([]byte("01234567890123456789012345678901"), 1)
	if err != nil {
		t.Fatal(err)
	}
	registry := new(entity.Registry)
	if err = models.RegisterEntities(registry); err != nil {
		t.Fatal(err)
	}
	store, err := memory.New[state.State](registry, func(_ persistence.Key, s *entity.Session) *state.State { return &state.State{Session: s} }, memory.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	app, err := game.OpenApp(ctx, "127.0.0.1:0", "127.0.0.1:0", signer, logger, store)
	if err != nil {
		t.Fatal(err)
	}
	if err = app.Start(); err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.DefaultDialer.Dial("ws://"+app.WebSocketAddr().String()+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	exchange := func(id uint64, cmd uint32, msg proto.Message) *fw.Envelope {
		t.Helper()
		body, e := proto.Marshal(msg)
		if e != nil {
			t.Fatal(e)
		}
		var frame bytes.Buffer
		if e = wire.Write(&frame, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: cmd, RequestId: id, Body: body}, 256<<10); e != nil {
			t.Fatal(e)
		}
		if e = conn.WriteMessage(websocket.BinaryMessage, frame.Bytes()); e != nil {
			t.Fatal(e)
		}
		_, raw, e := conn.ReadMessage()
		if e != nil {
			t.Fatal(e)
		}
		response, e := wire.Read(bytes.NewReader(raw), 256<<10)
		if e != nil {
			t.Fatal(e)
		}
		return response
	}
	ticket, err := signer.Sign(42, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if res := exchange(1, 1, &fw.LoginRequest{Ticket: ticket}); res.Code != 0 {
		t.Fatalf("ticket login failed: %v", res)
	}
	if res := exchange(2, api.CommandGetItem, &api.GetItemRequest{ItemId: 1}); res.Code != 0 {
		t.Fatalf("generated Excel query failed: %v", res)
	} else {
		var item api.GetItemResponse
		if err := proto.Unmarshal(res.Body, &item); err != nil || item.Name != "治疗药水" {
			t.Fatalf("Excel result=%v err=%v", &item, err)
		}
	}
	if res := exchange(3, api.CommandUpdateNickname, &api.UpdateNicknameRequest{OperationId: "profile-update-1", Nickname: "小勇者"}); res.Code != 0 {
		t.Fatalf("deferred entity write failed: %v", res)
	}
	_ = conn.Close()
	shutdownCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := app.Shutdown(shutdownCtx); err != nil {
		t.Fatal(err)
	}
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	if err := store.Evict(key, ownership.Token{}); err != nil {
		t.Fatalf("shutdown did not flush deferred write: %v", err)
	}
	var nickname string
	_, err = store.Execute(ctx, key, persistence.Operation{Command: 99, ReadOnly: true, MaxResponseBytes: 256}, func(s *state.State) ([]byte, error) {
		profile, err := entity.Get[models.Profile](s.Session)
		if err == nil {
			nickname = profile.Nickname
		}
		return nil, err
	})
	if err != nil || nickname != "小勇者" {
		t.Fatalf("durable profile=%q err=%v", nickname, err)
	}
}
