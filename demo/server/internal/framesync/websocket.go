package framesync

import (
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"pj0.local/server/internal/platform/wsorigin"
)

var upgrader = websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: wsorigin.Preview}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	select {
	case <-s.stop:
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	default:
	}
	select {
	case s.connections <- struct{}{}:
		defer func() { <-s.connections }()
	default:
		http.Error(w, "full", http.StatusServiceUnavailable)
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(maxRequestSize)
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(pongTimeout)) })
	s.servePeer(webSocketConn{conn}, "websocket", pongTimeout)
}

type webSocketConn struct{ *websocket.Conn }

func (c webSocketConn) read(timeout time.Duration) ([]byte, error) {
	if err := c.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	kind, data, err := c.ReadMessage()
	if err == nil && kind != websocket.TextMessage {
		err = errInvalidMessage
	}
	return data, err
}

func (c webSocketConn) write(msg event) error {
	if err := c.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	return c.WriteJSON(msg)
}

func (c webSocketConn) keepalive() error {
	return c.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout))
}

func (c webSocketConn) finish(<-chan struct{}) {
	_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(writeTimeout))
}
