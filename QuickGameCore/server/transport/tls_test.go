package transport

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"
)

// 捕获的行为：ClientHello 已发送但客户端完全不读，握手写不能永久占用额度。
func TestTLSHandshakeWriteHasDeadline(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	serverSide, clientSide := net.Pipe()
	listener := &singleConnListener{conn: serverSide, closed: make(chan struct{})}
	tlsListener := tls.NewListener(listener, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}})
	opts := testOptions()
	opts.HandshakeTimeout = 20 * time.Millisecond
	s, err := New(opts, echo, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	serverDone := make(chan error, 1)
	go func() { serverDone <- s.Serve(tlsListener) }()
	stalled := &stallReadConn{Conn: clientSide, reading: make(chan struct{}), release: make(chan struct{})}
	// 证书校验不会发生：客户端在读取第一条服务端 TLS 消息前就停住。
	client := tls.Client(stalled, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: "game.test"})
	clientDone := make(chan struct{})
	go func() { _ = client.Handshake(); close(clientDone) }()
	defer func() {
		close(stalled.release)
		clientSide.Close()
		serverSide.Close()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.Drain(ctx)
		<-clientDone
		<-serverDone
	}()
	select {
	case <-stalled.reading:
	case <-time.After(time.Second):
		t.Fatal("client did not send ClientHello")
	}
	deadline := time.NewTimer(250 * time.Millisecond)
	defer deadline.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for s.Stats().Connections != 0 {
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatal("TLS handshake write outlived its timeout and retained the connection")
		}
	}
}

type singleConnListener struct {
	conn   net.Conn
	mu     sync.Mutex
	used   bool
	once   sync.Once
	closed chan struct{}
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	if !l.used {
		l.used = true
		l.mu.Unlock()
		return l.conn, nil
	}
	l.mu.Unlock()
	<-l.closed
	return nil, net.ErrClosed
}
func (l *singleConnListener) Close() error   { l.once.Do(func() { close(l.closed) }); return nil }
func (l *singleConnListener) Addr() net.Addr { return l.conn.LocalAddr() }

type stallReadConn struct {
	net.Conn
	reading, release chan struct{}
	once             sync.Once
}

func (c *stallReadConn) Read([]byte) (int, error) {
	c.once.Do(func() { close(c.reading) })
	<-c.release
	return 0, io.EOF
}
