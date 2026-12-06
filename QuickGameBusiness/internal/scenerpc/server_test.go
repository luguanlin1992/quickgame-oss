package scenerpc

import (
	"context"
	"errors"
	"net"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"example.local/demo/gen/scene/v1"
	"example.local/demo/internal/scene"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

const testKey = "01234567890123456789012345678901"

func TestNewServerRejectsAOIMessageLimitBelowMinimum(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = NewServer(w, ServerOptions{Key: testKey, MaxBytes: 1024}); err == nil {
		t.Fatal("server accepted a message limit that cannot carry a complete AOI view")
	}
}

func testServer(t *testing.T, opts ServerOptions, interceptors ...grpc.UnaryClientInterceptor) (*scenev1.SceneServiceClient, func()) {
	t.Helper()
	w, err := scene.NewWorld(scene.Options{MaxPlayersPerRealm: 192})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(w, opts)
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	clientOptions := []grpc.DialOption{grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials())}
	if len(interceptors) > 0 {
		clientOptions = append(clientOptions, grpc.WithUnaryInterceptor(interceptors[0]))
	}
	conn, err := grpc.NewClient("passthrough:///bufnet", clientOptions...)
	if err != nil {
		t.Fatal(err)
	}
	client := scenev1.NewSceneServiceClient(conn)
	return &client, func() { _ = conn.Close(); srv.Stop(); _ = lis.Close() }
}

func TestSceneRPCRejectsUnauthorized(t *testing.T) {
	client, closeServer := testServer(t, ServerOptions{Key: testKey})
	defer closeServer()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := (*client).Health(ctx, &scenev1.HealthRequest{}); status.Code(err).String() != "Unauthenticated" {
		t.Fatalf("unauthenticated call error = %v", err)
	}
	bad := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer wrong")
	if _, err := (*client).Health(bad, &scenev1.HealthRequest{}); status.Code(err).String() != "Unauthenticated" {
		t.Fatalf("wrong key call error = %v", err)
	}
	good := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+testKey)
	resp, err := (*client).Health(good, &scenev1.HealthRequest{})
	if err != nil || resp.GetStatus() != scenev1.Status_STATUS_OK {
		t.Fatalf("authorized Health = %v, %v", resp, err)
	}
}

func TestDynamicSceneRejectsCrossRealmRPC(t *testing.T) {
	client, closeServer := testServer(t, ServerOptions{Key: testKey, RealmID: 9})
	defer closeServer()
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+testKey)
	for _, realm := range []uint32{0, 8} {
		_, err := (*client).Enter(ctx, &scenev1.EnterRequest{Identity: &scenev1.Identity{RealmId: realm, PlayerId: 1, NodeId: "node", Epoch: 1, Generation: 1}, EnterSequence: 1})
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("realm %d Enter error = %v", realm, err)
		}
	}
}

