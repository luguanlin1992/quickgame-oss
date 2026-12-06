//go:build sceneacceptance

package sceneacceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
)

// TestBattleTwoDemoProcesses 验证双进程战斗、结算持久化、榜单缓存恢复与自动重开。
func TestBattleTwoDemoProcesses(t *testing.T) {
	databaseURL := os.Getenv("GAME_TEST_DATABASE_URL")
	endpoints := os.Getenv("GAME_TEST_ETCD_ENDPOINTS")
	if strings.TrimSpace(databaseURL) == "" || strings.TrimSpace(endpoints) == "" {
		t.Fatal("真实战斗验收需要 GAME_TEST_DATABASE_URL 与 GAME_TEST_ETCD_ENDPOINTS")
	}

	redisServer, err := miniredis.Run()
	if err != nil {
		t.Fatalf("启动隔离排行榜 Redis 失败: %v", err)
	}
	t.Cleanup(redisServer.Close)

	demoDir := demoDirectory(t)
	workDir := t.TempDir()
	id := randomHex(t, 8)
	schema := "battle_test_" + id
	namespace := "test/battle-" + id
	isolatedURL := createTestSchema(t, databaseURL, schema)
	prepareTestDatabase(t, isolatedURL)
	installSettlementDelay(t, isolatedURL)
	sceneAddr, sceneKey := freeAddress(t), randomHex(t, 32)
	authKey, pushKey := randomHex(t, 32), randomHex(t, 32)
	realm := uint32(100000 + randomUint32(t)%3000000000)

	sceneBinary, serverBinary := filepath.Join(workDir, "scene-server"), filepath.Join(workDir, "server")
	buildBinary(t, demoDir, sceneBinary, "./cmd/scene-server")
	buildBinary(t, demoDir, serverBinary, "./cmd/server")
	sceneProcess := startProcess(t, sceneBinary, filepath.Join(workDir, "scene"), sceneEnvironment(sceneAddr, sceneKey))
	waitTCP(t, sceneAddr, sceneProcess)

	addr1, http1, push1 := freeAddress(t), freeAddress(t), freeAddress(t)
	addr2, http2, push2 := freeAddress(t), freeAddress(t), freeAddress(t)
	demoEnv := func(tcpAddr, httpAddr, pushAddr string) map[string]string {
		return map[string]string{
			"GAME_TCP_ADDR": tcpAddr, "GAME_HTTP_ADDR": httpAddr,
			"GAME_REALM_ID": fmt.Sprint(realm), "GAME_AUTH_KEY": authKey,
			"GAME_DATABASE_URL": isolatedURL, "GAME_ETCD_ENDPOINTS": endpoints, "GAME_ETCD_NAMESPACE": namespace,
			"GAME_PUSH_RPC_ADDR": pushAddr, "GAME_PUSH_RPC_ADVERTISE": "http://" + pushAddr, "GAME_PUSH_RPC_KEY": pushKey,
			"GAME_SCENE_ADDR": sceneAddr, "GAME_SCENE_RPC_KEY": sceneKey, "GAME_SCENE_TIMEOUT": "1s",
			"GAME_DB_MAX_CONNS": "8", "GAME_DB_MAX_INFLIGHT": "4", "GAME_PLAYER_SWEEP_INTERVAL": "1s", "GAME_SHUTDOWN_TIMEOUT": "3s",
			"GAME_LEADERBOARD_REDIS_URL": redisServerURL(redisServer), "GAME_LEADERBOARD_NAMESPACE": "test:" + id,
		}
	}
	demo1 := startProcess(t, serverBinary, filepath.Join(workDir, "demo-1"), demoEnv(addr1, http1, push1))
	demo2 := startProcess(t, serverBinary, filepath.Join(workDir, "demo-2"), demoEnv(addr2, http2, push2))
	waitReady(t, http1, demo1)
	waitReady(t, http2, demo2)
	a := loginClient(t, addr1, authKey, realm, 42001)
	b := loginClient(t, addr2, authKey, realm, 42002)
	t.Cleanup(a.close)
	t.Cleanup(b.close)
	enterA, enterB := enterScene(t, a, 1), enterScene(t, b, 1)
	startHeartbeats(a)
	startHeartbeats(b)
	assertEventually(t, "两名玩家进入同一场战斗", func() bool {
		sa, ea := a.snapshot()
		sb, eb := b.snapshot()
		return ea == nil && eb == nil && sa.GetPhase() == gamev1.BattlePhase_BATTLE_PHASE_ACTIVE && samePlayerIDs(sa, 42001, 42002) && samePlayerIDs(sb, 42001, 42002)
	})

	// 玩家 B 移出出生格所在的爆炸十字，A 留在出生点并分三批承受十次自伤。
	if err := b.exchange(gamev1.CommandSceneMove, &gamev1.SceneMoveRequest{Membership: enterB.Membership, InputSequence: 1, DirectionY: 1}); err != nil {
		t.Fatalf("安全移动失败: %v", err)
	}
	assertEventually(t, "玩家 B 离开爆炸范围", func() bool {
		s, err := b.snapshot()
		pa, pb := playerByID(s, 42001), playerByID(s, 42002)
		return err == nil && pa != nil && pb != nil && absFloat32(pb.GetX()-pa.GetX()) > 32 && absFloat32(pb.GetY()-pa.GetY()) > 32
	})
	// 移动输入闲置 500ms 后服务端自动归零；再确认位置稳定且 B 没有受到本局伤害。
	time.Sleep(600 * time.Millisecond)
	assertEventually(t, "移动输入过期后玩家 B 仍在爆炸范围外且满血", func() bool {
		s, err := a.snapshot()
		pa, pb := playerByID(s, 42001), playerByID(s, 42002)
		return err == nil && pa != nil && pb != nil && pb.GetHp() == 100 && absFloat32(pb.GetX()-pa.GetX()) > 32 && absFloat32(pb.GetY()-pa.GetY()) > 32
	})
	var resultBattleID string
	var publishedResult *gamev1.SceneBattleResult
	for batch, count := range []int{4, 4, 2} {
		var batchBombIDs map[string]struct{}
		var bombCenterX, bombCenterY float32
		for i := 0; i < count; i++ {
			resp := new(gamev1.ScenePlaceBombResponse)
			err := a.exchange(gamev1.CommandScenePlaceBomb, &gamev1.ScenePlaceBombRequest{Membership: enterA.Membership, InputSequence: uint64(batch*4 + i + 1)}, resp)
			if err != nil || !resp.GetAccepted() {
				snapshot, snapshotErr := a.snapshot()
				player := playerByID(snapshot, 42001)
				hp := uint32(0)
				if player != nil {
					hp = player.GetHp()
				}
				t.Fatalf("第 %d 批放弹被拒绝: accepted=%v err=%v phase=%s hp=%d bombs=%d snapshot_err=%v", batch+1, resp.GetAccepted(), err, snapshot.GetPhase(), hp, len(snapshot.GetBombs()), snapshotErr)
			}
		}
		assertEventually(t, fmt.Sprintf("第 %d 批炸弹在两个 demo 快照中一致", batch+1), func() bool {
			sa, errA := a.snapshot()
			sb, errB := b.snapshot()
			player := playerByID(sa, 42001)
			if errA != nil || errB != nil || player == nil || sa.GetPhase() != gamev1.BattlePhase_BATTLE_PHASE_ACTIVE || len(sa.GetBombs()) != count || len(sb.GetBombs()) != count || !sameBombs(sa.GetBombs(), sb.GetBombs()) || !allBombsOwnedBy(sa.GetBombs(), 42001) || !allBombsAt(sa.GetBombs(), player.GetX(), player.GetY()) || player.GetX() != 32 || player.GetY() != 32 {
				return false
			}
			batchBombIDs = make(map[string]struct{}, count)
			for _, bomb := range sa.GetBombs() {
				batchBombIDs[bomb.GetBombId()] = struct{}{}
			}
			bombCenterX, bombCenterY = player.GetX(), player.GetY()
			return len(batchBombIDs) == count
		})
		if batch < 2 {
			assertEventually(t, fmt.Sprintf("第 %d 批爆炸伤害结算", batch+1), func() bool {
				sa, errA := a.snapshot()
				sb, errB := b.snapshot()
				pa, pb := playerByID(sa, 42001), playerByID(sa, 42002)
				qa, qb := playerByID(sb, 42001), playerByID(sb, 42002)
				expectedHP := uint32(100 - 40*(batch+1))
				return errA == nil && errB == nil && sa.GetPhase() == gamev1.BattlePhase_BATTLE_PHASE_ACTIVE && sb.GetPhase() == sa.GetPhase() && len(sa.GetBombs()) == 0 && len(sb.GetBombs()) == 0 && pa != nil && pb != nil && qa != nil && qb != nil && pa.GetHp() == expectedHP && qa.GetHp() == expectedHP && pb.GetHp() == 100 && qb.GetHp() == 100 && absFloat32(pb.GetX()-pa.GetX()) > 32 && absFloat32(pb.GetY()-pa.GetY()) > 32
			}, 5*time.Second)
			assertExplosionVisible(t, a, b, batchBombIDs, bombCenterX, bombCenterY)
		}
	}
	assertEventually(t, "进入待结算阶段", func() bool {
		sa, errA := a.snapshot()
		sb, errB := b.snapshot()
		return errA == nil && errB == nil && sa.GetPhase() == gamev1.BattlePhase_BATTLE_PHASE_SETTLING && sb.GetPhase() == sa.GetPhase() && sa.GetBattleId() == sb.GetBattleId() && sa.GetResult() == nil && sb.GetResult() == nil
	}, 5*time.Second)
	preCommitCtx, preCommitCancel := context.WithTimeout(context.Background(), 2*time.Second)
	preCommit, err := pgxpool.New(preCommitCtx, isolatedURL)
	if err != nil {
		preCommitCancel()
		t.Fatal("打开结算提交前检查连接失败")
	}
	var uncommittedResults int
	queryErr := preCommit.QueryRow(preCommitCtx, `SELECT count(*) FROM battle_results WHERE realm_id=$1`, int64(realm)).Scan(&uncommittedResults)
	preCommit.Close()
	preCommitCancel()
	if queryErr != nil || uncommittedResults != 0 {
		t.Fatalf("数据库提交前结果已可见: count=%d err=%v", uncommittedResults, queryErr)
	}
	var finishedAt time.Time
	assertEventually(t, "战斗结果写入 PostgreSQL 并由场景确认发布到两个 demo", func() bool {
		sa, errA := a.snapshot()
		sb, errB := b.snapshot()
		if errA != nil || errB != nil || sa.GetResult() == nil || sb.GetResult() == nil || sa.GetPhase() != gamev1.BattlePhase_BATTLE_PHASE_FINISHED || sb.GetPhase() != sa.GetPhase() || !proto.Equal(sa.GetResult(), sb.GetResult()) {
			return false
		}
		resultBattleID = sa.GetResult().GetBattleId()
		publishedResult = proto.Clone(sa.GetResult()).(*gamev1.SceneBattleResult)
		finishedAt = time.Now()
		return resultBattleID != ""
	}, 12*time.Second)

	dbPoolCtx, dbPoolCancel := context.WithTimeout(context.Background(), 3*time.Second)
	pool, err := pgxpool.New(dbPoolCtx, isolatedURL)
	dbPoolCancel()
	if err != nil {
		t.Fatal("打开战斗结果检查连接失败")
	}
	defer pool.Close()
	dbCtx, dbCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dbCancel()
	var winner string
	if err := pool.QueryRow(dbCtx, `SELECT winner_id FROM battle_results WHERE realm_id=$1 AND battle_id=$2`, int64(realm), resultBattleID).Scan(&winner); err != nil {
		t.Fatalf("战斗结果未持久化: %v", err)
	}
	if winner != "42002" {
		t.Fatalf("胜者不符合预期: %s", winner)
	}
	var participants int
	if err := pool.QueryRow(dbCtx, `SELECT count(*) FROM battle_result_players WHERE realm_id=$1 AND battle_id=$2`, int64(realm), resultBattleID).Scan(&participants); err != nil || participants != 2 {
		t.Fatalf("参与者记录错误: count=%d err=%v", participants, err)
	}
	type participantRecord struct {
		hp    int32
		alive bool
		left  bool
	}
	participantsByID := make(map[string]participantRecord, 2)
	rows, err := pool.Query(dbCtx, `SELECT player_id, final_hp, alive, "left" FROM battle_result_players WHERE realm_id=$1 AND battle_id=$2`, int64(realm), resultBattleID)
	if err != nil {
		t.Fatalf("读取战斗参与者结果失败: %v", err)
	}
	for rows.Next() {
		var id string
		var participant participantRecord
		if err := rows.Scan(&id, &participant.hp, &participant.alive, &participant.left); err != nil {
			rows.Close()
			t.Fatalf("读取战斗参与者字段失败: %v", err)
		}
		participantsByID[id] = participant
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatalf("遍历战斗参与者失败: %v", err)
	}
	rows.Close()
	participantA, hasA := participantsByID["42001"]
	participantB, hasB := participantsByID["42002"]
	if len(participantsByID) != 2 || !hasA || !hasB || participantA != (participantRecord{hp: 0, alive: false, left: false}) || participantB != (participantRecord{hp: 100, alive: true, left: false}) {
		t.Fatalf("战斗参与者最终状态不符: %+v", participantsByID)
	}
	var wins int64
	if err := pool.QueryRow(dbCtx, `SELECT wins FROM battle_win_counts WHERE realm_id=$1 AND player_id='42002'`, int64(realm)).Scan(&wins); err != nil || wins != 1 {
		t.Fatalf("胜场计数错误: wins=%d err=%v", wins, err)
	}
	var boardRevision int64
	if err := pool.QueryRow(dbCtx, `SELECT revision FROM battle_leaderboard_revisions WHERE realm_id=$1`, int64(realm)).Scan(&boardRevision); err != nil || boardRevision != 1 {
		t.Fatalf("排行榜修订号错误: revision=%d err=%v", boardRevision, err)
	}

	boards := make([]*gamev1.SceneLeaderboardResponse, 0, 2)
	for _, client := range []*sceneClient{a, b} {
		resp := new(gamev1.SceneLeaderboardResponse)
		if err := client.exchange(gamev1.CommandSceneLeaderboard, &gamev1.SceneLeaderboardRequest{}, resp); err != nil {
			t.Fatalf("查询胜场榜失败: %v", err)
		}
		if len(resp.GetEntries()) != 1 || !leaderboardHas(resp, 42002, 1) || leaderboardHas(resp, 42001, 1) {
			t.Fatalf("胜场榜结果不正确: %v", resp.GetEntries())
		}
		boards = append(boards, resp)
	}
	if !proto.Equal(boards[0], boards[1]) {
		t.Fatalf("两个 demo 查询的排行榜内容不一致: A=%v B=%v", boards[0].GetEntries(), boards[1].GetEntries())
	}
	redisServer.FlushAll()
	cacheKey := fmt.Sprintf("test:%s:leaderboard:%d", id, realm)
	if redisServer.Exists(cacheKey) {
		t.Fatal("清空 Redis 后排行榜缓存键仍存在")
	}
	resp := new(gamev1.SceneLeaderboardResponse)
	if err := a.exchange(gamev1.CommandSceneLeaderboard, &gamev1.SceneLeaderboardRequest{}, resp); err != nil || !leaderboardHas(resp, 42002, 1) {
		t.Fatalf("删除 Redis 榜单后未从 PostgreSQL 恢复: err=%v entries=%v", err, resp.GetEntries())
	}
	cached, cacheErr := redisServer.Get(cacheKey)
	var cachePayload struct {
		Revision int64 `json:"revision"`
		Entries  []struct {
			PlayerID int64 `json:"PlayerID"`
			Wins     int64 `json:"Wins"`
		} `json:"entries"`
	}
	if cacheErr != nil || json.Unmarshal([]byte(cached), &cachePayload) != nil || cachePayload.Revision != boardRevision || len(cachePayload.Entries) != 1 || cachePayload.Entries[0].PlayerID != 42002 || cachePayload.Entries[0].Wins != 1 {
		t.Fatalf("Redis 查询后未回填正确的 revision/entries: key_present=%v revision=%d entries=%v err=%v", redisServer.Exists(cacheKey), cachePayload.Revision, cachePayload.Entries, cacheErr)
	}
	const minimumObservedDisplay = 2500 * time.Millisecond // 首次看到 FINISHED 晚于 ACK，留 500ms 轮询容差。
	if time.Since(finishedAt) < minimumObservedDisplay {
		time.Sleep(minimumObservedDisplay - time.Since(finishedAt))
	}
	for _, client := range []*sceneClient{a, b} {
		snapshot, err := client.snapshot()
		if err != nil || snapshot.GetPhase() != gamev1.BattlePhase_BATTLE_PHASE_FINISHED || snapshot.GetBattleId() != resultBattleID || !proto.Equal(snapshot.GetResult(), publishedResult) {
			t.Fatalf("三秒展示期状态或结果不一致: phase=%s battle_id=%s result=%v err=%v", snapshot.GetPhase(), snapshot.GetBattleId(), snapshot.GetResult(), err)
		}
	}
	assertEventually(t, "战后等待期结束并以满血自动开新局", func() bool {
		s, err := b.snapshot()
		pa, pb := playerByID(s, 42001), playerByID(s, 42002)
		return err == nil && time.Since(finishedAt) >= minimumObservedDisplay && s.GetPhase() == gamev1.BattlePhase_BATTLE_PHASE_ACTIVE && pa != nil && pb != nil && pa.GetHp() == 100 && pb.GetHp() == 100 && s.GetBattleId() != resultBattleID
	}, 8*time.Second)
}

