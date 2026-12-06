package framesync

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type roomLogBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *roomLogBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(data)
}

func (b *roomLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestRoomLifecycleLogs(t *testing.T) {
	var output roomLogBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	svc := New()
	t.Cleanup(svc.Close)
	server := httptest.NewServer(svc)
	t.Cleanup(server.Close)
	const password = "room-test-secret"
	host := dial(t, server.URL)
	send(t, host, `{"type":"create","selection":"coop-v3:1001:abc","password":"`+password+`"}`)
	code := receive(t, host, "waiting").Code
	stranger := dial(t, server.URL)
	send(t, stranger, `{"type":"join","code":"`+code+`","password":"wrong-room-test-secret"}`)
	if msg := receive(t, stranger, "error"); msg.Reason != "incorrect_password" {
		t.Fatal(msg)
	}
	guest := dial(t, server.URL)
	send(t, guest, `{"type":"join","code":"`+code+`","password":"`+password+`"}`)
	receive(t, host, "prepare")
	receive(t, guest, "prepare")
	send(t, host, `{"type":"ready"}`)
	send(t, guest, `{"type":"ready"}`)
	receive(t, host, "start")
	receive(t, guest, "start")
	send(t, guest, `{"type":"leave"}`)
	for {
		_, data, err := host.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var msg message
		if err := json.Unmarshal(data, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type == "end" {
			if msg.Reason != "peer_left" {
				t.Fatal(msg)
			}
			break
		}
	}

	disconnectedHost := dial(t, server.URL)
	send(t, disconnectedHost, `{"type":"create","selection":"coop-v3:1001:abc"}`)
	disconnected := receive(t, disconnectedHost, "waiting").Code
	disconnectedGuest := dial(t, server.URL)
	send(t, disconnectedGuest, `{"type":"join","code":"`+disconnected+`"}`)
	receive(t, disconnectedHost, "prepare")
	receive(t, disconnectedGuest, "prepare")
	_ = disconnectedGuest.Close()
	receive(t, disconnectedHost, "end")

	waiting := dial(t, server.URL)
	send(t, waiting, `{"type":"create","selection":"coop-v3:1001:abc"}`)
	timedOut := receive(t, waiting, "waiting").Code
	svc.tick(time.Now().Add(waitTimeout + time.Second))
	receive(t, waiting, "end")

	closing := dial(t, server.URL)
	send(t, closing, `{"type":"create","selection":"coop-v3:1001:abc"}`)
	shutdown := receive(t, closing, "waiting").Code
	svc.Close()

	type logEntry struct {
		Event     string `json:"event"`
		RoomCode  string `json:"room_code"`
		Slot      *int   `json:"slot"`
		Transport string `json:"transport"`
		Reason    string `json:"reason"`
	}
	logs := output.String()
	if strings.Contains(logs, password) {
		t.Fatal("日志泄露房间密码")
	}
	rooms := make(map[string][]logEntry)
	for line := range strings.SplitSeq(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var log logEntry
		if err := json.Unmarshal([]byte(line), &log); err != nil {
			t.Fatal(err)
		}
		rooms[log.RoomCode] = append(rooms[log.RoomCode], log)
	}
	check := func(room string, events, reasons []string) {
		t.Helper()
		var gotEvents, gotReasons []string
		for _, log := range rooms[room] {
			gotEvents = append(gotEvents, log.Event)
			gotReasons = append(gotReasons, log.Reason)
		}
		if !reflect.DeepEqual(gotEvents, events) || !reflect.DeepEqual(gotReasons, reasons) {
			t.Fatalf("房间 %s 的事件和原因不符: %v / %v", room, gotEvents, gotReasons)
		}
	}
	check(code, []string{"room_created", "player_joined", "room_started", "player_left", "player_left", "room_destroyed"},
		[]string{"", "", "", "peer_left", "voluntary_leave", "voluntary_leave"})
	check(disconnected, []string{"room_created", "player_joined", "player_left", "player_left", "room_destroyed"},
		[]string{"", "", "peer_left", "connection_closed", "connection_closed"})
	check(timedOut, []string{"room_created", "player_left", "room_destroyed"}, []string{"", "waiting_timeout", "waiting_timeout"})
	check(shutdown, []string{"room_created", "player_left", "room_destroyed"}, []string{"", "service_shutdown", "service_shutdown"})
	joined := rooms[code][1]
	if joined.Slot == nil || *joined.Slot != 1 || joined.Transport != "websocket" {
		t.Fatalf("加入事件缺少席位或传输: %+v", joined)
	}
}
