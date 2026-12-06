package app

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	mathrand "math/rand"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	commandv1 "example.local/demo/gen/command/v1"
	"example.local/demo/internal/game"
	"example.local/demo/internal/game/social"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/player"
	"example.local/demo/internal/storage/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/discovery"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	coreplayer "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/actor"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	commandredis "github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd/redis"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/session"
	redis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"
)

const capacityMessages = 120

type queryCounter struct{ calls atomic.Int64 }

func (q *queryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	q.calls.Add(1)
	return ctx
}
func (*queryCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

type capacityDirectory struct{}

func (capacityDirectory) Node(context.Context, string) (discovery.Node, error) {
	return discovery.Node{}, discovery.ErrNotFound
}
func (capacityDirectory) Route(context.Context, ownership.Key) (discovery.Route, error) {
	return discovery.Route{}, discovery.ErrNotFound
}
func (capacityDirectory) Publish(context.Context, discovery.Route) error { return nil }
func (capacityDirectory) Remove(context.Context, discovery.Route) error  { return nil }

type capacityForwarder struct{}

func (capacityForwarder) Forward(context.Context, discovery.Node, playercmd.Delivery) error {
	return playercmd.ErrUnavailable
}

type measuredExecutor struct {
	inner playercmd.Executor
	mu    sync.Mutex
	start map[string]time.Time
	apply []time.Duration
	done  atomic.Int64
}

func (e *measuredExecutor) Execute(ctx context.Context, message playercmd.Message) error {
	err := e.inner.Execute(ctx, message)
	if err == nil {
		e.mu.Lock()
		if at, ok := e.start[message.OperationID]; ok {
			e.apply = append(e.apply, time.Since(at))
		}
		e.mu.Unlock()
		e.done.Add(1)
	}
	return err
}

func (e *measuredExecutor) accepted(operation string, at time.Time) {
	e.mu.Lock()
	e.start[operation] = at
	e.mu.Unlock()
}

func (e *measuredExecutor) latencies() []time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]time.Duration(nil), e.apply...)
}

func TestPlayerCommandCapacityMeasurements(t *testing.T) {
	if testing.Short() {
		t.Skip("capacity measurement uses isolated PostgreSQL and Redis")
	}
	redisURL := strings.TrimSpace(gotenv("GAME_TEST_REDIS_URL"))
	if redisURL == "" || strings.TrimSpace(gotenv("GAME_TEST_DATABASE_URL")) == "" {
		t.Skip("requires isolated PostgreSQL and player-command Redis test endpoints")
	}
	for _, scenario := range []string{"hot-online", "cold-offline", "hotspot", "uniform"} {
		t.Run(scenario, func(t *testing.T) { runCapacityScenario(t, scenario) })
	}
}

