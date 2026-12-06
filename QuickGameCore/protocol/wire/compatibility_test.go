package wire_test

import (
	"bytes"
	"encoding/hex"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"google.golang.org/protobuf/proto"
	"testing"
)

const testPushCommand uint32 = 9001002

// 固定旧版 wire 字节，不从新版编码器计算期望值，防止双方一起改错。
func TestLegacyEnvelopeCompatibility(t *testing.T) {
	payload, _ := hex.DecodeString("080110d20f18072002280b3203616263")
	var msg frameworkv1.Envelope
	if err := proto.Unmarshal(payload, &msg); err != nil {
		t.Fatal(err)
	}
	// 历史样本的 command 固定为 2002，与当前业务编号或测试编号无关。
	if msg.Command != 2002 || msg.Code != 11 || msg.RequestId != 7 || string(msg.Body) != "abc" {
		t.Fatalf("legacy envelope: %v", &msg)
	}
	var frame bytes.Buffer
	if err := wire.Write(&frame, &msg, 1024); err != nil {
		t.Fatal(err)
	}
	want := append([]byte{0, 0, 0, 16}, payload...)
	if !bytes.Equal(frame.Bytes(), want) {
		t.Fatalf("wire changed: %x != %x", frame.Bytes(), want)
	}
	got, err := wire.Read(&frame, 1024)
	if err != nil || !proto.Equal(got, &msg) {
		t.Fatalf("read: %v, %v", got, err)
	}
}

func TestPushProtocolCompatibility(t *testing.T) {
	var login frameworkv1.LoginRequest
	if err := proto.Unmarshal([]byte{10, 1, 'x'}, &login); err != nil || login.Ticket != "x" || login.AcceptPush {
		t.Fatal(&login, err)
	}
	push := &frameworkv1.Envelope{ProtocolVersion: 1, Kind: frameworkv1.Kind_KIND_PUSH, Command: testPushCommand, Body: []byte("hello")}
	var frame bytes.Buffer
	if err := wire.Write(&frame, push, 1024); err != nil {
		t.Fatal(err)
	}
	got, err := wire.Read(&frame, 1024)
	if err != nil || !proto.Equal(got, push) || got.RequestId != 0 || got.Code != 0 {
		t.Fatal(got, err)
	}
}
