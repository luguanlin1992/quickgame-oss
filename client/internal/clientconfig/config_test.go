package clientconfig

import (
	"strings"
	"testing"
	"time"
)

func TestLoadTimeoutUsesDefault(t *testing.T) {
	t.Setenv("GAME_CLIENT_TIMEOUT", "")

	got, err := LoadTimeout()
	if err != nil {
		t.Fatal(err)
	}
	if got != 5*time.Second {
		t.Fatalf("默认客户端超时 = %s，期望 5s", got)
	}
}

func TestLoadTimeoutReadsDuration(t *testing.T) {
	t.Setenv("GAME_CLIENT_TIMEOUT", "30m")

	got, err := LoadTimeout()
	if err != nil {
		t.Fatal(err)
	}
	if got != 30*time.Minute {
		t.Fatalf("客户端超时 = %s，期望 30m", got)
	}
}

func TestLoadTimeoutRejectsInvalidValue(t *testing.T) {
	t.Setenv("GAME_CLIENT_TIMEOUT", "not-a-duration")

	if _, err := LoadTimeout(); err == nil || !strings.Contains(err.Error(), "GAME_CLIENT_TIMEOUT") {
		t.Fatalf("非法客户端超时错误 = %v", err)
	}
}

func TestLoadTimeoutRejectsNonPositiveValue(t *testing.T) {
	for _, value := range []string{"0s", "-1s"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("GAME_CLIENT_TIMEOUT", value)
			if _, err := LoadTimeout(); err == nil {
				t.Fatal("接受了非正客户端超时")
			}
		})
	}
}
