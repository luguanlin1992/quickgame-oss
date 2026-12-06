//go:build sceneacceptance

package sceneacceptance

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
	"example.local/demo/internal/scenerpc"
	"example.local/demo/internal/storage/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire/clientwire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"google.golang.org/protobuf/proto"
)

const processWait = 15 * time.Second

// TestSceneTwoDemoProcesses 以两个独立 demo 进程验证共享场景和故障恢复。
// 测试依赖通过 GAME_TEST_* 提供；每次运行使用随机 schema、etcd 前缀、端口和身份密钥。
func TestSceneTwoDemoProcesses(t *testing.T) {
	databaseURL := os.Getenv("GAME_TEST_DATABASE_URL")
	endpoints := os.Getenv("GAME_TEST_ETCD_ENDPOINTS")
	if strings.TrimSpace(databaseURL) == "" || strings.TrimSpace(endpoints) == "" {
		t.Fatal("真实场景验收需要 GAME_TEST_DATABASE_URL 与 GAME_TEST_ETCD_ENDPOINTS")
	}

	demoDir := demoDirectory(t)
	workDir := t.TempDir()
	testID := randomHex(t, 8)
	schema := "scene_test_" + testID
	namespace := "test/scene-" + testID
	isolatedURL := createTestSchema(t, databaseURL, schema)
	prepareTestDatabase(t, isolatedURL)

	sceneAddr := freeAddress(t)
	sceneKey := randomHex(t, 32)
	authKey := randomHex(t, 32)
	pushKey := randomHex(t, 32)
	var realm uint32 = 100000 + randomUint32(t)%3000000000

	sceneBinary := filepath.Join(workDir, "scene-server")
	serverBinary := filepath.Join(workDir, "server")
	buildBinary(t, demoDir, sceneBinary, "./cmd/scene-server")
	buildBinary(t, demoDir, serverBinary, "./cmd/server")

	sceneProcess := startProcess(t, sceneBinary, filepath.Join(workDir, "scene"), sceneEnvironment(sceneAddr, sceneKey))
	waitTCP(t, sceneAddr, sceneProcess)

	addr1, http1 := freeAddress(t), freeAddress(t)
	addr2, http2 := freeAddress(t), freeAddress(t)
	pushAddr1, pushAddr2 := freeAddress(t), freeAddress(t)
	demoEnv := func(tcpAddr, httpAddr, pushAddr string) map[string]string {
		return map[string]string{
			"GAME_TCP_ADDR": tcpAddr, "GAME_HTTP_ADDR": httpAddr,
			"GAME_REALM_ID": fmt.Sprint(realm), "GAME_AUTH_KEY": authKey,
			"GAME_DATABASE_URL":   isolatedURL,
			"GAME_ETCD_ENDPOINTS": endpoints, "GAME_ETCD_NAMESPACE": namespace,
			"GAME_PUSH_RPC_ADDR": pushAddr, "GAME_PUSH_RPC_ADVERTISE": "http://" + pushAddr, "GAME_PUSH_RPC_KEY": pushKey,
			"GAME_SCENE_ADDR": sceneAddr, "GAME_SCENE_RPC_KEY": sceneKey,
			"GAME_SCENE_TIMEOUT": "1s", "GAME_DB_MAX_CONNS": "8", "GAME_DB_MAX_INFLIGHT": "4",
			"GAME_PLAYER_SWEEP_INTERVAL": "1s", "GAME_SHUTDOWN_TIMEOUT": "3s",
		}
	}
	demo1 := startProcess(t, serverBinary, filepath.Join(workDir, "demo-1"), demoEnv(addr1, http1, pushAddr1))
	demo2 := startProcess(t, serverBinary, filepath.Join(workDir, "demo-2"), demoEnv(addr2, http2, pushAddr2))
	waitReady(t, http1, demo1)
	waitReady(t, http2, demo2)

	clientA := loginClient(t, addr1, authKey, realm, 41001)
	clientB := loginClient(t, addr2, authKey, realm, 41002)
	defer clientA.close()
	defer clientB.close()
	enterA := enterScene(t, clientA, 1)
	_ = enterScene(t, clientB, 1)
	assertEventually(t, "两个不同 demo 的客户端看到相同成员集合", func() bool {
		a, errA := clientA.snapshot()
		b, errB := clientB.snapshot()
		return errA == nil && errB == nil && samePlayerIDs(a, 41001, 41002) && samePlayerIDs(b, 41001, 41002)
	})
	startHeartbeats(clientA)
	startHeartbeats(clientB)

	before := waitSnapshot(t, clientB)
	if err := clientA.exchange(gamev1.CommandSceneMove, &gamev1.SceneMoveRequest{Membership: enterA.Membership, InputSequence: 1, DirectionX: 1}); err != nil {
		t.Fatalf("跨 demo 移动请求失败: %v", err)
	}
	assertEventually(t, "两个 demo 收到一致的移动坐标", func() bool {
		a, errA := clientA.snapshot()
		b, errB := clientB.snapshot()
		pa, pb := playerByID(a, 41001), playerByID(b, 41001)
		return errA == nil && errB == nil && pa != nil && pb != nil && pa.X > findPlayer(before, 41001).X && pa.X == pb.X && pa.Y == pb.Y
	})

	if err := clientA.exchange(gamev1.CommandSceneLeave, &gamev1.SceneLeaveRequest{Membership: enterA.Membership}); err != nil {
		t.Fatalf("离场请求失败: %v", err)
	}
	assertEventually(t, "Leave 后共享成员消失", func() bool {
		snap, err := clientB.snapshot()
		return err == nil && samePlayerIDs(snap, 41002)
	})
	clientA.close()

	// 同玩家在 demo 1 迁移到 demo 2 后，迟到的旧输入和旧清理不能影响新代次。
	oldClient := loginClient(t, addr1, authKey, realm, 41003)
	oldEnter := enterScene(t, oldClient, 1)
	newClient := loginClient(t, addr2, authKey, realm, 41003)
	defer newClient.close()
	newEnter := enterScene(t, newClient, 1)
	startHeartbeats(newClient)
	_ = oldClient.exchange(gamev1.CommandSceneMove, &gamev1.SceneMoveRequest{Membership: oldEnter.Membership, InputSequence: 99, DirectionX: -1})
	_ = oldClient.exchange(gamev1.CommandSceneLeave, &gamev1.SceneLeaveRequest{Membership: oldEnter.Membership})
	oldClient.close()
	assertEventually(t, "旧会话的迟到请求不删除新成员", func() bool {
		snap, err := clientB.snapshot()
		return err == nil && countPlayer(snap, 41003) == 1
	})
	baseNew := waitSnapshot(t, clientB)
	if err := newClient.exchange(gamev1.CommandSceneMove, &gamev1.SceneMoveRequest{Membership: newEnter.Membership, InputSequence: 1, DirectionX: 1}); err != nil {
		t.Fatalf("新代次移动失败: %v", err)
	}
	assertEventually(t, "新代次仍能移动", func() bool {
		snap, err := clientB.snapshot()
		p := playerByID(snap, 41003)
		old := findPlayer(baseNew, 41003)
		return err == nil && p != nil && old != nil && p.X > old.X
	})

	// demo 1 被强制结束时无法发送 Leave；存活 demo 保持心跳并观察 5 秒成员超时。
	crashClient := loginClient(t, addr1, authKey, realm, 41004)
	_ = enterScene(t, crashClient, 1)
	startHeartbeats(crashClient)
	demo1.kill(t)
	crashClient.close()
	assertEventually(t, "demo 崩溃后的成员在超时后被清理", func() bool {
		snap, err := clientB.snapshot()
		return err == nil && countPlayer(snap, 41004) == 0
	}, 12*time.Second)

	oldInstance := snapshotInstance(t, clientB)
	restartAt := time.Now()
	sceneProcess.kill(t)
	sceneProcess = startProcess(t, sceneBinary, filepath.Join(workDir, "scene-restarted"), sceneEnvironment(sceneAddr, sceneKey))
	waitTCP(t, sceneAddr, sceneProcess)
	healthAt := waitSceneHealth(t, sceneAddr, sceneKey, sceneProcess)
	// demo 的就绪标志每秒经内部 Health 更新；等待一个周期后再检查，避免把停机前的缓存 true 当成恢复。
	time.Sleep(1100 * time.Millisecond)
	readyAt := waitReady(t, http2, demo2)
	enterAt := time.Now()
	newEnter, enterErr := clientB.enter(2)
	if enterErr != nil {
		t.Fatalf("场景重启后重新入场失败: %v（restart=%s health=%s ready=%s enter=%s）；demo 诊断日志：%s", enterErr, restartAt.Format(time.RFC3339Nano), healthAt.Format(time.RFC3339Nano), readyAt.Format(time.RFC3339Nano), enterAt.Format(time.RFC3339Nano), safeLogExcerpt(demo2, databaseURL, isolatedURL, authKey, sceneKey, pushKey))
	}
	if newEnter.Snapshot.GetInstanceId() == "" || newEnter.Snapshot.GetInstanceId() == oldInstance {
		t.Fatalf("场景重启未生成新实例标识: old=%q new=%q", oldInstance, newEnter.Snapshot.GetInstanceId())
	}
	if err := clientB.exchange(gamev1.CommandSceneMove, &gamev1.SceneMoveRequest{Membership: newEnter.Membership, InputSequence: 1, DirectionX: 1}); err != nil {
		t.Fatalf("新实例重新入场后移动失败: %v", err)
	}
	assertEventually(t, "新实例的快照版本推进", func() bool {
		snap, err := clientB.snapshot()
		p := playerByID(snap, 41002)
		return err == nil && snap.GetInstanceId() != oldInstance && p != nil && p.X > 0
	})
	if os.Getenv("GAME_TEST_SCENE_UI") == "1" {
		// 可见验收使用新的健康 demo 进程，并从空场景开始，避免复用被杀实例或自动化玩家。
		stopHeartbeats(clientB)
		leave := new(gamev1.SceneLeaveResponse)
		if err := clientB.exchange(gamev1.CommandSceneLeave, &gamev1.SceneLeaveRequest{Membership: newEnter.Membership}, leave); err != nil {
			t.Fatalf("Godot 验收前清理自动化成员失败: %v", err)
		}
		if !leave.GetLeft() {
			t.Fatal("Godot 验收前服务端未确认清理自动化成员")
		}
		clientB.close()
		newClient.close()
		crashClient.close()
		sceneProcess.kill(t)
		sceneProcess = startProcess(t, sceneBinary, filepath.Join(workDir, "scene-ui-restarted"), sceneEnvironment(sceneAddr, sceneKey))
		waitTCP(t, sceneAddr, sceneProcess)
		waitSceneHealth(t, sceneAddr, sceneKey, sceneProcess)
		time.Sleep(1100 * time.Millisecond)
		waitReady(t, http2, demo2)
		demo1 = startProcess(t, serverBinary, filepath.Join(workDir, "demo-1-ui-restarted"), demoEnv(addr1, http1, pushAddr1))
		waitReady(t, http1, demo1)
		holdForGodotUI(t, workDir, sceneAddr, addr1, addr2, realm, authKey)
	}
}

