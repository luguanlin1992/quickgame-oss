package main

import (
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestScenePProfDisabledAndEnabled(t *testing.T) {
	server, listener, err := startScenePProf(false, "")
	if err != nil || server != nil || listener != nil {
		t.Fatalf("disabled pprof started: server=%v listener=%v err=%v", server, listener, err)
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()
	server, listener, err = startScenePProf(true, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer stopScenePProf(server)
	go func() { _ = serveScenePProf(server, listener) }()
	resp, err := http.Get("http://" + addr + "/debug/pprof/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(body) == 0 {
		t.Fatalf("pprof index status=%d body=%q", resp.StatusCode, body)
	}
	for _, path := range []string{"cmdline", "symbol"} {
		resp, err := http.Get("http://" + addr + "/debug/pprof/" + path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d", path, resp.StatusCode)
		}
	}
	if listener == nil {
		t.Fatal("missing listener")
	}
	if err := stopScenePProf(server); err != nil {
		t.Fatalf("stop pprof: %v", err)
	}
	_ = listener.Close()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		l, err := net.Listen("tcp", addr)
		if err == nil {
			_ = l.Close()
			return
		}
		time.Sleep(time.Millisecond * 10)
	}
	t.Fatal("pprof listener was not released")
}

func TestScenePProfServeErrorIsReported(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = listener.Close()
	server := &http.Server{Handler: http.NewServeMux()}
	if err := serveScenePProf(server, listener); err == nil {
		t.Fatal("unexpected pprof listener exit was not reported")
	}
}
