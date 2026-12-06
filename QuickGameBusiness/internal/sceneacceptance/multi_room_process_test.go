//go:build sceneacceptance

package sceneacceptance

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/platform/config"
	"example.local/demo/internal/sceneregistry"
)

// TestTwoSceneRoomsProcesses 验证两个独立 scene-server 的发现、隔离、故障恢复和重启代次。
// 只有显式提供隔离测试依赖时才运行，避免误连开发或生产数据库与 etcd。
func TestTwoSceneRoomsProcesses(t *testing.T) {
	databaseURL, endpoints := os.Getenv("GAME_TEST_DATABASE_URL"), os.Getenv("GAME_TEST_ETCD_ENDPOINTS")
	if databaseURL == "" || endpoints == "" {
		t.Skip("需显式提供隔离的 GAME_TEST_DATABASE_URL 与 GAME_TEST_ETCD_ENDPOINTS")
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("当前执行环境不允许绑定 loopback socket，跳过多进程验收：%v", err)
	}
	_ = probe.Close()

	demoDir, workDir := demoDirectory(t), t.TempDir()
	testID := randomHex(t, 8)
	schema := "scene_rooms_" + testID
	namespace := "test/scene-rooms-" + testID
	isolatedURL := createTestSchema(t, databaseURL, schema)
	prepareTestDatabase(t, isolatedURL)
	var realm uint32 = 100000 + randomUint32(t)%3000000000
	authKey, pushKey, sceneKey := randomHex(t, 32), randomHex(t, 32), randomHex(t, 32)
	etcdEnv := map[string]string{"GAME_ETCD_ENDPOINTS": endpoints, "GAME_ETCD_NAMESPACE": namespace, "GAME_ETCD_LEASE_TTL": "5"}

	type roomProcess struct {
		id, name, addr string
		key            string
		process        *childProcess
	}
	rooms := []*roomProcess{
		{id: "alpha", name: "一号房", addr: freeAddress(t), key: sceneKey},
		{id: "beta", name: "二号房", addr: freeAddress(t), key: sceneKey},
	}
	buildBinary(t, demoDir, filepath.Join(workDir, "scene-server"), "./cmd/scene-server")
	buildBinary(t, demoDir, filepath.Join(workDir, "server"), "./cmd/server")
	sceneBinary, serverBinary := filepath.Join(workDir, "scene-server"), filepath.Join(workDir, "server")
	startRoom := func(room *roomProcess, label string) {
		env := map[string]string{
			"GAME_SCENE_ADDR": room.addr, "GAME_SCENE_RPC_KEY": room.key,
			"GAME_SCENE_ROOM_ID": room.id, "GAME_SCENE_ROOM_NAME": room.name,
			"GAME_SCENE_REALM_ID": fmt.Sprint(realm),
		}
		for k, v := range etcdEnv {
			env[k] = v
		}
		room.process = startProcess(t, sceneBinary, filepath.Join(workDir, "room-"+label), env)
		waitTCP(t, room.addr, room.process, room.key)
	}
	for _, room := range rooms {
		startRoom(room, "initial-"+room.id)
	}

	demoAddr, httpAddr, pushAddr := freeAddress(t), freeAddress(t), freeAddress(t)
	demoEnv := map[string]string{
		"GAME_TCP_ADDR": demoAddr, "GAME_HTTP_ADDR": httpAddr,
		"GAME_REALM_ID": fmt.Sprint(realm), "GAME_AUTH_KEY": authKey,
		"GAME_DATABASE_URL": isolatedURL, "GAME_PUSH_RPC_ADDR": pushAddr,
		"GAME_PUSH_RPC_ADVERTISE": "http://" + pushAddr, "GAME_PUSH_RPC_KEY": pushKey,
		"GAME_SCENE_DISCOVERY": "true", "GAME_SCENE_TIMEOUT": "1s",
		"GAME_SCENE_RPC_KEY": sceneKey,
		"GAME_DB_MAX_CONNS":  "8", "GAME_DB_MAX_INFLIGHT": "4",
		"GAME_PLAYER_SWEEP_INTERVAL": "1s", "GAME_SHUTDOWN_TIMEOUT": "3s",
	}
	for k, v := range etcdEnv {
		demoEnv[k] = v
	}
	demo := startProcess(t, serverBinary, filepath.Join(workDir, "demo"), demoEnv)
	waitReady(t, httpAddr, demo)

	a, b, c := loginClient(t, demoAddr, authKey, realm, 51001), loginClient(t, demoAddr, authKey, realm, 51002), loginClient(t, demoAddr, authKey, realm, 51003)
	defer a.close()
	defer b.close()
	defer c.close()
	list := roomList(t, a)
	if len(list.GetRooms()) != 2 || list.GetRooms()[0].GetRoomId() != "alpha" || list.GetRooms()[1].GetRoomId() != "beta" {
		t.Fatalf("demo 应仅通过房间列表 API 返回两个公开房间：%v", list.GetRooms())
	}
	if other := roomList(t, b); len(other.GetRooms()) != 2 {
		t.Fatalf("第二个客户端也应从 demo 看到两个房间，实际为 %d 个", len(other.GetRooms()))
	}
	enterA := enterRoomScene(t, a, "alpha", 1)
	_ = enterRoomScene(t, b, "alpha", 1)
	_ = enterRoomScene(t, c, "beta", 1)
	startHeartbeats(a)
	startHeartbeats(b)
	startHeartbeats(c)
	assertEventually(t, "同房成员互见且异房成员隔离", func() bool {
		sa, ea := a.snapshot()
		sb, eb := b.snapshot()
		sc, ec := c.snapshot()
		return ea == nil && eb == nil && ec == nil && samePlayerIDs(sa, 51001, 51002) && samePlayerIDs(sb, 51001, 51002) && samePlayerIDs(sc, 51003)
	})

	rooms[1].process.kill(t)
	assertEventually(t, "停掉 beta 后目录移除且 alpha 保持可用", func() bool {
		listed, err := queryRoomList(a)
		if err != nil || len(listed.GetRooms()) != 1 || listed.GetRooms()[0].GetRoomId() != "alpha" {
			return false
		}
		snap, err := a.snapshot()
		return err == nil && samePlayerIDs(snap, 51001, 51002)
	}, 20*time.Second)
	waitRoomLeaseReleased(t, endpoints, namespace, realm, "beta")

	startRoom(rooms[1], "restarted-beta")
	assertEventually(t, "beta 重启后旧成员凭据失效且房间重新出现", func() bool {
		if _, err := c.snapshot(); err == nil {
			return false
		}
		listed, err := queryRoomList(a)
		return err == nil && len(listed.GetRooms()) == 2
	}, 20*time.Second)
	if err := a.exchange(gamev1.CommandSceneMove, &gamev1.SceneMoveRequest{Membership: enterA.GetMembership(), InputSequence: 1, DirectionX: 1}); err != nil {
		t.Fatalf("另一房间重启不应影响 alpha 成员：%v", err)
	}
	newBeta := loginClient(t, demoAddr, authKey, realm, 51004)
	defer newBeta.close()
	_ = enterRoomScene(t, newBeta, "beta", 1)
	startHeartbeats(newBeta)
	if snap, err := newBeta.snapshot(); err != nil || !samePlayerIDs(snap, 51004) {
		t.Fatalf("beta 重启后应接受新成员，旧成员不能复用：snapshot=%v err=%v", snap, err)
	}
}

