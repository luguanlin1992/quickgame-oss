package notification

import (
	"errors"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"google.golang.org/protobuf/proto"
	"testing"
)

const testPushCommand uint32 = 9001002

func TestRegistryValidationAndOwnership(t *testing.T) {
	r := NewRegistry(32)
	if err := r.Register(testPushCommand, &fw.LoginRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(5002, &fw.LoginRequest{}); err == nil {
		t.Fatal("reused type accepted")
	}
	r.Freeze()
	original := &fw.LoginRequest{Ticket: "hi"}
	m, err := r.Encode(testPushCommand, original)
	if err != nil {
		t.Fatal(err)
	}
	original.Ticket = "changed"
	var got fw.LoginRequest
	if err := proto.Unmarshal(m.Body, &got); err != nil || got.Ticket != "hi" {
		t.Fatal("payload alias", &got, err)
	}
	for _, msg := range []proto.Message{(*fw.LoginRequest)(nil), &fw.LoginResponse{}, &fw.LoginRequest{Ticket: string(make([]byte, 33))}} {
		if _, err := r.Encode(testPushCommand, msg); !errors.Is(err, ErrInvalidMessage) {
			t.Fatal(err)
		}
	}
	if err := r.Register(5003, &fw.LoginResponse{}); err == nil {
		t.Fatal("registered after freeze")
	}
	if err := r.Validate(Message{Command: testPushCommand, Body: []byte{0xff}}); !errors.Is(err, ErrInvalidMessage) {
		t.Fatal(err)
	}
}
