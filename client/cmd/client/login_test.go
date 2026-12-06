package main

import (
	"strings"
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
)

func TestResolveLoginTokenSignsTestPlayerWithoutProvidedToken(t *testing.T) {
	now := time.Unix(1791280000, 0)
	token, err := resolveLoginToken(42, "", strings.Repeat("k", 32), 1, now)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := auth.New([]byte(strings.Repeat("k", 32)), 1)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := signer.Verify(token, now)
	if err != nil {
		t.Fatalf("generated token is invalid: %v", err)
	}
	if claims.PlayerID != 42 || claims.RealmID != 1 {
		t.Fatalf("claims = %+v, want player 42 in realm 1", claims)
	}
}

func TestResolveLoginTokenRejectsConflictingLoginInputs(t *testing.T) {
	if _, err := resolveLoginToken(42, "provided-token", strings.Repeat("k", 32), 1, time.Now()); err == nil {
		t.Fatal("expected test player and GAME_TOKEN to be mutually exclusive")
	}
}

func TestResolveLoginTokenRejectsNegativePlayerID(t *testing.T) {
	if _, err := resolveLoginToken(-1, "", strings.Repeat("k", 32), 1, time.Now()); err == nil {
		t.Fatal("expected negative PlayerID to be rejected")
	}
}
