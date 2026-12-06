package session

import (
	"errors"
	"testing"
	"time"
)

func TestBindOnce(t *testing.T) {
	s := New(1)
	if _, ok := s.Identity(); ok {
		t.Fatal("authenticated before bind")
	}
	id := Identity{RealmID: 7, PlayerID: 42, Generation: 1}
	if err := s.Bind(id); err != nil {
		t.Fatal(err)
	}
	if err := s.Bind(Identity{RealmID: 7, PlayerID: 99, Generation: 2}); err == nil {
		t.Fatal("allowed rebind")
	}
	got, ok := s.Identity()
	if !ok || got != id {
		t.Fatalf("%+v", got)
	}
}

func TestCloseDuringAuthenticate(t *testing.T) {
	s := New(90)
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.Authenticate(func() (Identity, error) {
			close(entered)
			<-release
			return Identity{RealmID: 1, PlayerID: 1, Generation: 1}, nil
		})
	}()
	<-entered
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close blocked on authentication")
	}
	at, ok := s.ClosedAt()
	if !ok {
		t.Fatal("not closed")
	}
	s.Close()
	again, _ := s.ClosedAt()
	if !at.Equal(again) {
		t.Fatal("close time changed")
	}
	close(release)
	if err := <-done; !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	if _, bound := s.Identity(); bound {
		t.Fatal("closed session bound")
	}
}

func TestTryBindRejectsAuthenticationInProgress(t *testing.T) {
	s := New(91)
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.Authenticate(func() (Identity, error) {
			close(entered)
			<-release
			return Identity{RealmID: 1, PlayerID: 2, Generation: 1}, nil
		})
	}()
	<-entered
	bindDone := make(chan error, 1)
	go func() { bindDone <- s.TryBind(Identity{RealmID: 1, PlayerID: 3, Generation: 1}) }()
	select {
	case err := <-bindDone:
		if !errors.Is(err, ErrAuthenticationInProgress) {
			t.Fatalf("TryBind error = %v", err)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("TryBind waited for an in-progress authentication")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, ok := s.Identity(); !ok || got.PlayerID != 2 {
		t.Fatalf("ticket authentication did not retain first identity: %+v, bound=%t", got, ok)
	}
}

func TestTryBindFirstSuccessWinsAgainstTicketAuthenticate(t *testing.T) {
	s := New(92)
	verified := Identity{RealmID: 3, PlayerID: 4, Generation: 5}
	if err := s.TryBind(verified); err != nil {
		t.Fatal(err)
	}
	err := s.Authenticate(func() (Identity, error) {
		return Identity{RealmID: 3, PlayerID: 9, Generation: 6}, nil
	})
	if !errors.Is(err, ErrAlreadyBound) {
		t.Fatalf("ticket Authenticate error = %v", err)
	}
	if got, ok := s.Identity(); !ok || got != verified {
		t.Fatalf("first identity lost: %+v, bound=%t", got, ok)
	}
}
