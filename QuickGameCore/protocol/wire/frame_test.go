package wire

import (
	"bytes"
	"encoding/binary"
	"errors"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"io"
	"testing"
)

func TestReadFragmentedAndConsecutiveFrames(t *testing.T) {
	// 直接构造 protobuf wire bytes：version=1, command=2, request_id=7, kind=1。
	frame := []byte{0, 0, 0, 8, 8, 1, 16, 2, 24, 7, 32, 1}
	r := &fragmentReader{r: bytes.NewReader(append(frame, frame...))}
	for range 2 {
		got, err := Read(r, 64)
		if err != nil || got.GetRequestId() != 7 || got.GetCommand() != uint32(2) {
			t.Fatalf("got=%v err=%v", got, err)
		}
	}
	if _, err := Read(r, 64); !errors.Is(err, io.EOF) {
		t.Fatalf("want EOF, got %v", err)
	}
}

func TestRejectInvalidFrames(t *testing.T) {
	for _, data := range [][]byte{
		{0, 0, 0, 0}, {0, 0, 1, 0}, {0, 0, 0}, {0, 0, 0, 8, 8}, {0, 0, 0, 1, 255},
	} {
		if _, err := Read(bytes.NewReader(data), 64); err == nil {
			t.Errorf("accepted %v", data)
		}
	}
}

func TestWriteHandlesShortWrites(t *testing.T) {
	var b bytes.Buffer
	w := &fragmentWriter{w: &b}
	msg := &frameworkv1.Envelope{ProtocolVersion: 1, Command: uint32(2), RequestId: 7, Kind: frameworkv1.Kind_KIND_REQUEST}
	if err := Write(w, msg, 64); err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 0, 0, 8, 8, 1, 16, 2, 24, 7, 32, 1}
	if !bytes.Equal(b.Bytes(), want) {
		t.Fatalf("got %v", b.Bytes())
	}
	if err := Write(io.Discard, msg, 1); err == nil {
		t.Fatal("accepted oversized message")
	}
	if err := Write(zeroWriter{}, msg, 64); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("got %v", err)
	}
	if err := Write(io.Discard, nil, 64); err == nil {
		t.Fatal("accepted nil")
	}
}

type fragmentReader struct{ r io.Reader }

func (r *fragmentReader) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return r.r.Read(p)
}

type fragmentWriter struct{ w io.Writer }

func (w *fragmentWriter) Write(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return w.w.Write(p)
}

type zeroWriter struct{}

func (zeroWriter) Write([]byte) (int, error) { return 0, nil }

func FuzzRead(f *testing.F) {
	f.Add([]byte{8, 1, 16, 2, 24, 7, 32, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1024 {
			t.Skip()
		}
		packet := make([]byte, 4+len(data))
		binary.BigEndian.PutUint32(packet, uint32(len(data)))
		copy(packet[4:], data)
		_, _ = Read(bytes.NewReader(packet), 1024)
	})
}