func runCapacityScenario(t *testing.T, scenario string) {
	t.Helper()
	cfg := settings(t)
	dbURL := strings.TrimSpace(gotenv("GAME_TEST_DATABASE_URL"))
	redisURL := strings.TrimSpace(gotenv("GAME_TEST_REDIS_URL"))
	admin, err := pgxpool.New(context.Background(), dbURL)
	if err != nil {
		t.Fatal("数据库测试配置无效")
	}
	schema := "pc_capacity_" + randomSuffix(t)
	if _, err := admin.Exec(context.Background(), "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		admin.Close()
		t.Fatal("无法创建隔离 schema")
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
			t.Error("无法清理本测试 schema")
		}
		admin.Close()
	})
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal("数据库测试配置无效")
	}
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	tracer := new(queryCounter)
	poolConfig, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		t.Fatal("数据库测试配置无效")
	}
	poolConfig.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(context.Background(), poolConfig)
	if err != nil {
		t.Fatal("无法创建隔离数据库连接池")
	}
	t.Cleanup(pool.Close)
	if err := postgres.Migrate(context.Background(), pool); err != nil {
		t.Fatal("隔离 schema 迁移失败")
	}
	owner, err := postgres.NewCoordinator(pool)
	if err != nil {
		t.Fatal(err)
	}
	writeback, err := postgres.NewWriteback(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), postgres.CacheLimits{})
	if err != nil {
		t.Fatal(err)
	}
	signer, err := auth.New([]byte(cfg.AuthKey), cfg.RealmID)
	if err != nil {
		t.Fatal(err)
	}
	registry := playercmd.NewRegistry[state.Player](16 << 10)
	if err := social.RegisterCommands(registry); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	service, err := player.New(signer, actor.Options{MailboxSize: cfg.MailboxSize, MailboxBytes: cfg.MailboxBytes, MaxKeys: cfg.MaxPlayers, MaxQueued: cfg.MaxQueued, MaxQueuedBytes: cfg.MaxQueuedBytes}, slog.New(slog.NewTextHandler(io.Discard, nil)),
		player.WithStore(writeback, cfg.MaxFrameBytes),
		player.WithWriteback(coreplayer.WritebackOptions{Interval: time.Hour, BatchSize: 256, Timeout: time.Second}),
		player.WithOwnership(owner),
		player.WithLifecycle(player.LifecycleOptions{IdleTimeout: time.Hour}),
		func(o *coreplayer.Options[state.Player]) {
			o.Internal, o.IdleOwnership, o.NodeID = registry, owner, owner.NodeID()
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	clientOptions, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal("Redis 测试配置无效")
	}
	clientOptions.MaxRetries = -1
	client := redis.NewClient(clientOptions)
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Fatal("专用 Redis 不可用")
	}
	namespace := "capacity:" + scenario + ":" + schema
	queue, err := commandredis.NewQueue(client, commandredis.Options{Namespace: namespace, Group: "game", MaxEntries: 1000, MaxFailedEntries: 100, MaxBodyBytes: 16 << 10, ReadBlock: 20 * time.Millisecond, ClaimIdle: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.Initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		base := "playercmd:{" + namespace + "}:"
		if err := client.Del(context.Background(), base+"work", base+"failed", base+"meta").Err(); err != nil {
			t.Error("清理本测试 Redis namespace 失败")
		}
	})
	router, err := playercmd.NewRouter(playercmd.RouterOptions{Directory: capacityDirectory{}, Locator: owner, Local: service, Activator: service, Forwarder: capacityForwarder{}, NodeID: owner.NodeID(), Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	measured := &measuredExecutor{inner: router, start: make(map[string]time.Time)}
	worker, err := playercmd.NewWorker(queue, measured, playercmd.WorkerOptions{ConsumerPrefix: "capacity-test", Concurrency: 4, BatchSize: 8, AttemptTimeout: time.Second, RetryMin: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond, MaxAttempts: 8, MaxAge: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		worker.StopAdmission()
		_ = worker.Drain(context.Background())
		_ = service.Drain(context.Background())
		_ = owner.Release(context.Background())
	})
	targets := capacityTargets(scenario)
	for _, id := range uniqueIDs(targets) {
		if err := postgres.New(pool).InitPlayer(context.Background(), ownership.Key{RealmID: 1, PlayerID: id}, 0); err != nil {
			t.Fatal("创建隔离玩家失败")
		}
	}
	if scenario == "hot-online" {
		ticket, err := signer.Sign(targets[0], time.Now(), time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		hotSession := session.New(uint64(targets[0]))
		body, _ := proto.Marshal(&frameworkv1.LoginRequest{Ticket: ticket})
		login := service.Handle(context.Background(), hotSession, &frameworkv1.Envelope{ProtocolVersion: 1, Kind: frameworkv1.Kind_KIND_REQUEST, Command: 1, RequestId: 1, Body: body})
		if login.Code != 0 {
			t.Fatalf("热玩家登录失败：%d", login.Code)
		}
		warmBody, _ := proto.Marshal(&gamev1.SocialGetRequest{})
		warm := service.Handle(context.Background(), hotSession, &frameworkv1.Envelope{ProtocolVersion: 1, Kind: frameworkv1.Kind_KIND_REQUEST, Command: uint32(gamev1.CommandSocialGet), RequestId: 2, Body: warmBody})
		if warm.Code != 0 {
			t.Fatalf("热玩家实体预热失败：%d", warm.Code)
		}
	}
	tracer.calls.Store(0) // 采样前的迁移、预置和热在线登录不计入命令数据库调用量。
	body, err := proto.Marshal(&commandv1.LikeReceived{})
	if err != nil {
		t.Fatal(err)
	}
	accepted := make([]time.Duration, 0, capacityMessages)
	seed := mathrand.New(mathrand.NewSource(20261017))
	started := time.Now()
	for i := 0; i < capacityMessages; i++ {
		index := i
		if scenario == "uniform" {
			index = seed.Intn(len(targets))
		}
		operation := fmt.Sprintf("%s-%03d", scenario, i)
		message := playercmd.Message{Version: playercmd.Version, Source: ownership.Key{RealmID: 1, PlayerID: 700001}, Target: ownership.Key{RealmID: 1, PlayerID: targets[index]}, Command: 0x70000001, OperationID: operation, CreatedAt: time.Now().UTC(), Body: body}
		at := time.Now()
		measured.accepted(operation, at)
		if _, err := queue.Submit(context.Background(), message); err != nil {
			t.Fatalf("Redis 接纳第 %d 条命令失败：%v", i, err)
		}
		accepted = append(accepted, time.Since(at))
	}
	lastSubmit := time.Now()
	deadline := time.Now().Add(30 * time.Second)
	for measured.done.Load() < capacityMessages && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if measured.done.Load() != capacityMessages {
		t.Fatalf("仅 %d/%d 条命令成功 Applied", measured.done.Load(), capacityMessages)
	}
	drained := false
	for time.Now().Before(deadline) {
		stats, err := queue.Stats(context.Background())
		if err == nil && stats.Queued == 0 && stats.Pending == 0 {
			drained = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !drained {
		t.Fatalf("Applied 后队列仍未排空：%+v", func() any { v, _ := queue.Stats(context.Background()); return v }())
	}
	wall := time.Since(started)
	backlogDrain := time.Since(lastSubmit)
	apply := measured.latencies()
	if len(apply) != capacityMessages {
		t.Fatalf("Applied latency 样本数=%d，期望%d", len(apply), capacityMessages)
	}
	dbCalls := tracer.calls.Load()
	t.Logf("环境 go=%s/%s cpu=%d seed=20261017 messages=%d workers=4; 场景=%s", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), capacityMessages, scenario)
	t.Logf("Accepted queue-submit p50=%s p95=%s p99=%s; Applied submit-to-executor-return p50=%s p95=%s p99=%s; throughput=%.1f commands/s; post-submit backlog drain=%s; DB traced query calls=%d (%.2f/command); wall=%s",
		percentile(append([]time.Duration(nil), accepted...), .50), percentile(append([]time.Duration(nil), accepted...), .95), percentile(append([]time.Duration(nil), accepted...), .99),
		percentile(append([]time.Duration(nil), apply...), .50), percentile(append([]time.Duration(nil), apply...), .95), percentile(append([]time.Duration(nil), apply...), .99),
		float64(capacityMessages)/wall.Seconds(), backlogDrain, dbCalls, float64(dbCalls)/capacityMessages, wall)
}

func capacityTargets(scenario string) []int64 {
	if scenario == "uniform" || scenario == "cold-offline" {
		ids := make([]int64, capacityMessages)
		for i := range ids {
			base := int64(810000)
			if scenario == "uniform" {
				base = 820000
			}
			ids[i] = base + int64(i)
		}
		return ids
	}
	id := map[string]int64{"hot-online": 800001, "cold-offline": 800002, "hotspot": 800003}[scenario]
	ids := make([]int64, capacityMessages)
	for i := range ids {
		ids[i] = id
	}
	return ids
}

func uniqueIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			unique = append(unique, id)
		}
	}
	return unique
}

func socialRoutes() (*dispatch.Router[state.Player], error) { return game.Routes() }

// gotenv 在测试中只读取测试专用 URL；调用方不会把其值写入日志。
func gotenv(name string) string { return os.Getenv(name) }

func randomSuffix(t *testing.T) string {
	t.Helper()
	var b [8]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b[:])
}

func percentile(values []time.Duration, p float64) time.Duration {
	if len(values) == 0 {
		return 0
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	index := int(float64(len(values)-1) * p)
	return values[index]
}
