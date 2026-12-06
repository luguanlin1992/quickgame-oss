package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestLoadAndValidate(t *testing.T) {
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("k", 32))
	t.Setenv("GAME_TCP_ADDR", "127.0.0.1:0")
	t.Setenv("GAME_HTTP_ADDR", "127.0.0.1:0")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxFrameBytes != 256*1024 || cfg.RealmID == 0 {
		t.Fatalf("invalid defaults %+v", cfg)
	}
	for _, tt := range []struct {
		name   string
		mutate func(*Config)
	}{
		{"weak auth", func(c *Config) { c.AuthKey = "short" }},
		{"public plaintext", func(c *Config) { c.TCPAddr = "0.0.0.0:9000" }},
		{"public admin", func(c *Config) { c.HTTPAddr = "0.0.0.0:9001" }},
		{"zero mailbox", func(c *Config) { c.MailboxSize = 0 }},
		{"zero limit", func(c *Config) { c.MaxConnections = 0 }},
		{"partial TLS", func(c *Config) { c.TLSCert = "cert.pem" }},
		{"zero timeout", func(c *Config) { c.RequestTimeout = 0 }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bad := cfg
			tt.mutate(&bad)
			if err := bad.Validate(); err == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
	t.Setenv("GAME_MAX_CONNECTIONS", "not-a-number")
	if _, err := Load(); err == nil {
		t.Fatal("ignored malformed environment")
	}
}

func TestLifecycleCapacityConfig(t *testing.T) {
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("k", 32))
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PlayerIdleTimeout != 5*time.Minute || c.PlayerSweepInterval != 10*time.Second || c.DiscardTransientOnIdle || c.MaxQueued != 10000 || c.MaxQueuedBytes != 64<<20 {
		t.Fatal("incorrect defaults")
	}
	for _, mutate := range []func(*Config){func(c *Config) { c.MaxQueued = 0 }, func(c *Config) { c.MaxQueuedBytes = 0 }, func(c *Config) { c.PlayerIdleTimeout = 0 }, func(c *Config) { c.PlayerSweepInterval = 0 }, func(c *Config) { c.DBMaxInFlight = c.DBMaxConns }, func(c *Config) { c.DBMaxConns = 0 }} {
		bad := c
		mutate(&bad)
		if bad.Validate() == nil {
			t.Fatal("accepted invalid config")
		}
	}
	t.Setenv("GAME_DISCARD_TRANSIENT_ON_IDLE", "true")
	t.Setenv("GAME_DB_MAX_CONNS", "24")
	t.Setenv("GAME_DB_MAX_INFLIGHT", "20")
	c, err = Load()
	if err != nil || !c.DiscardTransientOnIdle || c.DBMaxConns != 24 || c.DBMaxInFlight != 20 {
		t.Fatal(err)
	}
	t.Setenv("GAME_DISCARD_TRANSIENT_ON_IDLE", "maybe")
	if _, err = Load(); err == nil {
		t.Fatal("invalid boolean")
	}
}

func TestPProfConfig(t *testing.T) {
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("k", 32))
	old, had := os.LookupEnv("GAME_PPROF")
	if err := os.Unsetenv("GAME_PPROF"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv("GAME_PPROF", old)
		} else {
			_ = os.Unsetenv("GAME_PPROF")
		}
	})
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.PProf {
		t.Fatal("pprof should be disabled by default")
	}
	t.Setenv("GAME_PPROF", "true")
	c, err = Load()
	if err != nil || !c.PProf {
		t.Fatalf("GAME_PPROF=true: cfg=%+v err=%v", c, err)
	}
	t.Setenv("GAME_PPROF", "definitely")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "GAME_PPROF") {
		t.Fatalf("expected clear GAME_PPROF error, got %v", err)
	}
}

func TestAlternativeGameListeners(t *testing.T) {
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("k", 32))
	t.Setenv("GAME_TCP_ADDR", "")
	t.Setenv("GAME_WEBSOCKET_ADDR", "127.0.0.1:9002")
	t.Setenv("GAME_KCP_ADDR", "127.0.0.1:9003")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.TCPAddr != "" || c.WebSocketAddr != "127.0.0.1:9002" || c.KCPAddr != "127.0.0.1:9003" {
		t.Fatalf("listeners=%+v", c)
	}
	c.WebSocketAddr = ""
	c.KCPAddr = ""
	if c.Validate() == nil {
		t.Fatal("accepted configuration without any game listener")
	}
}
