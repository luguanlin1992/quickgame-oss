package app

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/platform/config"
	"example.local/demo/internal/storage/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	redis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"
)

func commandIntegrationSettings(t *testing.T) config.Config {
	t.Helper()
	dbURL, endpoints, redisURL := os.Getenv("GAME_TEST_DATABASE_URL"), os.Getenv("GAME_TEST_ETCD_ENDPOINTS"), os.Getenv("GAME_TEST_REDIS_URL")
	if dbURL == "" || endpoints == "" || redisURL == "" {
		t.Skip("requires isolated PostgreSQL, etcd and player-command Redis test endpoints")
	}
	if _, err := url.Parse(redisURL); err != nil {
		t.Fatal("invalid test Redis configuration")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal("database test configuration")
	}
	schema := fmt.Sprintf("like_test_%d", time.Now().UnixNano())
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		admin.Close()
		t.Fatal("create isolated test schema")
	}
	t.Cleanup(func() {
		if _, cleanupErr := admin.Exec(context.Background(), "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); cleanupErr != nil {
			t.Error("drop isolated test schema")
		}
		admin.Close()
	})
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal("database test configuration")
	}
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal("open isolated test schema")
	}
	if err = postgres.Migrate(ctx, pool); err != nil {
		pool.Close()
		t.Fatal("migrate isolated test schema")
	}
	pool.Close()
	cfg := settings(t)
	cfg.DatabaseURL = u.String()
	cfg.Push = config.PushConfig{Endpoints: strings.Split(endpoints, ","), Namespace: "test/" + schema, RPCKey: strings.Repeat("r", 32), LeaseTTL: 5, Timeout: time.Second, MaxInFlight: 16, MaxMessages: 64, MaxBytes: 256 << 10}
	cfg.Commands = config.CommandOptions{Enabled: true, RedisURL: redisURL, Namespace: "like:" + schema, MaxBodyBytes: 16 << 10, MaxMessages: 256, MaxFailedMessages: 128, Workers: 2, BatchSize: 8, EnqueueTimeout: time.Second, DeliveryTimeout: time.Second, ReadBlock: 50 * time.Millisecond, ClaimIdle: 3 * time.Second, RetryMin: 20 * time.Millisecond, RetryMax: 100 * time.Millisecond, MaxAttempts: 8, MaxAge: time.Minute}
	return cfg
}

func commandLogin(t *testing.T, a *App, id int64) net.Conn {
	t.Helper()
	return pushLogin(t, a, id)
}

func sendLike(t *testing.T, c net.Conn, requestID uint64, target int64, operation string) bool {
	t.Helper()
	res := exchange(t, c, requestID, uint32(gamev1.CommandSocialLike), &gamev1.SocialLikeRequest{RealmId: 1, PlayerId: target, OperationId: operation})
	if res.Code != 0 {
		t.Fatalf("like request rejected with code %d", res.Code)
	}
	var body gamev1.SocialLikeResponse
	if err := proto.Unmarshal(res.Body, &body); err != nil {
		t.Fatal("decode like response")
	}
	return body.Accepted
}

func sendLikeNext(t *testing.T, c net.Conn, requestID *uint64, target int64, operation string) bool {
	t.Helper()
	*requestID = *requestID + 1
	return sendLike(t, c, *requestID, target, operation)
}

func socialLikes(t *testing.T, c net.Conn, requestID uint64) int64 {
	t.Helper()
	res := exchange(t, c, requestID, uint32(gamev1.CommandSocialGet), &gamev1.SocialGetRequest{})
	if res.Code != 0 {
		t.Fatalf("social query failed with code %d", res.Code)
	}
	var body gamev1.SocialGetResponse
	if err := proto.Unmarshal(res.Body, &body); err != nil {
		t.Fatal("decode social query")
	}
	return body.Likes
}

