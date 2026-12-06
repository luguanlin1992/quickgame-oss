package auth

import (
	"strings"
	"testing"
	"time"
)

func TestTicketIdentityAndRejection(t *testing.T) {
	now := time.Unix(1800000000, 0)
	signer, err := New([]byte(strings.Repeat("a", 32)), 7)
	if err != nil {
		t.Fatal(err)
	}
	token, err := signer.Sign(42, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	got, err := signer.Verify(token, now.Add(time.Second))
	if err != nil || got.RealmID != 7 || got.PlayerID != 42 {
		t.Fatalf("%+v %v", got, err)
	}
	other, _ := New([]byte(strings.Repeat("a", 32)), 8)
	wrongKey, _ := New([]byte(strings.Repeat("b", 32)), 7)
	for _, tt := range []struct {
		name, token string
		signer      *Signer
		at          time.Time
	}{
		{"expired", token, signer, now.Add(time.Minute)},
		{"future", token, signer, now.Add(-time.Second)},
		{"tampered", "x" + token, signer, now},
		{"malformed", "invalid", signer, now},
		{"wrong realm", token, other, now},
		{"wrong key", token, wrongKey, now},
		{"oversized", strings.Repeat("x", 8192), signer, now},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.signer.Verify(tt.token, tt.at); err == nil {
				t.Fatal("accepted invalid ticket")
			}
		})
	}
}

func TestTicketConfiguration(t *testing.T) {
	if _, err := New([]byte("weak"), 1); err == nil {
		t.Fatal("accepted weak key")
	}
	key := []byte(strings.Repeat("a", 32))
	s, _ := New(key, 1)
	token, _ := s.Sign(1, time.Unix(1800000000, 0), time.Minute)
	key[0] = 'x'
	if _, err := s.Verify(token, time.Unix(1800000000, 0)); err != nil {
		t.Fatal("key alias", err)
	}
	for _, ttl := range []time.Duration{0, -time.Second, 25 * time.Hour} {
		if _, err := s.Sign(1, time.Now(), ttl); err == nil {
			t.Fatal("accepted invalid TTL")
		}
	}
	if _, err := s.Sign(0, time.Now(), time.Minute); err == nil {
		t.Fatal("accepted zero player")
	}
}

func TestTicketSupportsSignedPlayerIDs(t *testing.T) {
	s, err := New([]byte(strings.Repeat("a", 32)), 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, playerID := range []int64{-1, int64(^uint64(0) >> 1)} {
		token, err := s.Sign(playerID, time.Unix(1800000000, 0), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		claims, err := s.Verify(token, time.Unix(1800000001, 0))
		if err != nil || claims.PlayerID != playerID {
			t.Fatalf("signed player id %d became %d: %v", playerID, claims.PlayerID, err)
		}
	}
}