func absFloat32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func redisServerURL(server *miniredis.Miniredis) string {
	parsed := url.URL{Scheme: "redis", Host: server.Addr()}
	return parsed.String()
}

func leaderboardHas(response *gamev1.SceneLeaderboardResponse, playerID int64, wins int64) bool {
	for _, entry := range response.GetEntries() {
		if entry.GetPlayerId() == playerID && entry.GetWins() == wins {
			return true
		}
	}
	return false
}

func sameBombs(a, b []*gamev1.SceneBomb) bool {
	if len(a) != len(b) {
		return false
	}
	byID := make(map[string]*gamev1.SceneBomb, len(a))
	for _, bomb := range a {
		byID[bomb.GetBombId()] = bomb
	}
	for _, bomb := range b {
		other := byID[bomb.GetBombId()]
		if other == nil || bomb.GetOwnerId() != other.GetOwnerId() || bomb.GetX() != other.GetX() || bomb.GetY() != other.GetY() {
			return false
		}
	}
	return true
}

func allBombsOwnedBy(bombs []*gamev1.SceneBomb, owner int64) bool {
	for _, bomb := range bombs {
		if bomb.GetBombId() == "" || bomb.GetOwnerId() != owner {
			return false
		}
	}
	return true
}

func allBombsAt(bombs []*gamev1.SceneBomb, x, y float32) bool {
	for _, bomb := range bombs {
		if bomb.GetX() != x || bomb.GetY() != y {
			return false
		}
	}
	return true
}