type sceneClient struct {
	client        *clientwire.Client
	mu            sync.RWMutex
	membership    string
	sequence      atomic.Uint64
	closed        atomic.Bool
	heartbeatStop chan struct{}
	heartbeatOnce sync.Once
}

func loginClient(t *testing.T, addr, key string, realm uint32, playerID int64) *sceneClient {
	t.Helper()
	ticket, err := signedTicket(key, realm, playerID)
	if err != nil {
		t.Fatalf("签发测试登录票据失败: %v", err)
	}
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("连接 demo TCP 失败: %v", err)
	}
	c := &sceneClient{client: clientwire.New(conn, func(*fw.Envelope) error { return nil })}
	var login fw.LoginResponse
	if err := c.exchange(uint32(gamev1.Command_COMMAND_LOGIN), &fw.LoginRequest{Ticket: ticket, AcceptPush: true}, &login); err != nil {
		c.close()
		t.Fatalf("demo 登录失败: %v", err)
	}
	if !login.PushEnabled {
		c.close()
		t.Fatal("demo 未协商推送能力")
	}
	return c
}

func signedTicket(key string, realm uint32, playerID int64, ttl ...time.Duration) (string, error) {
	signer, err := auth.New([]byte(key), realm)
	if err != nil {
		return "", err
	}
	lifetime := time.Minute
	if len(ttl) > 0 {
		lifetime = ttl[0]
	}
	return signer.Sign(playerID, time.Now(), lifetime)
}

