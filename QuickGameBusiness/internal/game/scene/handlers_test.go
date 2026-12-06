package scene

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	api "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	coreplayer "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	"google.golang.org/protobuf/proto"
)

type gatewayProbe struct {
	entered      bool
	sequence     uint64
	bombSequence uint64
}

func (g *gatewayProbe) Enter(_ context.Context, _ RequestIdentity, req *api.SceneEnterRequest) (*api.SceneEnterResponse, error) {
	g.sequence = req.EnterSequence
	g.entered = true
	return &api.SceneEnterResponse{Membership: "member-a"}, nil
}
func (g *gatewayProbe) Move(_ context.Context, _ RequestIdentity, req *api.SceneMoveRequest) (*api.SceneMoveResponse, error) {
	return &api.SceneMoveResponse{Accepted: g.entered && req.Membership == "member-a"}, nil
}
func (g *gatewayProbe) PlaceBomb(_ context.Context, _ RequestIdentity, req *api.ScenePlaceBombRequest) (*api.ScenePlaceBombResponse, error) {
	g.bombSequence = req.InputSequence
	return &api.ScenePlaceBombResponse{Accepted: g.entered && req.Membership == "member-a"}, nil
}
func (g *gatewayProbe) Heartbeat(_ context.Context, _ RequestIdentity, _ *api.SceneHeartbeatRequest) (*api.SceneHeartbeatResponse, error) {
	return &api.SceneHeartbeatResponse{Accepted: g.entered}, nil
}
func (g *gatewayProbe) Leave(_ context.Context, _ RequestIdentity, _ *api.SceneLeaveRequest) (*api.SceneLeaveResponse, error) {
	g.entered = false
	return &api.SceneLeaveResponse{Left: true}, nil
}
func (g *gatewayProbe) Snapshot(_ context.Context, _ RequestIdentity, _ *api.SceneSnapshotRequest) (*api.SceneSnapshotResponse, error) {
	if !g.entered {
		return nil, context.Canceled
	}
	return &api.SceneSnapshotResponse{}, nil
}
func (g *gatewayProbe) Leaderboard(_ context.Context, _ RequestIdentity, _ *api.SceneLeaderboardRequest) (*api.SceneLeaderboardResponse, error) {
	return &api.SceneLeaderboardResponse{}, nil
}
func (g *gatewayProbe) Rooms(_ context.Context, _ RequestIdentity, _ *api.SceneRoomsRequest) (*api.SceneRoomsResponse, error) {
	return &api.SceneRoomsResponse{}, nil
}

func TestSceneHandlerUsesTrustedIdentity(t *testing.T) {
	g := new(gatewayProbe)
	ctx := WithGateway(context.Background(), g)
	if _, err := SceneEnter(ctx, nil, &api.SceneEnterRequest{EnterSequence: 11}); err == nil {
		t.Fatal("scene entry without authenticated request identity succeeded")
	}
	if g.sequence != 0 {
		t.Fatalf("gateway called without authenticated identity: sequence=%d", g.sequence)
	}
	if _, err := SceneMove(ctx, nil, &api.SceneMoveRequest{Membership: "member-a"}); err == nil {
		t.Fatal("movement without authenticated request identity succeeded")
	}
	if _, err := ScenePlaceBomb(ctx, nil, &api.ScenePlaceBombRequest{Membership: "member-a", InputSequence: 4}); err == nil {
		t.Fatal("bomb placement without authenticated request identity succeeded")
	}
	if _, err := SceneLeaderboard(ctx, nil, &api.SceneLeaderboardRequest{}); err == nil {
		t.Fatal("leaderboard query without authenticated request identity succeeded")
	}
	if _, err := SceneEnter(context.Background(), nil, &api.SceneEnterRequest{EnterSequence: 11}); err == nil {
		t.Fatal("scene entry succeeded while the shared scene is disabled")
	}
}

type leaderboardOwner struct{}

func (leaderboardOwner) Claim(context.Context, ownership.Key) (ownership.Token, error) {
	return ownership.Token{NodeID: "test-node", Epoch: 1}, nil
}
func (leaderboardOwner) Touch(context.Context, ownership.Key, ownership.Token) error { return nil }
func (leaderboardOwner) Guard(_ context.Context, _ ownership.Key, _ ownership.Token, run func() ([]byte, error)) ([]byte, error) {
	return run()
}
func (leaderboardOwner) ReleasePlayer(context.Context, ownership.Key, ownership.Token) error {
	return nil
}

