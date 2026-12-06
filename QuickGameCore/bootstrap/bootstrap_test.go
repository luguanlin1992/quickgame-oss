package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5/pgxpool"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/transport"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence/postgres"
	"google.golang.org/protobuf/proto"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

type versionedSnapshot struct{ Revision string }

func (v *versionedSnapshot) Version() string { return v.Revision }

func TestRequestPinsSnapshotAndBadReloadRetainsOld(t *testing.T) {
	loader := func(fsys fs.FS) (*versionedSnapshot, error) {
		b, err := fs.ReadFile(fsys, "v")
		if err != nil {
			return nil, err
		}
		if string(b) == "bad" {
			return nil, errors.New("invalid config")
		}
		return &versionedSnapshot{Revision: string(b)}, nil
	}
	store := &configStore[*versionedSnapshot]{version: func(v *versionedSnapshot) string { return v.Version() }}
	if err := store.reload(fstest.MapFS{"v": &fstest.MapFile{Data: []byte("v1")}}, loader); err != nil {
		t.Fatal(err)
	}
	old := store.pin(context.Background())
	if err := store.reload(fstest.MapFS{"v": &fstest.MapFile{Data: []byte("v2")}}, loader); err != nil {
		t.Fatal(err)
	}
	if err := store.reload(fstest.MapFS{"v": &fstest.MapFile{Data: []byte("bad")}}, loader); err == nil {
		t.Fatal("expected invalid snapshot error")
	}
	pinned, _ := SnapshotFromContext[*versionedSnapshot](old)
	current := store.load()
	if pinned.Revision != "v1" || current.Revision != "v2" {
		t.Fatalf("pinned=%s current=%s", pinned.Revision, current.Revision)
	}
	if err := store.reload(fstest.MapFS{"v": &fstest.MapFile{Data: []byte("nil")}}, func(fs.FS) (*versionedSnapshot, error) { return nil, nil }); err == nil {
		t.Fatal("nil snapshot was accepted")
	}
	if err := store.reload(fstest.MapFS{"v": &fstest.MapFile{Data: []byte("empty")}}, func(fs.FS) (*versionedSnapshot, error) { return &versionedSnapshot{}, nil }); err == nil {
		t.Fatal("empty snapshot version was accepted")
	}

}

func TestOpenChecksMigrationsInPrivateSchema(t *testing.T) {
	dsn := os.Getenv("GAME_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("GAME_POSTGRES_TEST_DSN is not configured")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "bootstrap_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))
	if _, err = admin.Exec(ctx, `CREATE SCHEMA "`+schema+`"`); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, `DROP SCHEMA "`+schema+`" CASCADE`)
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = postgres.Migrate(ctx, pool, nil); err != nil {
		t.Fatal(err)
	}
	loaderErr := errors.New("bad snapshot")
	owned1, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Open(ctx, Options[struct{}, *versionedSnapshot]{Pool: owned1, OwnPool: true, LoadSnapshot: func(fs.FS) (*versionedSnapshot, error) { return nil, loaderErr }})
	if !errors.Is(err, loaderErr) {
		t.Fatalf("loader error=%v", err)
	}
	if err = owned1.Ping(ctx); err == nil {
		t.Fatal("owned pool remained open after loader failure")
	}
	owned2, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Open(ctx, Options[struct{}, *versionedSnapshot]{Pool: owned2, OwnPool: true, DevelopmentMemory: true, LoadSnapshot: func(fs.FS) (*versionedSnapshot, error) { return &versionedSnapshot{Revision: "x"}, nil }})
	if err == nil {
		t.Fatal("invalid options succeeded")
	}
	if err = owned2.Ping(ctx); err == nil {
		t.Fatal("owned pool remained open after option validation failure")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	routes := new(dispatch.Router[struct{}])
	_, err = Open(ctx, Options[struct{}, *versionedSnapshot]{Player: player.Options[struct{}]{Authenticator: rejectAuthenticator{}, Router: routes, NewState: func(player.Key) *struct{} { return new(struct{}) }, Logger: logger, Runtime: actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 4, MaxQueued: 16, MaxQueuedBytes: 4096}}, EntityRegistry: new(entity.Registry), NewEntityState: func(player.Key, *entity.Session) *struct{} { return new(struct{}) }, Pool: pool, LoadSnapshot: func(fs.FS) (*versionedSnapshot, error) { return &versionedSnapshot{Revision: "v1"}, nil }, Logger: logger, Server: server.Options{WebSocketAddr: "127.0.0.1:0", HTTPAddr: "127.0.0.1:0", SweepInterval: time.Minute, Transport: transport.Options{MaxFrameBytes: 1024, MaxConnections: 8, OutboundMessages: 8, OutboundBytes: 2048, RequestsPerSecond: 10, RequestBurst: 10, HandshakeTimeout: time.Second, IdleTimeout: time.Minute, WriteTimeout: time.Second, RequestTimeout: time.Second}}})
	if err != nil {
		t.Fatal(err)
	}
}

