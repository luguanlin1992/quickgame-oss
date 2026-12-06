package rpc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	n "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
)

func TestGRPCTLSVerifiesServerCertificate(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	var calls atomic.Int32
	h, _ := NewHandler(acceptFunc(func(context.Context, n.Delivery) error { calls.Add(1); return nil }), ServerOptions{Key: internalKey, MaxBytes: 1024, MaxInFlight: 1, Timeout: time.Second})
	srv := h.NewServer(&tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	defer srv.Stop()
	node := nodeAt("https://" + ln.Addr().String())
	untrusted := clientFor(t, ClientOptions{Key: internalKey, MaxBytes: 1024, Timeout: time.Second})
	if err := untrusted.Forward(context.Background(), node, delivery()); err == nil {
		t.Fatal("接受了不受信任的证书")
	}
	if calls.Load() != 0 {
		t.Fatal("证书认证前进入接收器")
	}
	trusted := clientFor(t, ClientOptions{Key: internalKey, MaxBytes: 1024, Timeout: time.Second, TLS: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}})
	if err := trusted.Forward(context.Background(), node, delivery()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("合法 TLS 投递失败")
	}
	if _, err := NewClient(ClientOptions{Key: strings.Repeat("k", 32), MaxBytes: 1024, Timeout: time.Second, TLS: &tls.Config{InsecureSkipVerify: true}}); err == nil {
		t.Fatal("允许跳过证书校验")
	}
}
