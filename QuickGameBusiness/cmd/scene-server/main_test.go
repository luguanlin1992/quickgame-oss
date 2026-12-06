package main

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	scenev1 "example.local/demo/gen/scene/v1"
	"example.local/demo/gen/tables"
	"example.local/demo/internal/scene"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func TestSceneTickerStops(t *testing.T) {
	world, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go runWorldTicker(world, stop, done)
	close(stop)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scene ticker remained alive after stop")
	}
}

type blockingHealth struct {
	scenev1.UnimplementedSceneServiceServer
	entered chan struct{}
}

func (s *blockingHealth) Health(ctx context.Context, _ *scenev1.HealthRequest) (*scenev1.HealthResponse, error) {
	close(s.entered)
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

func TestSceneRPCShutdownForcesAndWaits(t *testing.T) {
	srv := grpc.NewServer()
	service := &blockingHealth{entered: make(chan struct{})}
	scenev1.RegisterSceneServiceServer(srv, service)
	lis := bufconn.Listen(1 << 20)
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///scene-shutdown", grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	callDone := make(chan struct{})
	go func() {
		defer close(callDone)
		_, _ = scenev1.NewSceneServiceClient(conn).Health(context.Background(), &scenev1.HealthRequest{})
	}()
	select {
	case <-service.entered:
	case <-time.After(time.Second):
		t.Fatal("Health did not start")
	}
	if err := stopGRPC(srv, 20*time.Millisecond); err == nil {
		t.Fatal("forced shutdown did not report its timeout")
	}
	select {
	case <-serveDone:
	case <-time.After(time.Second):
		t.Fatal("Serve remained blocked after Stop")
	}
	select {
	case <-callDone:
	case <-time.After(time.Second):
		t.Fatal("active RPC remained blocked after Stop")
	}
	_ = conn.Close()
	_ = lis.Close()
}

func TestSceneServerRejectsInitialHPOutsideSettlementRange(t *testing.T) {
	row := tables.BattleRulesRow{FuseMs: 3000, MaxBombs: 4, Damage: 10, InitialHP: int64(1 << 31), BlastRange: 3}
	if _, err := rulesFromBattleRules(row, "test-version"); err == nil {
		t.Fatal("accepted HP that cannot fit final_hp int32")
	}
}

func TestSceneServerRejectsBlastRangeOutsideConfiguredBounds(t *testing.T) {
	for _, blastRange := range []int64{0, 33} {
		row := tables.BattleRulesRow{FuseMs: 3000, MaxBombs: 4, Damage: 10, InitialHP: 100, BlastRange: blastRange}
		if _, err := rulesFromBattleRules(row, "test-version"); err == nil {
			t.Errorf("accepted BlastRange=%d outside 1–32", blastRange)
		}
	}
}

func TestSceneServerStartMessageIncludesListenerAddress(t *testing.T) {
	message := sceneServerStartMessage(&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 9020})
	if !strings.Contains(message, "127.0.0.1:9020") {
		t.Fatalf("启动信息未包含实际监听地址：%q", message)
	}
	if strings.Contains(message, "密钥") || strings.Contains(message, "key") {
		t.Fatalf("启动信息不应包含密钥字段：%q", message)
	}
}

func TestSceneMapValidationHappensBeforeWorldStartup(t *testing.T) {
	path := t.TempDir() + "/map.json"
	if err := os.WriteFile(path, []byte(`{"version":1,"width":1,"height":1,"tile_size":64,"tiles":[[1]]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSceneMap(path, 2); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "open") {
		t.Fatalf("map validation error = %v", err)
	}
}

func TestSceneServerDefaultMapAssemblyPreservesLegacySinglePlayerSpawn(t *testing.T) {
	mapData, err := loadSceneMap("", 32)
	if err != nil {
		t.Fatal(err)
	}
	world, err := scene.NewWorld(scene.Options{MaxPlayersPerRealm: 32, Map: mapData})
	if err != nil {
		t.Fatal(err)
	}
	entered, err := world.Enter(&scenev1.EnterRequest{
		Identity:      &scenev1.Identity{RealmId: 1, PlayerId: 1, NodeId: "test-node", Epoch: 1, Generation: 1},
		EnterSequence: 1,
	}, time.Unix(1_800_000_000, 0))
	if err != nil || entered.Status != scenev1.Status_STATUS_OK {
		t.Fatalf("Enter status=%v err=%v", entered.GetStatus(), err)
	}
	p := entered.Snapshot.Players[0]
	if p.X != 512 || p.Y != 384 {
		t.Fatalf("default scene-server map spawn=(%v,%v), want legacy (512,384)", p.X, p.Y)
	}
}