func TestPollViewsResponseRespectsConfiguredMaxBytes(t *testing.T) {
	w, err := scene.NewWorld(scene.Options{MaxPlayersPerRealm: 192})
	if err != nil {
		t.Fatal(err)
	}
	maxBytes := w.MinimumAOIMessageBytes()
	srv, err := NewServer(w, ServerOptions{Key: testKey, MaxBytes: maxBytes})
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///poll-limit", grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(); srv.Stop(); _ = lis.Close() }()
	rpc := scenev1.NewSceneServiceClient(conn)
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+testKey)
	now := time.Now()
	refs := make([]*scenev1.ViewRef, 0, 192)
	for i := int64(1); i <= 192; i++ {
		id := &scenev1.Identity{RealmId: 1, PlayerId: i, NodeId: "n", Epoch: 1, Generation: 1}
		entered, err := w.Enter(&scenev1.EnterRequest{Identity: id, EnterSequence: 1}, now)
		if err != nil || entered.GetStatus() != scenev1.Status_STATUS_OK {
			t.Fatalf("Enter %d = %v, %v", i, entered, err)
		}
		view, err := rpc.ViewSnapshot(ctx, &scenev1.ViewSnapshotRequest{Identity: id, Membership: entered.GetMembership()})
		if err != nil {
			t.Fatalf("ViewSnapshot %d = %v", i, err)
		}
		if view.GetSnapshot().GetStreamSeq() == 0 {
			t.Fatalf("ViewSnapshot %d did not establish a sequence", i)
		}
		refs = append(refs, &scenev1.ViewRef{Identity: id, Membership: entered.GetMembership()})
	}
	// 一次权威位移令所有在同一 AOI 内的成员都需要更新该玩家位置。
	if _, err = w.Move(&scenev1.MoveRequest{Identity: refs[0].GetIdentity(), Membership: refs[0].GetMembership(), InputSequence: 1, DirectionX: 1}, now); err != nil {
		t.Fatal(err)
	}
	if err = w.TickContext(context.Background(), now.Add(100*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	request := &scenev1.PollViewsRequest{Views: refs}
	if proto.Size(request) >= maxBytes {
		t.Fatalf("test request size %d must be below MaxBytes %d", proto.Size(request), maxBytes)
	}
	first, err := rpc.PollViews(ctx, request)
	if err != nil {
		t.Fatalf("PollViews = %v", err)
	}
	if size := proto.Size(first); size > maxBytes {
		t.Fatalf("PollViews response size %d exceeds MaxBytes %d", size, maxBytes)
	}
	if len(first.GetUpdates()) == 0 || len(first.GetUpdates()) >= len(refs) {
		t.Fatalf("expected a nonempty bounded partial batch, got %d of %d", len(first.GetUpdates()), len(refs))
	}
	second, err := rpc.PollViews(ctx, request)
	if err != nil {
		t.Fatalf("second PollViews = %v", err)
	}
	if size := proto.Size(second); size > maxBytes {
		t.Fatalf("second PollViews response size %d exceeds MaxBytes %d", size, maxBytes)
	}
	if len(second.GetUpdates()) == 0 {
		t.Fatal("members omitted from the first bounded response lost their pending patch")
	}
}

func TestSceneRPCBombAndResultRPCsRequireBearer(t *testing.T) {
	client, closeServer := testServer(t, ServerOptions{Key: testKey})
	defer closeServer()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	methods := []func(context.Context) error{
		func(ctx context.Context) error {
			_, err := (*client).PlaceBomb(ctx, &scenev1.PlaceBombRequest{})
			return err
		},
		func(ctx context.Context) error {
			_, err := (*client).PendingResults(ctx, &scenev1.PendingResultsRequest{})
			return err
		},
		func(ctx context.Context) error {
			_, err := (*client).AckResult(ctx, &scenev1.AckResultRequest{})
			return err
		},
	}
	for i, call := range methods {
		if err := call(ctx); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("RPC %d without Bearer error = %v", i, err)
		}
	}
}

