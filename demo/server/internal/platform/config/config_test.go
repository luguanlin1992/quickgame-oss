package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLoadPrecedence(t *testing.T) {
	t.Chdir(t.TempDir())
	unsetEnv(t, "GAME_WEBSOCKET_ADDR", "GAME_ETCD_ENDPOINTS", "GAME_ETCD_NAMESPACE")
	for path, contents := range map[string]string{
		".env": "GAME_WEBSOCKET_ADDR=127.0.0.1:8081\nGAME_ETCD_NAMESPACE=pj0/shared\n",
		"instance.env": "GAME_WEBSOCKET_ADDR=127.0.0.1:8082\n" +
			"GAME_ETCD_ENDPOINTS='http://127.0.0.1:2379, http://127.0.0.1:2380'\n",
	} {
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name, flag, env, file, want string
	}{
		{"命令行", "127.0.0.1:8084", "127.0.0.1:8083", "instance.env", "127.0.0.1:8084"},
		{"进程环境", "", "127.0.0.1:8083", "instance.env", "127.0.0.1:8083"},
		{"实例文件", "", "", "instance.env", "127.0.0.1:8082"},
		{"公共文件", "", "", "", "127.0.0.1:8081"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.env != "" {
				t.Setenv("GAME_WEBSOCKET_ADDR", tt.env)
			}
			cfg, err := Load(tt.flag, tt.file)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.WebSocketAddr != tt.want {
				t.Fatalf("监听地址为 %q，期望 %q", cfg.WebSocketAddr, tt.want)
			}
			var endpoints []string
			if tt.file != "" {
				endpoints = []string{"http://127.0.0.1:2379", "http://127.0.0.1:2380"}
			}
			if !slices.Equal(cfg.EtcdEndpoints, endpoints) || cfg.EtcdNamespace != "pj0/shared" {
				t.Fatalf("实例或公共 etcd 配置未生效: %v, %q", cfg.EtcdEndpoints, cfg.EtcdNamespace)
			}
		})
	}
}

func TestLoadEnvironmentFileErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	unsetEnv(t, "GAME_WEBSOCKET_ADDR", "GAME_ETCD_ENDPOINTS", "GAME_FRAME_SYNC_WEBSOCKET_URL", "GAME_FRAME_SYNC_KCP_URL")
	cfg, err := Load("", "")
	if err != nil {
		t.Fatalf("默认 .env 缺失时应允许启动: %v", err)
	}
	if cfg.WebSocketAddr != "127.0.0.1:8080" {
		t.Fatalf("默认监听地址不正确: %q", cfg.WebSocketAddr)
	}
	if cfg.FrameSync.WebSocketURL != "ws://127.0.0.1:9697/ws" || cfg.FrameSync.KCPURL != "kcp://127.0.0.1:9697" {
		t.Fatalf("默认帧同步地址不正确: %+v", cfg.FrameSync)
	}
	if _, err := Load("", ".env"); err == nil {
		t.Fatal("显式选择缺失的文件应返回错误")
	}
	path := filepath.Join(t.TempDir(), "invalid.env")
	if err := os.WriteFile(path, []byte("BROKEN"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("", path); err == nil {
		t.Fatal("格式无效的文件应返回错误")
	}
}

func unsetEnv(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoadRejectsInvalidFrameSyncEndpoints(t *testing.T) {
	t.Chdir(t.TempDir())
	unsetEnv(t, "GAME_FRAME_SYNC_WEBSOCKET_URL", "GAME_FRAME_SYNC_KCP_URL")
	for _, tt := range []struct {
		key, value string
	}{
		{"GAME_FRAME_SYNC_WEBSOCKET_URL", "http://example.com/ws"},
		{"GAME_FRAME_SYNC_WEBSOCKET_URL", "ws://0.0.0.0:9697/ws"},
		{"GAME_FRAME_SYNC_KCP_URL", "kcp://example.com"},
		{"GAME_FRAME_SYNC_KCP_URL", "kcp://example.com:65536"},
		{"GAME_FRAME_SYNC_KCP_URL", "kcp://example.com:9697/ws"},
	} {
		t.Run(tt.value, func(t *testing.T) {
			t.Setenv(tt.key, tt.value)
			if _, err := Load("", ""); err == nil {
				t.Fatalf("应拒绝 %s=%s", tt.key, tt.value)
			}
		})
	}
}
