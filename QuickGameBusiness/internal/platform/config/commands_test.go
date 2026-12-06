package config

import (
	"strings"
	"testing"
	"time"
)

func TestCommandsDisabledNeedsNoRedis(t *testing.T) {
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("k", 32))
	t.Setenv("GAME_COMMAND_ENABLED", "false")
	t.Setenv("GAME_COMMAND_REDIS_URL", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Commands.Enabled || cfg.Commands.RedisURL != "" {
		t.Fatalf("禁用命令不应要求 Redis: %+v", cfg.Commands)
	}
}

func TestCommandsConfigValidation(t *testing.T) {
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("a", 32))
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Commands = CommandOptions{
		Enabled: true, RedisURL: "redis://:secret@127.0.0.1:16379/0", Namespace: "test",
		MaxBodyBytes: 16 << 10, MaxMessages: 100000, MaxFailedMessages: 10000,
		Workers: 8, BatchSize: 16, EnqueueTimeout: 2 * time.Second,
		DeliveryTimeout: 3 * time.Second, ReadBlock: time.Second, ClaimIdle: 30 * time.Second,
		RetryMin: time.Second, RetryMax: 30 * time.Second, MaxAttempts: 100, MaxAge: 24 * time.Hour,
	}
	if err := cfg.Validate(); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("缺少 DB/etcd/RPC 时应安全拒绝，且不能泄漏 URI 密码: %v", err)
	}
	cfg.DatabaseURL = "postgres://test/db"
	cfg.Push = PushConfig{Endpoints: []string{"http://127.0.0.1:2379"}, Namespace: "game/dev", RPCAddr: "127.0.0.1:9200", RPCAdvertise: "http://127.0.0.1:9200", RPCKey: strings.Repeat("p", 32), LeaseTTL: 30, MaxInFlight: 64, MaxMessages: 16, MaxBytes: 256 << 10, Timeout: 2 * time.Second}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("有效配置被拒绝: %v", err)
	}
	for name, mutate := range map[string]func(*CommandOptions){
		"invalid URI":                 func(o *CommandOptions) { o.RedisURL = "redis://:secret@127.0.0.1:bad/0" },
		"claim shorter than delivery": func(o *CommandOptions) { o.ClaimIdle = o.DeliveryTimeout },
		"negative body budget":        func(o *CommandOptions) { o.MaxBodyBytes = -1 },
		"retry range":                 func(o *CommandOptions) { o.RetryMax = o.RetryMin / 2 },
	} {
		t.Run(name, func(t *testing.T) {
			bad := cfg
			mutate(&bad.Commands)
			err := bad.Validate()
			if err == nil || strings.Contains(err.Error(), "secret") {
				t.Fatalf("应安全拒绝配置: %v", err)
			}
		})
	}
}
