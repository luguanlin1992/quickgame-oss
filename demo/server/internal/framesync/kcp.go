package framesync

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"time"

	kcp "github.com/xtaci/kcp-go/v5"
)

const kcpIdleTimeout = 10 * time.Second

// ServeKCP accepts JSON lines over KCP and uses the same rooms as ServeHTTP.
// The caller closes the listener to stop accepting new sessions.
func (s *Service) ServeKCP(listener *kcp.Listener) error {
	for {
		conn, err := listener.AcceptKCP()
		if err != nil {
			if errors.Is(err, io.ErrClosedPipe) {
				return nil
			}
			return err
		}
		select {
		case s.connections <- struct{}{}:
			go func() {
				defer func() { <-s.connections }()
				conn.SetMtu(1200)
				conn.SetNoDelay(1, 10, 2, 1)
				conn.SetACKNoDelay(true)
				conn.SetStreamMode(true)
				s.servePeer(kcpMessageConn{conn, bufio.NewReaderSize(conn, maxRequestSize+1)}, "kcp", kcpIdleTimeout)
			}()
		default:
			_ = conn.Close()
		}
	}
}

type kcpMessageConn struct {
	*kcp.UDPSession
	reader *bufio.Reader
}

func (c kcpMessageConn) read(timeout time.Duration) ([]byte, error) {
	if err := c.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	data, err := c.reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		err = errInvalidMessage
	}
	return data, err
}

func (c kcpMessageConn) write(msg event) error {
	if err := c.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	return json.NewEncoder(c).Encode(msg)
}

func (c kcpMessageConn) keepalive() error { return nil }

func (c kcpMessageConn) finish(stop <-chan struct{}) {
	// 给最后的房间列表、错误或结束消息留出有界的重传时间。
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-stop:
	case <-timer.C:
	}
}