// assertExplosionVisible 在 500ms 显示窗口内轮询两端快照，验证爆炸 ID 与权威弹位一致。
func assertExplosionVisible(t *testing.T, a, b *sceneClient, bombIDs map[string]struct{}, x, y float32) {
	t.Helper()
	assertEventually(t, "两个 demo 在爆炸显示窗口看到相同的本批爆炸", func() bool {
		sa, errA := a.snapshot()
		sb, errB := b.snapshot()
		return errA == nil && errB == nil && sameExplosions(sa.GetExplosions(), sb.GetExplosions()) && explosionsAtBombs(sa.GetExplosions(), bombIDs, x, y)
	}, 400*time.Millisecond)
}

func sameExplosions(a, b []*gamev1.SceneExplosion) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	byID := make(map[string]*gamev1.SceneExplosion, len(a))
	for _, explosion := range a {
		byID[explosion.GetBombId()] = explosion
	}
	for _, explosion := range b {
		other := byID[explosion.GetBombId()]
		if other == nil || explosion.GetX() != other.GetX() || explosion.GetY() != other.GetY() {
			return false
		}
	}
	return true
}

func explosionsAtBombs(explosions []*gamev1.SceneExplosion, bombIDs map[string]struct{}, x, y float32) bool {
	if len(explosions) == 0 {
		return false
	}
	for _, explosion := range explosions {
		if _, ok := bombIDs[explosion.GetBombId()]; !ok || explosion.GetX() != x || explosion.GetY() != y {
			return false
		}
	}
	return true
}

// installSettlementDelay 为真实结算事务增加短暂的提交前观察窗口；严格 ACK 前语义由 app 单元测试覆盖。
func installSettlementDelay(t *testing.T, databaseURL string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal("打开结算时序检查连接失败")
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `
CREATE FUNCTION delay_battle_acceptance_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pg_sleep(0.2);
  RETURN NEW;
END $$;
CREATE TRIGGER delay_battle_acceptance_insert
BEFORE INSERT ON battle_result_players
FOR EACH ROW EXECUTE FUNCTION delay_battle_acceptance_insert();`)
	if err != nil {
		t.Fatalf("安装结算时序观察触发器失败: %v", err)
	}
}