// waitRoomLeaseReleased 直接检查 etcd 登记；公开房间列表会先过滤掉失联实例，不能证明旧租约键已释放。
func waitRoomLeaseReleased(t *testing.T, endpoints, namespace string, realm uint32, roomID string) {
	t.Helper()
	client, err := sceneregistry.NewClient(config.SceneEtcdConfig{
		Endpoints: strings.Split(endpoints, ","),
		Timeout:   2 * time.Second,
	})
	if err != nil {
		t.Fatalf("连接验收 etcd 目录失败: %v", err)
	}
	defer client.Close()
	assertEventually(t, "旧房间租约键释放", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		rooms, listErr := sceneregistry.List(ctx, client, namespace, realm)
		if listErr != nil {
			return false
		}
		for _, room := range rooms {
			if room.RoomID == roomID {
				return false
			}
		}
		return true
	}, 20*time.Second)
}

func roomList(t *testing.T, c *sceneClient) *gamev1.SceneRoomsResponse {
	t.Helper()
	response, err := queryRoomList(c)
	if err != nil {
		t.Fatalf("通过 demo 刷新房间列表失败：%v", err)
	}
	return response
}

func queryRoomList(c *sceneClient) (*gamev1.SceneRoomsResponse, error) {
	response := new(gamev1.SceneRoomsResponse)
	err := c.exchange(gamev1.CommandSceneRooms, &gamev1.SceneRoomsRequest{}, response)
	return response, err
}

func enterRoomScene(t *testing.T, c *sceneClient, roomID string, sequence uint64) *gamev1.SceneEnterResponse {
	t.Helper()
	response := new(gamev1.SceneEnterResponse)
	if err := c.exchange(gamev1.CommandSceneEnter, &gamev1.SceneEnterRequest{EnterSequence: sequence, RoomId: roomID}, response); err != nil {
		t.Fatalf("进入房间 %q 失败：%v", roomID, err)
	}
	c.mu.Lock()
	c.membership = response.GetMembership()
	c.mu.Unlock()
	return response
}