type contextTestKey struct{}
type testAuthenticator struct{}

func (testAuthenticator) Authenticate(context.Context, string) (player.Key, error) {
	return player.Key{}, errors.New("ticket path unused")
}

func TestDefaultWebSocketLogin(t *testing.T) {
	routes := new(dispatch.Router[struct{}])
	var protectedLogin, protectedGuest, protectedStateless atomic.Int32
	if err := dispatch.Register[struct{}, fw.LoginRequest, fw.LoginResponse](routes, 77, func(context.Context, *struct{}, *fw.LoginRequest) (*fw.LoginResponse, error) {
		protectedLogin.Add(1)
		return &fw.LoginResponse{PlayerId: 88}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := dispatch.Register[struct{}, fw.PlayerCommandRequest, fw.PlayerCommandResponse](routes, 88, func(context.Context, *struct{}, *fw.PlayerCommandRequest) (*fw.PlayerCommandResponse, error) {
		protectedGuest.Add(1)
		return &fw.PlayerCommandResponse{Version: 88}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := dispatch.Register[struct{}, fw.PushDeliveryRequest, fw.PushDeliveryResponse](routes, 99, func(context.Context, *struct{}, *fw.PushDeliveryRequest) (*fw.PushDeliveryResponse, error) {
		protectedStateless.Add(1)
		return &fw.PushDeliveryResponse{Version: 99}, nil
	}); err != nil {
		t.Fatal(err)
	}
	registry := new(LoginRegistry[struct{}])
	if err := RegisterLogin[struct{}, fw.LoginRequest, fw.LoginResponse](registry, 77, func(_ context.Context, req *fw.LoginRequest) (player.Key, *fw.LoginResponse, error) {
		if req.Ticket != "ok" {
			return player.Key{}, nil, errors.New("bad credentials")
		}
		return player.Key{RealmID: 1, PlayerID: 2}, &fw.LoginResponse{RealmId: 1, PlayerId: 2}, nil
	}, func(ctx context.Context, _ *struct{}, res *fw.LoginResponse) error {
		if v, ok := SnapshotFromContext[*versionedSnapshot](ctx); !ok || v.Revision != "v1" {
			return errors.New("login completion lost pinned snapshot")
		}
		if ctx.Value(contextTestKey{}) != true {
			return errors.New("custom prepare context value was lost")
		}
		res.SessionGeneration = 1
		return nil
	}, func() *fw.LoginResponse { return &fw.LoginResponse{RealmId: 9, PlayerId: 9} }); err != nil {
		t.Fatal(err)
	}
	public := new(CommandRegistry)
	if err := RegisterGuest[fw.PlayerCommandRequest, fw.PlayerCommandResponse](public, 88, func(context.Context, *fw.PlayerCommandRequest) (*fw.PlayerCommandResponse, error) {
		return &fw.PlayerCommandResponse{Version: 7}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterStateless[fw.PushDeliveryRequest, fw.PushDeliveryResponse](public, 99, func(context.Context, *fw.PushDeliveryRequest) (*fw.PushDeliveryResponse, error) {
		return &fw.PushDeliveryResponse{Version: 5}, nil
	}); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	app, err := Open(context.Background(), Options[struct{}, *versionedSnapshot]{Player: player.Options[struct{}]{Authenticator: testAuthenticator{}, Router: routes, PrepareContext: func(ctx context.Context, _ player.Key) (player.CommandContext, error) {
		return player.CommandContext{Context: context.WithValue(ctx, contextTestKey{}, true), ConfigVersion: "caller-version"}, nil
	}, NewState: func(player.Key) *struct{} { return new(struct{}) }, Logger: logger, Runtime: actor.Options{MailboxSize: 8, MailboxBytes: 4096, MaxKeys: 8, MaxQueued: 32, MaxQueuedBytes: 16384}}, EntityRegistry: new(entity.Registry), NewEntityState: func(player.Key, *entity.Session) *struct{} { return new(struct{}) }, DevelopmentMemory: true, Login: registry, PublicCommands: public, LoadSnapshot: func(fs.FS) (*versionedSnapshot, error) { return &versionedSnapshot{Revision: "v1"}, nil }, Logger: logger, Server: server.Options{WebSocketAddr: "127.0.0.1:0", HTTPAddr: "127.0.0.1:0", SweepInterval: time.Minute, Transport: transport.Options{MaxFrameBytes: 4096, MaxConnections: 8, OutboundMessages: 8, OutboundBytes: 8192, RequestsPerSecond: 10, RequestBurst: 10, HandshakeTimeout: time.Second, IdleTimeout: time.Minute, WriteTimeout: time.Second, RequestTimeout: time.Second}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = app.Start(); err != nil {
		t.Fatal(err)
	}
	defer app.Shutdown(context.Background())
	conn, _, err := websocket.DefaultDialer.Dial("ws://"+app.WebSocketAddr().String()+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exchangeCommand := func(id uint64, cmd uint32, msg proto.Message) *fw.Envelope {
		t.Helper()
		body, _ := proto.Marshal(msg)
		var frame bytes.Buffer
		if err := wire.Write(&frame, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: cmd, RequestId: id, Body: body}, 4096); err != nil {
			t.Fatal(err)
		}
		if err := conn.WriteMessage(websocket.BinaryMessage, frame.Bytes()); err != nil {
			t.Fatal(err)
		}
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		res, err := wire.Read(bytes.NewReader(raw), 4096)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	exchange := func(id uint64, ticket string) *fw.Envelope {
		return exchangeCommand(id, 77, &fw.LoginRequest{Ticket: ticket})
	}
	if res := exchangeCommand(1, 88, &fw.PlayerCommandRequest{}); res.Code != 0 {
		t.Fatalf("guest handler not selected: %v", res)
	} else {
		var out fw.PlayerCommandResponse
		_ = proto.Unmarshal(res.Body, &out)
		if out.Version != 7 {
			t.Fatalf("guest body: %v", &out)
		}
	}
	if protectedGuest.Load() != 0 {
		t.Fatal("protected guest handler ran before login")
	}
	if res := exchangeCommand(2, 99, &fw.PushDeliveryRequest{}); res.Code != 0 {
		t.Fatalf("stateless command failed: %v", res)
	} else {
		var out fw.PushDeliveryResponse
		_ = proto.Unmarshal(res.Body, &out)
		if out.Version != 5 {
			t.Fatalf("stateless body: %v", &out)
		}
	}
	if protectedStateless.Load() != 0 {
		t.Fatal("protected stateless handler ran")
	}
	if res := exchangeCommand(3, 100, &fw.LoginRequest{}); res.Code != uint32(fw.Code_CODE_UNKNOWN_COMMAND) {
		t.Fatalf("unknown unauthenticated command: %v", res)
	}
	if res := exchange(4, "bad"); res.Code != uint32(fw.Code_CODE_UNAUTHENTICATED) {
		t.Fatalf("failed auth response: %v", res)
	}
	if res := exchange(5, "ok"); res.Code != 0 {
		t.Fatalf("login response: %v", res)
	}
	if res := exchange(6, "ok"); res.Code != 0 {
		t.Fatalf("already-bound typed reply: %v", res)
	} else {
		var out fw.LoginResponse
		if err := proto.Unmarshal(res.Body, &out); err != nil || out.PlayerId != 9 {
			t.Fatalf("already-bound body: %v %v", &out, err)
		}
	}
	if protectedLogin.Load() != 0 {
		t.Fatal("protected route ran instead of login adapter")
	}
	if res := exchangeCommand(7, 88, &fw.PlayerCommandRequest{}); res.Code != 0 {
		t.Fatalf("protected guest route after login: %v", res)
	} else {
		var out fw.PlayerCommandResponse
		_ = proto.Unmarshal(res.Body, &out)
		if out.Version != 88 {
			t.Fatalf("protected guest body: %v", &out)
		}
	}
	if protectedGuest.Load() != 1 {
		t.Fatalf("protected guest calls=%d", protectedGuest.Load())
	}
	if res := exchangeCommand(8, 99, &fw.PushDeliveryRequest{}); res.Code != 0 {
		t.Fatalf("stateless command after login: %v", res)
	} else {
		var out fw.PushDeliveryResponse
		_ = proto.Unmarshal(res.Body, &out)
		if out.Version != 5 {
			t.Fatalf("stateless bound body: %v", &out)
		}
	}
	if protectedStateless.Load() != 0 {
		t.Fatal("stateless adapter failed to take precedence")
	}
	conn2, _, err := websocket.DefaultDialer.Dial("ws://"+app.WebSocketAddr().String()+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn2.Close()
	body, _ := proto.Marshal(&fw.LoginRequest{Ticket: "ok"})
	var frame2 bytes.Buffer
	if err := wire.Write(&frame2, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: 77, RequestId: 1, Body: body}, 4096); err != nil {
		t.Fatal(err)
	}
	if err := conn2.WriteMessage(websocket.BinaryMessage, frame2.Bytes()); err != nil {
		t.Fatal(err)
	}
	_, raw2, err := conn2.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	reply2, err := wire.Read(bytes.NewReader(raw2), 4096)
	if err != nil || reply2.Code != 0 {
		t.Fatalf("replacement login=%v err=%v", reply2, err)
	}
	if res := exchangeCommand(9, 88, &fw.PlayerCommandRequest{}); res.Code != uint32(fw.Code_CODE_SESSION_REPLACED) {
		t.Fatalf("old session write response: %v", res)
	}
}

func TestBootstrapRegistryConflictRules(t *testing.T) {
	login := new(LoginRegistry[struct{}])
	if err := RegisterLogin[struct{}, fw.LoginRequest, fw.LoginResponse](login, 1, func(context.Context, *fw.LoginRequest) (player.Key, *fw.LoginResponse, error) {
		return player.Key{}, nil, nil
	}, nil); err == nil {
		t.Fatal("framework command 1 was accepted")
	}
	public := new(CommandRegistry)
	if err := RegisterGuest[fw.LoginRequest, fw.LoginResponse](public, 1, func(context.Context, *fw.LoginRequest) (*fw.LoginResponse, error) { return nil, nil }); err == nil {
		t.Fatal("guest registry accepted framework command 1")
	}
	if err := RegisterGuest[fw.LoginRequest, fw.LoginResponse](public, 42, func(context.Context, *fw.LoginRequest) (*fw.LoginResponse, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if err := RegisterStateless[fw.LoginRequest, fw.LoginResponse](public, 42, func(context.Context, *fw.LoginRequest) (*fw.LoginResponse, error) { return nil, nil }); err == nil {
		t.Fatal("guest and stateless command collision was accepted")
	}
	if err := RegisterLogin[struct{}, fw.LoginRequest, fw.LoginResponse](login, 77, func(context.Context, *fw.LoginRequest) (player.Key, *fw.LoginResponse, error) {
		return player.Key{}, nil, nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	cross := new(CommandRegistry)
	if err := RegisterStateless[fw.LoginRequest, fw.LoginResponse](cross, 77, func(context.Context, *fw.LoginRequest) (*fw.LoginResponse, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if err := validateAdapterCommands(login, cross); err == nil {
		t.Fatal("login and public registry collision was accepted")
	}
}

func TestReloadCandidatesPublishInOrder(t *testing.T) {
	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	store := &configStore[*versionedSnapshot]{version: func(v *versionedSnapshot) string { return v.Version() }}
	loader := func(fsys fs.FS) (*versionedSnapshot, error) {
		b, _ := fs.ReadFile(fsys, "v")
		if string(b) == "slow" {
			close(slowStarted)
			<-releaseSlow
		}
		return &versionedSnapshot{Revision: string(b)}, nil
	}
	doneSlow := make(chan error, 1)
	go func() { doneSlow <- store.reload(fstest.MapFS{"v": &fstest.MapFile{Data: []byte("slow")}}, loader) }()
	<-slowStarted
	doneFast := make(chan error, 1)
	go func() { doneFast <- store.reload(fstest.MapFS{"v": &fstest.MapFile{Data: []byte("fast")}}, loader) }()
	select {
	case err := <-doneFast:
		t.Fatalf("later candidate passed a blocked earlier reload: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(releaseSlow)
	if err := <-doneSlow; err != nil {
		t.Fatal(err)
	}
	if err := <-doneFast; err != nil {
		t.Fatal(err)
	}
	if got := store.load().Revision; got != "fast" {
		t.Fatalf("last reload published %q", got)
	}
}

func TestOpenFillsPlayerDefaults(t *testing.T) {
	routes := new(dispatch.Router[struct{}])
	app, err := Open(context.Background(), Options[struct{}, *versionedSnapshot]{Player: player.Options[struct{}]{Router: routes}, EntityRegistry: new(entity.Registry), NewEntityState: func(player.Key, *entity.Session) *struct{} { return new(struct{}) }, DevelopmentMemory: true, LoadSnapshot: func(fs.FS) (*versionedSnapshot, error) { return &versionedSnapshot{Revision: "defaulted"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if app.players == nil {
		t.Fatal("players not assembled")
	}
	if err := app.players.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
}