func (c *sceneClient) exchange(command uint32, request proto.Message, response ...proto.Message) error {
	if c.closed.Load() {
		return errors.New("test client is closed")
	}
	var resp proto.Message
	if len(response) > 0 {
		resp = response[0]
	} else {
		switch command {
		case gamev1.CommandSceneMove:
			resp = new(gamev1.SceneMoveResponse)
		case gamev1.CommandSceneLeave:
			resp = new(gamev1.SceneLeaveResponse)
		case gamev1.CommandSceneHeartbeat:
			resp = new(gamev1.SceneHeartbeatResponse)
		default:
			return fmt.Errorf("命令 %d 必须显式指定响应类型", command)
		}
	}
	return c.client.Exchange(c.sequence.Add(1), command, request, resp, 5*time.Second)
}

func (c *sceneClient) enter(sequence uint64) (*gamev1.SceneEnterResponse, error) {
	resp := new(gamev1.SceneEnterResponse)
	if err := c.exchange(gamev1.CommandSceneEnter, &gamev1.SceneEnterRequest{EnterSequence: sequence}, resp); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.membership = resp.GetMembership()
	c.mu.Unlock()
	return resp, nil
}

func (c *sceneClient) snapshot() (*gamev1.SceneSnapshot, error) {
	resp := new(gamev1.SceneSnapshotResponse)
	c.mu.RLock()
	membership := c.membership
	c.mu.RUnlock()
	if err := c.exchange(gamev1.CommandSceneSnapshot, &gamev1.SceneSnapshotRequest{Membership: membership}, resp); err != nil {
		return nil, err
	}
	return resp.GetSnapshot(), nil
}

