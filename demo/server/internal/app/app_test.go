package app

import (
	"context"
	"encoding/binary"
	"testing"
	"time"

	fwv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/gorilla/websocket"
	"google.golang.org/protobuf/proto"

	gamev1 "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/platform/config"
)

func testWebSocketServer(t *testing.T) string {
	t.Helper()
	return testWebSocketServerWithConfig(t, config.Config{ConfigDir: "../../../config/json"})
}

func testWebSocketServerWithConfig(t *testing.T, cfg config.Config) string {
	t.Helper()
	application, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := application.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Shutdown(context.Background()) })
	return "ws://" + application.WebSocketAddr().String() + "/ws"
}

func TestWebSocketReturnsFrameSyncEndpoints(t *testing.T) {
	const web = "wss://game.example.com/frame/ws"
	const native = "kcp://game.example.com:50006"
	t.Setenv("GAME_FRAME_SYNC_WEBSOCKET_URL", web)
	t.Setenv("GAME_FRAME_SYNC_KCP_URL", native)
	t.Setenv("GAME_DATABASE_URL", "")
	t.Setenv("GAME_CONFIG_DIR", "../../../config/json")
	cfg, err := config.Load("127.0.0.1:0", "")
	if err != nil {
		t.Fatal(err)
	}
	send := testWebSocket(t, testWebSocketServerWithConfig(t, cfg))
	if reply := send(1, gamev1.CommandGetFrameSyncEndpoints, nil); reply.Code != uint32(fwv1.Code_CODE_UNAUTHENTICATED) {
		t.Fatalf("帧同步地址查询需要先登录: %v", reply)
	}
	login, err := proto.Marshal(&gamev1.QuickLoginRequest{Username: "查询帧同步地址"})
	if err != nil {
		t.Fatal(err)
	}
	if reply := send(2, gamev1.CommandQuickLogin, login); reply.Code != 0 {
		t.Fatalf("登录失败: %v", reply)
	}
	reply := send(3, gamev1.CommandGetFrameSyncEndpoints, nil)
	if reply.Code != 0 {
		t.Fatalf("查询帧同步地址失败: %v", reply)
	}
	var endpoints gamev1.GetFrameSyncEndpointsResponse
	if err := proto.Unmarshal(reply.Body, &endpoints); err != nil {
		t.Fatal(err)
	}
	if endpoints.WebsocketUrl != web || endpoints.KcpUrl != native {
		t.Fatalf("收到的帧同步地址不正确: %v", &endpoints)
	}
}

func testWebSocket(t *testing.T, url string) func(uint64, uint32, []byte) *gamev1.Envelope {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return func(id uint64, command uint32, body []byte) *gamev1.Envelope {
		t.Helper()
		// 双向使用客户端协议的本地信封，校验其与运行时框架信封的兼容性。
		req := &gamev1.Envelope{
			ProtocolVersion: 1, Command: command, RequestId: id,
			Kind: gamev1.Kind_KIND_REQUEST, Body: body,
		}
		b, err := proto.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		frame := binary.BigEndian.AppendUint32(nil, uint32(len(b)))
		frame = append(frame, b...)
		if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
			t.Fatal(err)
		}
		if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		kind, b, err := conn.ReadMessage()
		if err != nil || kind != websocket.BinaryMessage {
			t.Fatalf("期望二进制响应，收到类型 %d，错误 %v", kind, err)
		}
		if len(b) < 4 || binary.BigEndian.Uint32(b[:4]) != uint32(len(b)-4) {
			t.Fatalf("响应帧长度有误: %x", b)
		}
		decoded := new(gamev1.Envelope)
		if err := proto.Unmarshal(b[4:], decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
}

func TestWebSocketPingUsesDemoFrame(t *testing.T) {
	send := testWebSocket(t, testWebSocketServer(t))
	before := time.Now().UnixMilli()
	res := send(7, 1006001, nil)
	if res.ProtocolVersion != 1 || res.Command != 1006001 || res.RequestId != 7 || res.Kind != gamev1.Kind_KIND_RESPONSE || res.Code != 0 {
		t.Fatalf("响应信封不符合约定: %v", res)
	}
	var ping gamev1.PingResponse
	if err := proto.Unmarshal(res.Body, &ping); err != nil {
		t.Fatal(err)
	}
	if ping.ServerUnixMilli < before || ping.ServerUnixMilli > time.Now().UnixMilli() {
		t.Fatalf("服务端时间戳无效: %d", ping.ServerUnixMilli)
	}
	if bad := send(8, 123, nil); bad.Code != 4 || bad.RequestId != 8 {
		t.Fatalf("未知命令响应不正确: %v", bad)
	}
}
