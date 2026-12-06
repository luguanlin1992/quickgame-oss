// deploycheck 检查发布后的游戏心跳和两个帧同步入口。
package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"mime"
	"net/http"
	"os"
	"time"

	"github.com/gorilla/websocket"
	kcp "github.com/xtaci/kcp-go/v5"
	"google.golang.org/protobuf/proto"

	gamev1 "pj0.local/server/gen/game/v1"
	"pj0.local/server/internal/framesync/registry"
	"pj0.local/server/internal/platform/config"
)

const timeout = 2 * time.Second
const roomsRequest = `{"type":"list"}`

func main() {
	game := flag.String("game", "ws://127.0.0.1:8080/ws", "游戏 WebSocket URL")
	frame := flag.String("frame", "ws://127.0.0.1:9697/ws", "帧同步 WebSocket URL")
	udp := flag.String("kcp", "127.0.0.1:9697", "帧同步 KCP 地址")
	flag.Parse()

	if err := checkGame(*game); err != nil {
		log.Fatalf("游戏 WebSocket: %v", err)
	}
	if err := checkFrameWebSocket(*frame); err != nil {
		log.Fatalf("帧同步 WebSocket: %v", err)
	}
	if err := checkFrameKCP(*udp); err != nil {
		log.Fatalf("帧同步 KCP: %v", err)
	}
	if err := checkDirectory(); err != nil {
		log.Fatalf("帧同步服务发现: %v", err)
	}
	if addr := os.Getenv("GAME_WEB_ADDR"); addr != "" {
		if err := checkWeb(addr); err != nil {
			log.Fatalf("网页客户端: %v", err)
		}
		fmt.Println("网页客户端入口检查通过")
	}
	fmt.Println("游戏心跳、帧同步 WebSocket 和 KCP 检查通过")
}

func checkWeb(addr string) error {
	client := http.Client{Timeout: timeout}
	res, err := client.Get("http://" + addr + "/")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	mediaType, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || mediaType != "text/html" || res.ContentLength == 0 {
		return fmt.Errorf("网页入口响应异常: %s, Content-Type=%q", res.Status, mediaType)
	}
	return nil
}

func checkDirectory() error {
	endpoints, err := config.ParseEtcdEndpoints(os.Getenv("GAME_ETCD_ENDPOINTS"))
	if err != nil || len(endpoints) == 0 {
		return err
	}
	directory, err := registry.New(endpoints, os.Getenv("GAME_ETCD_NAMESPACE"))
	if err != nil {
		return err
	}
	defer directory.Close()
	nodes, err := directory.List(context.Background())
	if err != nil {
		return err
	}
	if len(nodes) == 0 {
		return errors.New("etcd 中暂无在线的帧同步实例")
	}
	fmt.Printf("etcd 服务发现检查通过，在线实例 %d 个\n", len(nodes))
	return nil
}

func exchange(address string, kind int, request []byte) ([]byte, error) {
	dialer := websocket.Dialer{HandshakeTimeout: timeout}
	conn, _, err := dialer.Dial(address, nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	conn.SetReadLimit(1 << 20)
	deadline := time.Now().Add(timeout)
	_ = conn.SetWriteDeadline(deadline)
	_ = conn.SetReadDeadline(deadline)
	if err := conn.WriteMessage(kind, request); err != nil {
		return nil, err
	}
	responseKind, response, err := conn.ReadMessage()
	if err == nil && responseKind != kind {
		return nil, fmt.Errorf("响应消息类型为 %d，期望 %d", responseKind, kind)
	}
	return response, err
}

func checkGame(address string) error {
	request, err := proto.Marshal(&gamev1.Envelope{
		ProtocolVersion: 1, Command: gamev1.CommandPing, RequestId: 1, Kind: gamev1.Kind_KIND_REQUEST,
	})
	if err != nil {
		return err
	}
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(request)))
	response, err := exchange(address, websocket.BinaryMessage, append(frame, request...))
	if err != nil {
		return err
	}
	if len(response) < 4 || binary.BigEndian.Uint32(response) != uint32(len(response)-4) {
		return errors.New("响应帧长度不正确")
	}
	var envelope gamev1.Envelope
	if err := proto.Unmarshal(response[4:], &envelope); err != nil {
		return err
	}
	if envelope.ProtocolVersion != 1 || envelope.Command != gamev1.CommandPing ||
		envelope.RequestId != 1 || envelope.Kind != gamev1.Kind_KIND_RESPONSE || envelope.Code != 0 {
		return errors.New("心跳响应信封不正确")
	}
	var ping gamev1.PingResponse
	if err := proto.Unmarshal(envelope.Body, &ping); err != nil {
		return err
	}
	if ping.ServerUnixMilli <= 0 {
		return errors.New("心跳响应缺少时间戳")
	}
	return nil
}

func checkFrameWebSocket(address string) error {
	response, err := exchange(address, websocket.TextMessage, []byte(roomsRequest))
	if err != nil {
		return err
	}
	return checkRooms(response)
}

func checkFrameKCP(address string) error {
	conn, err := kcp.DialWithOptions(address, nil, 0, 0)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	conn.SetNoDelay(1, 10, 2, 1)
	if _, err := conn.Write([]byte(roomsRequest + "\n")); err != nil {
		return err
	}
	response, err := bufio.NewReaderSize(conn, 1<<20).ReadSlice('\n')
	if err != nil {
		return err
	}
	return checkRooms(response)
}

func checkRooms(response []byte) error {
	var message struct{ Type string }
	if err := json.Unmarshal(response, &message); err != nil {
		return err
	}
	if message.Type != "rooms" {
		return fmt.Errorf("期望 rooms，收到 %q", message.Type)
	}
	return nil
}