type identityLeaderboardGateway struct{ got RequestIdentity }

func (g *identityLeaderboardGateway) Enter(context.Context, RequestIdentity, *api.SceneEnterRequest) (*api.SceneEnterResponse, error) {
	return nil, nil
}
func (g *identityLeaderboardGateway) Move(context.Context, RequestIdentity, *api.SceneMoveRequest) (*api.SceneMoveResponse, error) {
	return nil, nil
}
func (g *identityLeaderboardGateway) PlaceBomb(context.Context, RequestIdentity, *api.ScenePlaceBombRequest) (*api.ScenePlaceBombResponse, error) {
	return nil, nil
}
func (g *identityLeaderboardGateway) Heartbeat(context.Context, RequestIdentity, *api.SceneHeartbeatRequest) (*api.SceneHeartbeatResponse, error) {
	return nil, nil
}
func (g *identityLeaderboardGateway) Leave(context.Context, RequestIdentity, *api.SceneLeaveRequest) (*api.SceneLeaveResponse, error) {
	return nil, nil
}
func (g *identityLeaderboardGateway) Snapshot(context.Context, RequestIdentity, *api.SceneSnapshotRequest) (*api.SceneSnapshotResponse, error) {
	return nil, nil
}
func (g *identityLeaderboardGateway) Leaderboard(_ context.Context, id RequestIdentity, _ *api.SceneLeaderboardRequest) (*api.SceneLeaderboardResponse, error) {
	g.got = id
	return &api.SceneLeaderboardResponse{}, nil
}
func (g *identityLeaderboardGateway) Rooms(_ context.Context, id RequestIdentity, _ *api.SceneRoomsRequest) (*api.SceneRoomsResponse, error) {
	g.got = id
	return &api.SceneRoomsResponse{}, nil
}

func TestSceneLeaderboardPassesFrameworkIdentity(t *testing.T) {
	const realmID uint32 = 37
	if got := (&api.SceneLeaderboardRequest{}).ProtoReflect().Descriptor().Fields().Len(); got != 0 {
		t.Fatalf("leaderboard request must not expose realm fields, got %d", got)
	}
	signer, err := auth.New([]byte("01234567890123456789012345678901"), realmID)
	if err != nil {
		t.Fatal(err)
	}
	gateway := &identityLeaderboardGateway{}
	router := new(dispatch.Router[state.Player])
	if err = dispatch.RegisterStateless(router, api.CommandSceneLeaderboard, SceneLeaderboard); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc, err := coreplayer.New(coreplayer.Options[state.Player]{Authenticator: signer, Router: router, NewState: func(coreplayer.Key) *state.Player { return &state.Player{Logger: logger} }, Ownership: leaderboardOwner{}, Runtime: actor.Options{MailboxSize: 4, MailboxBytes: 1024, MaxKeys: 2}, Logger: logger, PrepareContext: func(ctx context.Context, _ coreplayer.Key) (coreplayer.CommandContext, error) {
		return coreplayer.CommandContext{Context: WithGateway(ctx, gateway)}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Drain(context.Background()) })
	client := session.New(501)
	ticket, err := signer.Sign(501, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	loginBody, _ := proto.Marshal(&fw.LoginRequest{Ticket: ticket})
	login := svc.Handle(context.Background(), client, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: 1, RequestId: 1, Body: loginBody})
	if login.Code != 0 {
		t.Fatalf("login failed: %v", login)
	}
	body, _ := proto.Marshal(&api.SceneLeaderboardRequest{})
	response := svc.Handle(context.Background(), client, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_REQUEST, Command: api.CommandSceneLeaderboard, RequestId: 2, Body: body})
	if response.Code != 0 {
		t.Fatalf("leaderboard request failed: %v", response)
	}
	want, ok := client.Identity()
	if !ok {
		t.Fatal("authenticated identity missing")
	}
	if gateway.got.Key.RealmID != want.RealmID || gateway.got.Key.PlayerID != want.PlayerID || gateway.got.Owner != (ownership.Token{NodeID: "test-node", Epoch: 1}) || gateway.got.SessionID != client.ID() || gateway.got.Generation != want.Generation {
		t.Fatalf("gateway identity=%+v, session=%+v", gateway.got, want)
	}
}