func (c *sceneClient) close() {
	if c != nil && c.closed.CompareAndSwap(false, true) {
		c.client.Close()
	}
}

func enterScene(t *testing.T, c *sceneClient, sequence uint64) *gamev1.SceneEnterResponse {
	t.Helper()
	resp, err := c.enter(sequence)
	if err != nil {
		t.Fatalf("进入共享场景失败: %v", err)
	}
	if resp.GetMembership() == "" || resp.GetSnapshot() == nil {
		t.Fatal("场景入场响应缺少成员凭据或快照")
	}
	return resp
}

func startHeartbeats(c *sceneClient) {
	c.heartbeatStop = make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-c.heartbeatStop:
				return
			case <-ticker.C:
			}
			if c.closed.Load() {
				return
			}
			c.mu.RLock()
			membership := c.membership
			c.mu.RUnlock()
			_ = c.exchange(gamev1.CommandSceneHeartbeat, &gamev1.SceneHeartbeatRequest{Membership: membership}, new(gamev1.SceneHeartbeatResponse))
		}
	}()
}

func stopHeartbeats(c *sceneClient) {
	if c == nil || c.heartbeatStop == nil {
		return
	}
	c.heartbeatOnce.Do(func() { close(c.heartbeatStop) })
}

func waitSnapshot(t *testing.T, c *sceneClient) *gamev1.SceneSnapshot {
	t.Helper()
	snapshot, err := c.snapshot()
	if err != nil {
		t.Fatalf("读取场景快照失败: %v", err)
	}
	return snapshot
}