func TestSceneRPCPlaceBombCancellationAndTimeoutWhileWaitingForWorld(t *testing.T) {
	for _, tc := range []struct {
		name       string
		serverWait time.Duration
		cancelCall bool
		wantCode   codes.Code
	}{
		{name: "client cancellation", serverWait: time.Second, cancelCall: true, wantCode: codes.Canceled},
		{name: "server timeout", serverWait: 500 * time.Millisecond, wantCode: codes.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := mustWorld(t)
			now := time.Now()
			identities := []*scenev1.Identity{
				{RealmId: 7, PlayerId: 71, NodeId: "node", Epoch: 1, Generation: 1},
				{RealmId: 7, PlayerId: 72, NodeId: "node", Epoch: 1, Generation: 1},
			}
			memberships := make([]string, len(identities))
			for i, identity := range identities {
				entered, err := w.EnterContext(context.Background(), &scenev1.EnterRequest{Identity: identity, EnterSequence: 1}, now)
				if err != nil || entered.GetStatus() != scenev1.Status_STATUS_OK {
					t.Fatalf("prepare member %d: response=%v err=%v", i, entered, err)
				}
				memberships[i] = entered.GetMembership()
			}

			// 取走 World 的准入令牌，确保请求已进入服务端后会卡在 World 的可取消准入处。
			gateField := reflect.ValueOf(w).Elem().FieldByName("gate")
			gate := *(*chan struct{})(unsafe.Pointer(gateField.UnsafeAddr()))
			var token struct{}
			var ok bool
			select {
			case token = <-gate:
				ok = true
			default:
			}
			if !ok {
				t.Fatal("could not hold World admission token")
			}
			released := false
			releaseWorld := func() {
				if !released {
					gate <- token
					released = true
				}
			}
			defer releaseWorld()

			handlerStarted := make(chan struct{})
			handlerDone := make(chan struct{})
			serverContextDone := make(chan struct{})
			handlerResult := make(chan error, 1)
			base := newUnaryInterceptor(ServerOptions{Key: testKey, Timeout: tc.serverWait, MaxInFlight: 1, MaxBytes: defaultMaxBytes})
			observePlaceBomb := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
				if info.FullMethod == scenev1.SceneService_PlaceBomb_FullMethodName {
					wrapped := func(ctx context.Context, req any) (any, error) {
						close(handlerStarted)
						go func() { <-ctx.Done(); close(serverContextDone) }()
						return handler(ctx, req)
					}
					defer close(handlerDone)
					out, err := base(ctx, req, info, wrapped)
					handlerResult <- err
					return out, err
				}
				return base(ctx, req, info, handler)
			}
			srv := grpc.NewServer(grpc.UnaryInterceptor(observePlaceBomb))
			scenev1.RegisterSceneServiceServer(srv, &service{world: w})
			lis := bufconn.Listen(1 << 20)
			go func() { _ = srv.Serve(lis) }()
			conn, err := grpc.NewClient("passthrough:///bufnet",
				grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
				grpc.WithTransportCredentials(insecure.NewCredentials()))
			if err != nil {
				srv.Stop()
				_ = lis.Close()
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close(); srv.Stop(); _ = lis.Close() })
			client := scenev1.NewSceneServiceClient(conn)

			callCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			if tc.cancelCall {
				callCtx, cancel = context.WithCancel(callCtx)
			}
			callCtx = metadata.AppendToOutgoingContext(callCtx, "authorization", "Bearer "+testKey)
			result := make(chan error, 1)
			go func() {
				_, err := client.PlaceBomb(callCtx, &scenev1.PlaceBombRequest{Identity: identities[0], Membership: memberships[0], InputSequence: 1})
				result <- err
			}()
			select {
			case <-handlerStarted:
			case <-time.After(time.Second):
				cancel()
				releaseWorld()
				select {
				case err := <-result:
					t.Fatalf("PlaceBomb did not reach service handler: RPC error=%v", err)
				case <-time.After(time.Second):
					t.Fatal("PlaceBomb did not reach the service handler or return")
				}
			}
			// 让 handler 先尝试 World 准入；由于令牌仍被测试持有，此时只能由取消／超时唤醒。
			time.Sleep(20 * time.Millisecond)
			if tc.cancelCall {
				cancel()
			}
			select {
			case <-serverContextDone:
			case <-time.After(time.Second):
				releaseWorld()
				t.Fatal("server context did not receive cancellation or timeout while PlaceBomb waited for World")
			}
			select {
			case err := <-result:
				if status.Code(err) != tc.wantCode {
					t.Fatalf("PlaceBomb error=%v, want %v", err, tc.wantCode)
				}
			case <-time.After(time.Second):
				t.Fatal("PlaceBomb did not return after cancellation or timeout")
			}
			select {
			case <-handlerDone:
			case <-time.After(time.Second):
				t.Fatal("server handler did not finish while World admission remained blocked")
			}
			if err := <-handlerResult; status.Code(err) != tc.wantCode {
				t.Fatalf("server handler error=%v, want %v", err, tc.wantCode)
			}
			cancel()
			releaseWorld()
			snapshot, err := w.SnapshotContext(context.Background(), 7)
			if err != nil || len(snapshot.GetBombs()) != 0 {
				t.Fatalf("canceled request had late World side effect: bombs=%v err=%v", snapshot.GetBombs(), err)
			}
		})
	}
}

func TestSceneRPCDeadlineAndLimits(t *testing.T) {
	if _, err := NewServer(nil, ServerOptions{Key: testKey}); err == nil {
		t.Fatal("accepted nil world")
	}
	if _, err := NewServer(mustWorld(t), ServerOptions{Key: "short"}); err == nil {
		t.Fatal("accepted short key")
	}
	if _, err := NewServer(mustWorld(t), ServerOptions{Key: testKey, MaxInFlight: -1}); err == nil {
		t.Fatal("accepted invalid concurrency")
	}
	interceptor := newUnaryInterceptor(ServerOptions{Key: testKey, Timeout: 30 * time.Millisecond, MaxInFlight: 1, MaxBytes: 128})
	ctx := peer.NewContext(metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+testKey)), &peer.Peer{Addr: testPeerAddr{}})
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/test"}, func(ctx context.Context, _ any) (any, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		})
		done <- err
	}()
	<-started
	if err := <-done; status.Code(err).String() != "DeadlineExceeded" {
		t.Fatalf("server timeout error = %v", err)
	}

	client, closeServer := testServer(t, ServerOptions{Key: testKey})
	defer closeServer()
	callCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	callCtx = metadata.AppendToOutgoingContext(callCtx, "authorization", "Bearer "+testKey)
	large := &scenev1.MoveRequest{Membership: strings.Repeat("x", defaultMaxBytes+1)}
	_, err := (*client).Move(callCtx, large)
	if err == nil || status.Code(err).String() != "ResourceExhausted" {
		t.Fatalf("oversized request error = %v", err)
	}
	blocked, cancelBlocked := context.WithCancel(callCtx)
	cancelBlocked()
	_, err = (*client).Health(blocked, &scenev1.HealthRequest{})
	if err == nil {
		t.Fatal("canceled request unexpectedly succeeded")
	}
}

