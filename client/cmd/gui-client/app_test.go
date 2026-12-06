package main

import (
	gamev1 "example.local/demo/gen/client/v1"
	"fyne.io/fyne/v2"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"google.golang.org/protobuf/proto"
	"strings"
	"testing"
	"time"
)

func TestRunHeartbeatSendsPingUntilStopped(t *testing.T) {
	stop := make(chan struct{})
	ids := []uint64{}
	pings := make(chan uint64, 2)
	done := make(chan struct{})
	go func() {
		runHeartbeat(stop, 10*time.Millisecond, func(id uint64) error {
			ids = append(ids, id)
			pings <- id
			return nil
		}, func() uint64 { return uint64(len(ids) + 1) })
		close(done)
	}()

	select {
	case <-pings:
	case <-time.After(time.Second):
		t.Fatal("心跳未发送")
	}
	select {
	case <-pings:
	case <-time.After(time.Second):
		t.Fatal("第二次心跳未发送")
	}
	close(stop)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("停止信号后心跳未退出")
	}
	if len(ids) != 2 || ids[0] != 1 || ids[1] != 2 {
		t.Fatalf("心跳请求 ID = %v", ids)
	}
}

func TestParseGUIConfigRequiresTestPlayerAndAuthKey(t *testing.T) {
	_, err := parseGUIConfig(map[string]string{"GAME_AUTH_KEY": "a-long-enough-secret-key-for-test"}, "")
	if err == nil || !strings.Contains(err.Error(), "测试玩家") {
		t.Fatalf("缺少测试玩家时错误 = %v", err)
	}
	_, err = parseGUIConfig(map[string]string{}, "42")
	if err == nil || !strings.Contains(err.Error(), "GAME_AUTH_KEY") {
		t.Fatalf("缺少密钥时错误 = %v", err)
	}
}

func TestParseGUIConfigAcceptsPositivePlayerAndRealm(t *testing.T) {
	config, err := parseGUIConfig(map[string]string{"GAME_AUTH_KEY": "a-long-enough-secret-key-for-test"}, "42", "7")
	if err != nil {
		t.Fatalf("parseGUIConfig() error = %v", err)
	}
	if config.playerID != 42 || config.realmID != 7 {
		t.Fatalf("配置 = %+v", config)
	}
}

func TestNextRequestIDStartsAtOne(t *testing.T) {
	var ids requestIDs
	if got := ids.Next(); got != 1 {
		t.Fatalf("第一次请求 ID = %d", got)
	}
	if got := ids.Next(); got != 2 {
		t.Fatalf("第二次请求 ID = %d", got)
	}
}

func TestNewAppKeepsRequestRecordsReadable(t *testing.T) {
	_, scroll := newRequestRecords()

	if scroll.Direction != fyne.ScrollVerticalOnly {
		t.Fatalf("请求记录滚动方向 = %v，期望支持垂直滚动", scroll.Direction)
	}
}

func TestFormatPushDecodesNotice(t *testing.T) {
	text := formatPush(&frameworkv1.Envelope{Command: 5001, Body: marshalNotice(t, "hello")})
	if !strings.Contains(text, "hello") {
		t.Fatalf("推送文本 = %q", text)
	}
}

func marshalNotice(t *testing.T, text string) []byte {
	t.Helper()
	data, err := proto.Marshal(&gamev1.NoticePush{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	return data
}
