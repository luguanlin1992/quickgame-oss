package config

import (
	"strings"
	"testing"
	"time"
)

func TestWritebackConfiguration(t *testing.T) {
	t.Setenv("GAME_AUTH_KEY", strings.Repeat("k", 32))
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Writeback.Interval != time.Minute || c.Writeback.BatchSize != 32 || c.Writeback.Timeout != 2*time.Second || c.Writeback.MaxPending != 1024 || c.Writeback.MaxBytes != 8<<20 {
		t.Fatalf("bad defaults: %+v", c.Writeback)
	}
	for _, name := range []string{"GAME_WRITEBACK_INTERVAL", "GAME_WRITEBACK_BATCH_SIZE", "GAME_WRITEBACK_TIMEOUT", "GAME_WRITEBACK_MAX_PENDING", "GAME_WRITEBACK_MAX_BYTES"} {
		t.Run(name, func(t *testing.T) {
			for _, v := range []string{"-1", "0", "bad"} {
				t.Setenv(name, v)
				if _, err := Load(); err == nil {
					t.Fatalf("accepted %s=%s", name, v)
				}
			}
		})
	}
}