func waitLikes(t *testing.T, c net.Conn, want int64, requestID *uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		*requestID = *requestID + 1
		if got := socialLikes(t, c, *requestID); got == want {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("点赞数未在期限内变成 %d", want)
}

func waitQueueEmpty(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stats, err := a.commands.queue.Stats(context.Background())
		if err == nil && stats.Queued == 0 && stats.Pending == 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("命令队列未完成清理")
}

func waitFailedCount(t *testing.T, a *App, greaterThan int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stats, err := a.commands.queue.Stats(context.Background())
		if err == nil && stats.Failed > greaterThan {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("命令未归档到失败 Stream")
}

func waitPlayerDetached(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stats := a.players.LifecycleStats()
		if stats.Online == 0 && stats.Offline > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("服务端未观察到连接断开：%+v", a.players.LifecycleStats())
}

func TestCommandsTwoNodeLikeLifecycle(t *testing.T) {
	cfg := commandIntegrationSettings(t)
	ctx := context.Background()
	parsedRedis, err := redis.ParseURL(cfg.Commands.RedisURL)
	if err != nil {
		t.Fatal("test Redis configuration")
	}
	cleanupRedis := redis.NewClient(parsedRedis)
	t.Cleanup(func() {
		defer cleanupRedis.Close()
		base := "playercmd:{" + cfg.Commands.Namespace + "}:"
		if err := cleanupRedis.Del(context.Background(), base+"work", base+"failed", base+"meta").Err(); err != nil {
			t.Error("清理本测试的 Redis 命名空间")
		}
	})
	a := startPushApp(t, cfg)
	b := startPushApp(t, cfg)
	// 只让 A 节点消费，目标 B 在线但由远端 RPC 执行，确保此场景覆盖跨节点路径。
	b.commands.worker.StopAdmission()
	if err := b.commands.worker.Drain(context.Background()); err != nil {
		t.Fatal("stop B command worker")
	}
	for _, id := range []int64{11, 12, 22, 33, 44, 55} {
		if err := postgres.New(a.database).InitPlayer(ctx, ownership.Key{RealmID: 1, PlayerID: id}, 0); err != nil {
			t.Fatal("seed isolated player")
		}
	}
	if _, err := a.database.Exec(ctx, "INSERT INTO player_social(realm_id,player_id,likes) VALUES (1,'44',$1)", int64(^uint64(0)>>1)); err != nil {
		t.Fatal("seed overflow player")
	}
	ca := commandLogin(t, a, 11)
	defer ca.Close()
	cLocal := commandLogin(t, a, 12)
	defer cLocal.Close()
	cb := commandLogin(t, b, 22)
	defer cb.Close()

	requestA, requestB := uint64(2), uint64(2)
	if !sendLikeNext(t, ca, &requestA, 22, "cross-node-1") {
		t.Fatal("cross-node like was not accepted")
	}
	waitLikes(t, cb, 1, &requestB)
	if !sendLikeNext(t, ca, &requestA, 22, "cross-node-1") {
		t.Fatal("replayed like was not accepted into the queue")
	}
	waitQueueEmpty(t, a)
	requestB++
	if got := socialLikes(t, cb, requestB); got != 1 {
		t.Fatalf("replayed operation changed likes to %d", got)
	}
	requestLocal := uint64(2)
	if !sendLikeNext(t, ca, &requestA, 12, "same-node-1") {
		t.Fatal("same-node like was not accepted")
	}
	waitLikes(t, cLocal, 1, &requestLocal)
	if !sendLikeNext(t, ca, &requestA, 11, "self-like-1") {
		t.Fatal("self like was not accepted")
	}
	waitLikes(t, ca, 1, &requestA)

	// 断线玩家仍由原节点 actor 持有，内部命令继续修改其工作副本。
	if err := cb.Close(); err != nil {
		t.Fatal("close target connection")
	}
	waitPlayerDetached(t, b)
	if !sendLikeNext(t, ca, &requestA, 22, "disconnected-1") {
		t.Fatal("disconnected like was not accepted")
	}
	waitQueueEmpty(t, a)
	cb = commandLogin(t, b, 22)
	defer cb.Close()
	requestB = 2
	waitLikes(t, cb, 2, &requestB)

	// 数据库中存在但从未登录的玩家由消费者离线激活。
	if !sendLikeNext(t, ca, &requestA, 33, "offline-1") {
		t.Fatal("offline like was not accepted")
	}
	var ownerApp *App
	ownerDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(ownerDeadline) {
		token, err := a.push.owner.Lookup(ctx, ownership.Key{RealmID: 1, PlayerID: 33})
		if err == nil {
			switch token.NodeID {
			case a.push.owner.NodeID():
				ownerApp = a
			case b.push.owner.NodeID():
				ownerApp = b
			}
			if ownerApp != nil {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if ownerApp == nil {
		t.Fatal("offline player was not activated on either node")
	}
	waitQueueEmpty(t, a)
	cOffline := commandLogin(t, ownerApp, 33)
	defer cOffline.Close()
	requestOffline := uint64(2)
	waitLikes(t, cOffline, 1, &requestOffline)

	// 空载荷未知字段仍进入操作摘要，同操作 ID 的异内容必须隔离到失败 Stream。
	message := playercmd.Message{Version: playercmd.Version, Source: ownership.Key{RealmID: 1, PlayerID: 11}, Target: ownership.Key{RealmID: 1, PlayerID: 22}, Command: 0x70000001, OperationID: "raw-conflict", CreatedAt: time.Now().UTC()}
	if _, err := a.commands.queue.Submit(ctx, message); err != nil {
		t.Fatal("submit first raw command")
	}
	waitQueueEmpty(t, a)
	requestB++
	waitLikes(t, cb, 3, &requestB)
	conflict := message
	conflict.CreatedAt = time.Now().UTC()
	conflict.Body = []byte{0x08, 0x01}
	statsBeforeConflict, err := a.commands.queue.Stats(ctx)
	if err != nil {
		t.Fatal("read failed-stream baseline")
	}
	if _, err := a.commands.queue.Submit(ctx, conflict); err != nil {
		t.Fatal("submit conflicting raw command")
	}
	waitFailedCount(t, a, statsBeforeConflict.Failed)
	requestB++
	if got := socialLikes(t, cb, requestB); got != 3 {
		t.Fatalf("conflicting replay changed likes to %d", got)
	}

	// 溢出在目标业务校验失败，不发布增加后的工作副本。
	cOverflow := commandLogin(t, b, 44)
	defer cOverflow.Close()
	statsBeforeOverflow, err := a.commands.queue.Stats(ctx)
	if err != nil {
		t.Fatal("read overflow failure baseline")
	}
	if !sendLikeNext(t, ca, &requestA, 44, "overflow-1") {
		t.Fatal("overflow like was not accepted before target validation")
	}
	waitFailedCount(t, a, statsBeforeOverflow.Failed)
	requestOverflow := uint64(2)
	requestOverflow++
	if got := socialLikes(t, cOverflow, requestOverflow); got != int64(^uint64(0)>>1) {
		t.Fatalf("overflow changed likes to %d", got)
	}

	// 用刚处理的新离线玩家验证 ACK 不代表数据库已保存；另一节点登录可以从旧持久副本接管。
	if !sendLikeNext(t, ca, &requestA, 55, "takeover-before-save") {
		t.Fatal("takeover proof was not accepted")
	}
	waitQueueEmpty(t, a)
	var persistedLikes int64
	if err := a.database.QueryRow(ctx, "SELECT COALESCE((SELECT likes FROM player_social WHERE realm_id=1 AND player_id='55'),0)").Scan(&persistedLikes); err != nil || persistedLikes != 0 {
		t.Fatalf("Deferred Applied 命令不应在保存周期前出现在数据库：likes=%d err=%v", persistedLikes, err)
	}
	currentOwner, err := a.push.owner.Lookup(ctx, ownership.Key{RealmID: 1, PlayerID: 55})
	if err != nil {
		t.Fatal("lookup proof player's owner")
	}
	takeoverApp := a
	if currentOwner.NodeID == a.push.owner.NodeID() {
		takeoverApp = b
	}
	cTakenOver := commandLogin(t, takeoverApp, 55)
	defer cTakenOver.Close()
	requestTakenOver := uint64(3) // pushLogin 已使用请求序号 1（登录）和 2（Ping）。
	if got := socialLikes(t, cTakenOver, requestTakenOver); got != 0 {
		t.Fatalf("未保存状态强制接管后应允许回档为0，得到%d", got)
	}
}