func snapshotInstance(t *testing.T, c *sceneClient) string {
	t.Helper()
	s := waitSnapshot(t, c)
	if s.GetInstanceId() == "" {
		t.Fatal("初始场景快照缺少实例标识")
	}
	return s.GetInstanceId()
}

func assertEventually(t *testing.T, label string, check func() bool, timeout ...time.Duration) {
	t.Helper()
	d := 5 * time.Second
	if len(timeout) != 0 {
		d = timeout[0]
	}
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("等待场景验收条件超时：%s", label)
}

func samePlayerIDs(snapshot *gamev1.SceneSnapshot, ids ...int64) bool {
	if snapshot == nil || len(snapshot.GetPlayers()) != len(ids) {
		return false
	}
	for _, id := range ids {
		if countPlayer(snapshot, id) != 1 {
			return false
		}
	}
	return true
}

func countPlayer(snapshot *gamev1.SceneSnapshot, id int64) int {
	if snapshot == nil {
		return 0
	}
	n := 0
	for _, player := range snapshot.GetPlayers() {
		if player.GetPlayerId() == id {
			n++
		}
	}
	return n
}

func playerByID(snapshot *gamev1.SceneSnapshot, id int64) *gamev1.ScenePlayer {
	if snapshot == nil {
		return nil
	}
	for _, player := range snapshot.GetPlayers() {
		if player.GetPlayerId() == id {
			return player
		}
	}
	return nil
}

func findPlayer(snapshot *gamev1.SceneSnapshot, id int64) *gamev1.ScenePlayer {
	return playerByID(snapshot, id)
}

type childProcess struct {
	cmd *exec.Cmd
	log *os.File
}

func startProcess(t *testing.T, binary, dir string, values map[string]string) *childProcess {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal("创建子进程目录失败")
	}
	var configText strings.Builder
	for key, value := range values {
		fmt.Fprintf(&configText, "%s=%s\n", key, value)
	}
	configPath := filepath.Join(dir, ".env")
	if err := os.WriteFile(configPath, []byte(configText.String()), 0o600); err != nil {
		t.Fatal("写入临时服务配置失败")
	}
	logFile, err := os.OpenFile(filepath.Join(dir, "process.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal("创建临时进程日志失败")
	}
	cmd := exec.Command(binary)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		logFile.Close()
		t.Fatalf("启动验收子进程失败: %v", err)
	}
	process := &childProcess{cmd: cmd, log: logFile}
	t.Cleanup(func() { process.cleanup() })
	return process
}

func (p *childProcess) kill(t *testing.T) {
	t.Helper()
	if p.cmd.Process == nil {
		return
	}
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("结束验收子进程失败: %v", err)
	}
	_ = p.cmd.Wait()
	_ = p.log.Close()
	p.cmd.Process = nil
}

func (p *childProcess) cleanup() {
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = p.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			_ = p.cmd.Process.Kill()
			<-done
		}
	}
	_ = p.log.Close()
}

func safeLogExcerpt(p *childProcess, secrets ...string) string {
	if p.log != nil {
		_ = p.log.Sync()
	}
	data, err := os.ReadFile(filepath.Join(p.cmd.Dir, "process.log"))
	if err != nil {
		return "<日志不可读>"
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	text := strings.Join(lines, "\n")
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[已隐藏]")
		}
	}
	return text
}

