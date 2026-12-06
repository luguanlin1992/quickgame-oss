package framesync

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func dial(t *testing.T, base string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(base, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetReadDeadline(time.Now().Add(4 * time.Second))
	return c
}

func send(t *testing.T, c *websocket.Conn, raw string) {
	t.Helper()
	if err := c.WriteMessage(websocket.TextMessage, []byte(raw)); err != nil {
		t.Fatal(err)
	}
}

type message struct {
	Type      string
	Code      string
	Selection string
	Slot      int
	Frame     uint32
	Inputs    []uint16
	Reason    string
	Rooms     []map[string]any
}

func receive(t *testing.T, c *websocket.Conn, kind string) message {
	t.Helper()
	_, data, err := c.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	var m message
	if err := json.Unmarshal(data, &m); err != nil || m.Type != kind {
		t.Fatalf("expected %s, got %s (%v)", kind, data, err)
	}
	return m
}

func TestPeersReceiveIdenticalOrderedFrames(t *testing.T) {
	svc := New()
	t.Cleanup(svc.Close)
	http := httptest.NewServer(svc)
	t.Cleanup(http.Close)

	host := dial(t, http.URL)
	send(t, host, `{"type":"create","selection":"coop-v1:4:abc"}`)
	code := receive(t, host, "waiting").Code
	if code == "" {
		t.Fatal("missing invitation code")
	}
	stranger := dial(t, http.URL)
	send(t, stranger, `{"type":"join","code":"000000000000"}`)
	if m := receive(t, stranger, "error"); m.Reason != "room_unavailable" {
		t.Fatalf("unexpected error: %+v", m)
	}
	guest := dial(t, http.URL)
	send(t, guest, `{"type":"join","code":"`+code+`"}`)
	if a, b := receive(t, host, "prepare"), receive(t, guest, "prepare"); a.Selection != "coop-v1:4:abc" || a.Selection != b.Selection {
		t.Fatalf("wrong room selection: %+v %+v", a, b)
	}
	send(t, host, `{"type":"ready"}`)
	send(t, guest, `{"type":"ready"}`)
	if a, b := receive(t, host, "start"), receive(t, guest, "start"); a.Slot != 0 || b.Slot != 1 || a.Code != code || b.Code != code {
		t.Fatalf("wrong seat assignment: %+v %+v", a, b)
	}
	send(t, host, `{"type":"input","frame":100000,"input":123}`)
	send(t, host, `{"type":"input","frame":6,"input":65535}`)
	send(t, host, `{"type":"input","frame":6,"input":1}`)
	send(t, guest, `{"type":"input","frame":6,"input":17}`)

	for frame := uint32(1); frame <= 10; frame++ {
		a, b := receive(t, host, "frame"), receive(t, guest, "frame")
		want := []uint16{0, 0}
		if frame == 6 {
			want = []uint16{65535, 17}
		} else if frame == 10 {
			want = []uint16{0, 32}
		}
		if a.Frame != frame || !reflect.DeepEqual(a, b) || !reflect.DeepEqual(a.Inputs, want) {
			t.Fatalf("frame %d: got %+v and %+v, expected %v", frame, a, b, want)
		}
		if frame == 6 {
			// 客户端处理积压的帧时，可能集中补发已经过期的输入。
			for range 24 {
				send(t, guest, `{"type":"input","frame":6,"input":2}`)
			}
			send(t, guest, `{"type":"input","frame":10,"input":32}`)
		}
	}
	_ = guest.Close()
	for {
		_, data, err := host.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		var m message
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		if m.Type == "end" {
			if m.Reason != "peer_left" {
				t.Fatalf("wrong end reason: %+v", m)
			}
			break
		}
		if m.Type != "frame" {
			t.Fatalf("unexpected event: %+v", m)
		}
	}
}

func TestRoomListOnlyShowsJoinableRooms(t *testing.T) {
	svc := New()
	t.Cleanup(svc.Close)
	http := httptest.NewServer(svc)
	t.Cleanup(http.Close)
	list := func() []map[string]any {
		t.Helper()
		c := dial(t, http.URL)
		defer c.Close()
		send(t, c, `{"type":"list"}`)
		return receive(t, c, "rooms").Rooms
	}
	create := func(selection, password string) (*websocket.Conn, string) {
		t.Helper()
		c := dial(t, http.URL)
		if err := c.WriteJSON(map[string]string{"type": "create", "selection": selection, "password": password}); err != nil {
			t.Fatal(err)
		}
		return c, receive(t, c, "waiting").Code
	}
	join := func(code, password string) *websocket.Conn {
		t.Helper()
		c := dial(t, http.URL)
		if err := c.WriteJSON(map[string]string{"type": "join", "code": code, "password": password}); err != nil {
			t.Fatal(err)
		}
		return c
	}

	if rooms := list(); rooms == nil || len(rooms) != 0 {
		t.Fatalf("expected an empty room list, got %v", rooms)
	}
	_, openCode := create("coop-v2:4:abc", "")
	protected, protectedCode := create("coop-v2:5:abc", "队友密码🔒")
	wantOpen := map[string]any{"code": openCode, "selection": "coop-v2:4:abc", "requiresPassword": false}
	wantProtected := map[string]any{"code": protectedCode, "selection": "coop-v2:5:abc", "requiresPassword": true}
	if rooms := list(); !reflect.DeepEqual(rooms, []map[string]any{wantProtected, wantOpen}) {
		t.Fatalf("expected both waiting rooms and only public fields, got %v", rooms)
	}

	for _, password := range []string{"", "猜错了"} {
		if result := receive(t, join(protectedCode, password), "error"); result.Reason != "incorrect_password" {
			t.Fatalf("expected password rejection, got %+v", result)
		}
	}
	guest := join(protectedCode, "队友密码🔒")
	receive(t, protected, "prepare")
	receive(t, guest, "prepare")
	if rooms := list(); !reflect.DeepEqual(rooms, []map[string]any{wantOpen}) {
		t.Fatalf("expected preparing room to disappear, got %v", rooms)
	}
	if result := receive(t, join(protectedCode, "队友密码🔒"), "error"); result.Reason != "room_unavailable" {
		t.Fatalf("expected full room rejection, got %+v", result)
	}
	send(t, protected, `{"type":"ready"}`)
	send(t, guest, `{"type":"ready"}`)
	receive(t, protected, "start")
	receive(t, guest, "start")
	if rooms := list(); !reflect.DeepEqual(rooms, []map[string]any{wantOpen}) {
		t.Fatalf("expected playing room to stay hidden, got %v", rooms)
	}

	svc.mu.Lock()
	svc.rooms[openCode].expires = time.Now().Add(-time.Second)
	svc.mu.Unlock()
	if rooms := list(); len(rooms) != 0 {
		t.Fatalf("expected expired room to disappear, got %v", rooms)
	}
}
