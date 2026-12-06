package framesync

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	kcp "github.com/xtaci/kcp-go/v5"
)

func TestKCPAndWebSocketShareRoom(t *testing.T) {
	svc := New()
	t.Cleanup(svc.Close)
	web := httptest.NewServer(svc)
	t.Cleanup(web.Close)
	listener, err := kcp.ListenWithOptions("127.0.0.1:0", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- svc.ServeKCP(listener) }()
	t.Cleanup(func() {
		_ = listener.Close()
		if err := <-done; err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	})

	native := func() (*kcp.UDPSession, *bufio.Reader) {
		conn, err := kcp.DialWithOptions(listener.Addr().String(), nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
		conn.SetNoDelay(1, 10, 2, 1)
		return conn, bufio.NewReader(conn)
	}
	write := func(conn *kcp.UDPSession, raw string) {
		t.Helper()
		if _, err := conn.Write([]byte(raw + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	read := func(reader *bufio.Reader, kind string) message {
		t.Helper()
		data, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var msg message
		if err := json.Unmarshal(data, &msg); err != nil || msg.Type != kind {
			t.Fatalf("expected %s, got %s (%v)", kind, data, err)
		}
		return msg
	}

	host, hostReader := native()
	// Simulate both a fragmented message and two messages in one KCP write.
	if _, err := host.Write([]byte(`{"type":"create","selection":"coop-v3:`)); err != nil {
		t.Fatal(err)
	}
	if _, err := host.Write([]byte("1001:abc\",\"password\":\"coop\"}\n{\"type\":\"ping\"}\n")); err != nil {
		t.Fatal(err)
	}
	code := read(hostReader, "waiting").Code
	query, queryReader := native()
	write(query, `{"type":"list"}`)
	rooms := read(queryReader, "rooms").Rooms
	if len(rooms) != 1 || rooms[0]["code"] != code || rooms[0]["requiresPassword"] != true {
		t.Fatalf("unexpected rooms: %+v", rooms)
	}

	guest := dial(t, web.URL)
	send(t, guest, `{"type":"join","code":"`+code+`","password":"coop"}`)
	if a, b := read(hostReader, "prepare"), receive(t, guest, "prepare"); a.Selection != "coop-v3:1001:abc" || a.Selection != b.Selection {
		t.Fatalf("unexpected prepare: %+v and %+v", a, b)
	}
	write(host, `{"type":"ready"}`)
	send(t, guest, `{"type":"ready"}`)
	if a, b := read(hostReader, "start"), receive(t, guest, "start"); a.Slot != 0 || b.Slot != 1 || a.Code != code || b.Code != code {
		t.Fatalf("unexpected start: %+v and %+v", a, b)
	}
	write(host, `{"type":"input","frame":6,"input":5}`)
	send(t, guest, `{"type":"input","frame":6,"input":9}`)
	for frame := uint32(1); frame <= 6; frame++ {
		a, b := read(hostReader, "frame"), receive(t, guest, "frame")
		if a.Frame != frame || !reflect.DeepEqual(a, b) {
			t.Fatalf("different frames: %+v and %+v", a, b)
		}
		if frame == 6 && !reflect.DeepEqual(a.Inputs, []uint16{5, 9}) {
			t.Fatalf("missing seat inputs: %+v", a)
		}
	}
	write(host, `{"type":"leave"}`)
	for {
		_, data, err := guest.ReadMessage()
		var reply message
		if err != nil || json.Unmarshal(data, &reply) != nil {
			t.Fatalf("waiting for room end: %s %v", data, err)
		}
		if reply.Type == "end" {
			if reply.Reason != "peer_left" {
				t.Fatalf("unexpected room end: %+v", reply)
			}
			break
		}
	}
}
