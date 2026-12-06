package clientwire

import (
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"google.golang.org/protobuf/proto"
	"net"
	"testing"
	"time"
)

func TestPushBetweenResponses(t *testing.T) {
	const loginCommand, requestCommand, pushCommand = 1, 10001, 10002
	c, s := net.Pipe()
	defer s.Close()
	pushes := make(chan string, 1)
	client := New(c, func(msg *fw.Envelope) error { pushes <- string(msg.Body); return nil })
	defer client.Close()
	go func() {
		for i := 0; i < 2; i++ {
			req, err := wire.Read(s, 256<<10)
			if err != nil {
				return
			}
			body, _ := proto.Marshal(&fw.LoginResponse{PushEnabled: true})
			wire.Write(s, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_RESPONSE, Command: req.Command, RequestId: req.RequestId, Body: body}, 256<<10)
			if i == 0 {
				wire.Write(s, &fw.Envelope{ProtocolVersion: 1, Kind: fw.Kind_KIND_PUSH, Command: pushCommand, Body: []byte("notice")}, 256<<10)
			}
		}
	}()
	if err := client.Exchange(1, loginCommand, &fw.LoginRequest{AcceptPush: true}, &fw.LoginResponse{}, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := client.Exchange(2, requestCommand, &fw.LoginRequest{}, &fw.LoginResponse{}, time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-pushes:
		if got != "notice" {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("push lost")
	}
}
