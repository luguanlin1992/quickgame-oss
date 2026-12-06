// Package wire 实现有长度上限的 TCP protobuf 帧。
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"google.golang.org/protobuf/proto"
	"io"
)

// ErrFrameSize 报告帧长度为零、超过上限或 Envelope 为空。
var ErrFrameSize = errors.New("invalid frame size")

// Read 读取大端长度前缀和 Protobuf Envelope，并在分配前检查 max 上限。
func Read(r io.Reader, max uint32) (*frameworkv1.Envelope, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > max {
		return nil, ErrFrameSize
	}
	body := make([]byte, int(n))
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	msg := new(frameworkv1.Envelope)
	if err := (proto.UnmarshalOptions{RecursionLimit: 32}).Unmarshal(body, msg); err != nil {
		return nil, fmt.Errorf("decode envelope: %w", err)
	}
	return msg, nil
}

// Write 将 Envelope 编码为长度帧；编码结果超过 max 时不写入载荷。
func Write(w io.Writer, msg *frameworkv1.Envelope, max uint32) error {
	if msg == nil {
		return ErrFrameSize
	}
	size := proto.Size(msg)
	if size == 0 || uint64(size) > uint64(max) {
		return ErrFrameSize
	}
	body, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)))
	if err := writeAll(w, header[:]); err != nil {
		return err
	}
	return writeAll(w, body)
}

func writeAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if n < 0 || n > len(p) {
			return io.ErrShortWrite
		}
		p = p[n:]
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}