func holdForGodotUI(t *testing.T, workDir, sceneAddr, demo1, demo2 string, realm uint32, authKey string) {
	t.Helper()
	godot := os.Getenv("GODOT")
	if godot == "" {
		godot = "/Applications/Godot.app/Contents/MacOS/Godot"
	}
	if _, err := os.Stat(godot); err != nil {
		t.Fatal("找不到 Godot；请用 GODOT 指定 Godot 4.6.3 可执行文件")
	}
	projectDir := filepath.Join(filepath.Dir(demoDirectory(t)), "client", "godot")
	type clientTarget struct {
		name string
		addr string
		id   uint64
	}
	targets := []clientTarget{{"A", demo1, 41901}, {"B", demo2, 41902}}
	var clients []*childProcess
	for _, target := range targets {
		_, port, err := net.SplitHostPort(target.addr)
		if err != nil {
			t.Fatalf("解析 Godot 客户端服务地址失败: %v", err)
		}
		logPath := filepath.Join(workDir, "godot-client-"+target.name+".log")
		logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal("创建 Godot 客户端日志失败")
		}
		cmd := exec.Command(godot, "--path", projectDir)
		cmd.Dir = projectDir
		// 每轮 fixture 的随机密钥与区服直接注入客户端；不继承手动票据环境，避免误入旧登录模式。
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"),
			"GAME_SCENE_DEMO_HOST=127.0.0.1", "GAME_SCENE_DEMO_PORT=" + port,
			"GAME_AUTH_KEY=" + authKey, "GAME_REALM_ID=" + fmt.Sprint(realm),
			"GAME_TEST_PLAYER=" + fmt.Sprint(target.id),
			"GAME_UI_WINDOW_TITLE=共享场景客户端 " + target.name,
		}
		cmd.Stdout, cmd.Stderr = logFile, logFile
		if err := cmd.Start(); err != nil {
			logFile.Close()
			t.Fatalf("启动 Godot 客户端 %s 失败: %v", target.name, err)
		}
		client := &childProcess{cmd: cmd, log: logFile}
		clients = append(clients, client)
		t.Cleanup(client.cleanup)
	}
	stopPath := filepath.Join(workDir, "stop-scene-ui")
	time.Sleep(5 * time.Second)
	for i, client := range clients {
		if processExited(client) {
			t.Fatalf("Godot 客户端 %s 启动后 5 秒内退出，日志摘要（认证密钥已脱敏）：%s", targets[i].name, safeGodotLog(client, authKey))
		}
	}
	fmt.Fprintf(os.Stdout, "Godot 子进程存活 5 秒；窗口标题应为‘共享场景客户端 A’与‘共享场景客户端 B’。scene=%s，客户端 A=%s，客户端 B=%s。本机测试登录已预填随机玩家 ID 与区服。\n", sceneAddr, demo1, demo2)
	fmt.Fprintf(os.Stdout, "完成 CUA 交互后，在另一终端创建停止文件即可清理：touch %s\n", stopPath)
	for {
		if _, err := os.Stat(stopPath); err == nil {
			return
		}
		for i, client := range clients {
			if processExited(client) {
				t.Fatalf("Godot 客户端 %s 已提前退出；日志位于验收临时目录", targets[i].name)
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func safeGodotLog(p *childProcess, secrets ...string) string {
	if p.log != nil {
		_ = p.log.Sync()
	}
	data, err := os.ReadFile(p.log.Name())
	if err != nil {
		return "<日志不可读>"
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	text := strings.Join(lines, "\n")
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[已隐藏]")
		}
	}
	return text
}

func sceneEnvironment(addr, key string) map[string]string {
	return map[string]string{"GAME_SCENE_ADDR": addr, "GAME_SCENE_RPC_KEY": key, "GAME_SCENE_TIMEOUT": "1s"}
}

func waitTCP(t *testing.T, addr string, process *childProcess, secrets ...string) {
	t.Helper()
	deadline := time.Now().Add(processWait)
	for time.Now().Before(deadline) {
		if processExited(process) {
			t.Fatalf("验收服务进程提前退出，日志位于临时目录 %s", process.cmd.Dir)
		}
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("等待服务监听超时: %s；进程日志：\n%s", addr, safeLogExcerpt(process, secrets...))
}

func waitReady(t *testing.T, addr string, process *childProcess) time.Time {
	t.Helper()
	deadline := time.Now().Add(processWait)
	client := &http.Client{Timeout: 300 * time.Millisecond}
	for time.Now().Before(deadline) {
		if processExited(process) {
			t.Fatalf("demo 进程提前退出，日志位于临时目录 %s", process.cmd.Dir)
		}
		resp, err := client.Get("http://" + addr + "/readyz")
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return time.Now()
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("demo 就绪检查超时: %s", addr)
	return time.Time{}
}

func waitSceneHealth(t *testing.T, addr, key string, process *childProcess) time.Time {
	t.Helper()
	client, err := scenerpc.NewClient(scenerpc.ClientOptions{Address: addr, Key: key, Timeout: 400 * time.Millisecond})
	if err != nil {
		t.Fatal("创建场景健康检查客户端失败")
	}
	defer client.Close()
	deadline := time.Now().Add(processWait)
	for time.Now().Before(deadline) {
		if processExited(process) {
			t.Fatalf("重启的 scene-server 提前退出，日志位于临时目录 %s", process.cmd.Dir)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		response, healthErr := client.Health(ctx, &scenev1.HealthRequest{})
		cancel()
		if healthErr == nil && response.GetStatus() == scenev1.Status_STATUS_OK {
			return time.Now()
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("等待新 scene-server 的认证 Health 成功超时")
	return time.Time{}
}

func processExited(p *childProcess) bool {
	if p.cmd.Process == nil {
		return true
	}
	if err := p.cmd.Process.Signal(os.Signal(nil)); err != nil {
		return errors.Is(err, os.ErrProcessDone)
	}
	return false
}

func freeAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal("分配验收端口失败")
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal("释放临时验收端口失败")
	}
	return addr
}

func demoDirectory(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位验收测试目录")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func buildBinary(t *testing.T, demoDir, output, packagePath string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-o", output, packagePath)
	cmd.Dir = demoDir
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Run(); err != nil {
		t.Fatalf("构建验收服务失败 (%s): %v", packagePath, err)
	}
}

func createTestSchema(t *testing.T, databaseURL, schema string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	admin, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal("连接验收 PostgreSQL 失败")
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		admin.Close()
		t.Fatal("创建随机验收 schema 失败")
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = admin.Exec(cleanupCtx, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
		admin.Close()
	})
	isolatedURL, err := withSearchPath(databaseURL, schema)
	if err != nil {
		t.Fatal("构造隔离数据库连接失败")
	}
	return isolatedURL
}

func prepareTestDatabase(t *testing.T, databaseURL string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := postgres.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal("打开隔离验收 schema 失败")
	}
	defer pool.Close()
	if err := postgres.Migrate(ctx, pool); err != nil {
		t.Fatalf("初始化隔离验收 schema 失败: %v", err)
	}
}

func withSearchPath(databaseURL, schema string) (string, error) {
	parsedURL, err := url.Parse(databaseURL)
	if err != nil {
		return "", err
	}
	query := parsedURL.Query()
	query.Set("search_path", schema)
	parsedURL.RawQuery = query.Encode()
	return parsedURL.String(), nil
}

func randomHex(t *testing.T, bytes int) string {
	t.Helper()
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal("生成验收随机隔离标识失败")
	}
	return hex.EncodeToString(buf)
}

func randomUint32(t *testing.T) uint32 {
	t.Helper()
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatal("生成验收区服标识失败")
	}
	return uint32(buf[0])<<24 | uint32(buf[1])<<16 | uint32(buf[2])<<8 | uint32(buf[3])
}
