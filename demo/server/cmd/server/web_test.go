package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestWebHandler(t *testing.T) {
	files := fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><title>QuickGame</title>")},
		"game.js":    {Data: []byte("console.log('game')")},
	}
	if _, err := webHandler(fstest.MapFS{}); err == nil {
		t.Fatal("缺少 index.html 的发布包应拒绝启动")
	}
	handler, err := webHandler(files)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/game.js"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s: status=%d headers=%v", path, response.Code, response.Header())
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/missing.js", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("缺失资源状态码=%d", response.Code)
	}
}
