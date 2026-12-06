package gamedata

import (
	"errors"
	"sync"
	"testing"
)

type immutable struct{ value string }

func TestReloadKeepsOldSnapshotOnFailure(t *testing.T) {
	decode := func(b []byte) (*immutable, error) {
		if string(b) == "bad" {
			return nil, errors.New("bad data")
		}
		return &immutable{string(b)}, nil
	}
	m, err := New(decode, []byte("old"))
	if err != nil {
		t.Fatal(err)
	}
	old := m.Current()
	if err := m.Reload([]byte("bad")); err == nil {
		t.Fatal("bad package accepted")
	}
	if m.Current() != old {
		t.Fatal("failed reload replaced snapshot")
	}
	if err := m.Reload([]byte("new")); err != nil {
		t.Fatal(err)
	}
	if old.value != "old" || m.Current().value != "new" {
		t.Fatal("snapshot was mutated")
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			for range 30 {
				if m.Current().value == "" {
					t.Error("nil snapshot")
				}
				if err := m.Reload([]byte("new")); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
}