type testPeerAddr struct{}

func (testPeerAddr) Network() string { return "bufconn" }
func (testPeerAddr) String() string  { return "bufconn" }

func mustWorld(t *testing.T) *scene.World {
	t.Helper()
	w, err := scene.NewWorld(scene.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestSceneRPCEnterRetryAfterLostReply(t *testing.T) {
	var calls atomic.Int32
	lostReply := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		err := invoker(ctx, method, req, reply, cc, opts...)
		if method == scenev1.SceneService_Enter_FullMethodName && err == nil && calls.Add(1) == 1 {
			return errors.New("simulated lost reply")
		}
		return err
	}
	client, closeServer := testServer(t, ServerOptions{Key: testKey}, lostReply)
	defer closeServer()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+testKey)
	req := &scenev1.EnterRequest{Identity: &scenev1.Identity{RealmId: 1, PlayerId: 9, NodeId: "node", Epoch: 1, Generation: 1}, EnterSequence: 7}
	if _, err := (*client).Enter(ctx, req); err == nil {
		t.Fatal("first reply was not dropped")
	}
	b, err := (*client).Enter(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if b.GetMembership() == "" || b.GetSnapshot().GetVersion() != 1 {
		t.Fatalf("retry changed or duplicated enter: second=%v", b)
	}
	health, err := (*client).Health(ctx, &scenev1.HealthRequest{})
	if err != nil || health.GetMemberCount() != 1 {
		t.Fatalf("Health after retry = %v, %v", health, err)
	}
}

func TestSceneRPCShutdown(t *testing.T) {
	w := mustWorld(t)
	srv, err := NewServer(w, ServerOptions{Key: testKey})
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 20)
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///bufnet", grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	client := scenev1.NewSceneServiceClient(conn)
	readyCtx, readyCancel := context.WithTimeout(context.Background(), time.Second)
	readyCtx = metadata.AppendToOutgoingContext(readyCtx, "authorization", "Bearer "+testKey)
	if _, err := client.Health(readyCtx, &scenev1.HealthRequest{}); err != nil {
		readyCancel()
		t.Fatal(err)
	}
	readyCancel()
	srv.Stop()
	if err := <-serveDone; err != nil && err != grpc.ErrServerStopped {
		t.Fatalf("Serve exit = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+testKey)
	if _, err := client.Health(ctx, &scenev1.HealthRequest{}); err == nil {
		t.Fatal("call succeeded after shutdown")
	}
	_ = conn.Close()
	_ = lis.Close()
}

func TestSceneRPCClientRejectsNonLoopback(t *testing.T) {
	if _, err := NewClient(ClientOptions{Address: "0.0.0.0:9020", Key: testKey}); err == nil {
		t.Fatal("client accepted non-loopback address")
	}
}

func TestSceneRPCMaxInFlightRejects(t *testing.T) {
	interceptor := newUnaryInterceptor(ServerOptions{Key: testKey, MaxInFlight: 1, Timeout: time.Second})
	ctx := peer.NewContext(metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+testKey)), &peer.Peer{Addr: testPeerAddr{}})
	started := make(chan struct{})
	release := make(chan struct{})
	first := make(chan error, 1)
	go func() {
		_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{}, func(context.Context, any) (any, error) { close(started); <-release; return nil, nil })
		first <- err
	}()
	<-started
	_, err := interceptor(ctx, nil, &grpc.UnaryServerInfo{}, func(context.Context, any) (any, error) { t.Error("over-limit handler ran"); return nil, nil })
	if status.Code(err).String() != "ResourceExhausted" {
		t.Fatalf("over-limit error = %v", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
}
