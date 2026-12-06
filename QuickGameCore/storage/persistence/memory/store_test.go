package memory

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
)

type testEntity struct {
	Name string `json:"name"`
}
type testOtherEntity struct {
	Name string `json:"name"`
}
type testState struct{ Session *entity.Session }

func testRegistry(t *testing.T) *entity.Registry {
	t.Helper()
	r := new(entity.Registry)
	if err := entity.Register[testEntity](r, entity.Schema{Table: "player_records", Fields: []entity.Field{{GoName: "Name", Column: "name", GoType: "string", Type: "text"}}}); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMemoryIsolatesPlayersAndEntityTypes(t *testing.T) {
	ctx := context.Background()
	r := testRegistry(t)
	if err := entity.Register[testOtherEntity](r, entity.Schema{Table: "player_notes", Fields: []entity.Field{{GoName: "Name", Column: "name", GoType: "string", Type: "text"}}}); err != nil {
		t.Fatal(err)
	}
	s, err := New[testState](r, func(_ persistence.Key, session *entity.Session) *testState { return &testState{Session: session} }, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	one := persistence.Key{RealmID: 1, PlayerID: 101}
	two := persistence.Key{RealmID: 1, PlayerID: 102}
	for _, k := range []persistence.Key{one, two} {
		if err = s.EnsurePlayer(ctx, k); err != nil {
			t.Fatal(err)
		}
	}
	setProfile := func(k persistence.Key, id, name string) {
		t.Helper()
		_, e := s.Execute(ctx, k, persistence.Operation{Owner: ownership.Token{}, Command: 1, ID: id, Digest: [32]byte{1}, MaxResponseBytes: 32}, func(st *testState) ([]byte, error) {
			v, e := entity.Get[testEntity](st.Session)
			if e != nil {
				return nil, e
			}
			v.Name = name
			return []byte("ok"), nil
		})
		if e != nil {
			t.Fatal(e)
		}
	}
	setNote := func(k persistence.Key, id, name string) {
		t.Helper()
		_, e := s.Execute(ctx, k, persistence.Operation{Owner: ownership.Token{}, Command: 2, ID: id, Digest: [32]byte{2}, MaxResponseBytes: 32}, func(st *testState) ([]byte, error) {
			v, e := entity.Get[testOtherEntity](st.Session)
			if e != nil {
				return nil, e
			}
			v.Name = name
			return []byte("ok"), nil
		})
		if e != nil {
			t.Fatal(e)
		}
	}
	setProfile(one, "p1", "player-one")
	setNote(one, "n1", "note-one")
	setProfile(two, "p2", "player-two")
	read := func(k persistence.Key, get func(*testState) (string, error)) string {
		t.Helper()
		b, e := s.Execute(ctx, k, persistence.Operation{Owner: ownership.Token{}, Command: 9, ReadOnly: true, MaxResponseBytes: 32}, func(st *testState) ([]byte, error) { v, e := get(st); return []byte(v), e })
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	if got := read(one, func(st *testState) (string, error) {
		v, e := entity.Get[testEntity](st.Session)
		if e != nil {
			return "", e
		}
		return v.Name, nil
	}); got != "player-one" {
		t.Fatalf("player 1 record: %q", got)
	}
	if got := read(one, func(st *testState) (string, error) {
		v, e := entity.Get[testOtherEntity](st.Session)
		if e != nil {
			return "", e
		}
		return v.Name, nil
	}); got != "note-one" {
		t.Fatalf("player 1 second entity: %q", got)
	}
	if got := read(two, func(st *testState) (string, error) {
		v, e := entity.Get[testEntity](st.Session)
		if e != nil {
			return "", e
		}
		return v.Name, nil
	}); got != "player-two" {
		t.Fatalf("player 2 record: %q", got)
	}
}

func TestEvictRetainsDurablePlayerAndReplayData(t *testing.T) {
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 44}
	token := ownership.Token{}
	s, err := New[testState](testRegistry(t), func(_ persistence.Key, s *entity.Session) *testState { return &testState{Session: s} }, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.EnsurePlayer(ctx, key); err != nil {
		t.Fatal(err)
	}
	op := persistence.Operation{Owner: token, Command: 1, ID: "durable", Digest: [32]byte{1}, MaxResponseBytes: 32}
	if _, err = s.Execute(ctx, key, op, func(st *testState) ([]byte, error) {
		p, e := entity.Get[testEntity](st.Session)
		if e != nil {
			return nil, e
		}
		p.Name = "kept"
		return []byte("response"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.Evict(key, token); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Execute(ctx, key, op, func(*testState) ([]byte, error) { return nil, errors.New("replay handler must not run") }); err != nil || string(got) != "response" {
		t.Fatalf("replay after eviction: %q %v", got, err)
	}
	got, err := s.Execute(ctx, key, persistence.Operation{Owner: token, Command: 2, ReadOnly: true, MaxResponseBytes: 32}, func(st *testState) ([]byte, error) {
		p, e := entity.Get[testEntity](st.Session)
		if e != nil {
			return nil, e
		}
		return []byte(p.Name), nil
	})
	if err != nil || string(got) != "kept" {
		t.Fatalf("read after eviction: %q %v", got, err)
	}
}

func TestEpochZeroTokenIdentityCannotChangeWithoutEviction(t *testing.T) {
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 45}
	s, err := New[testState](testRegistry(t), func(_ persistence.Key, s *entity.Session) *testState { return &testState{Session: s} }, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.EnsurePlayer(ctx, key); err != nil {
		t.Fatal(err)
	}
	write := func(owner ownership.Token, id string) error {
		_, e := s.Execute(ctx, key, persistence.Operation{Owner: owner, Command: 1, ID: id, Digest: [32]byte{1}, MaxResponseBytes: 4}, func(*testState) ([]byte, error) { return []byte("ok"), nil })
		return e
	}
	if err = write(ownership.Token{}, "zero"); err != nil {
		t.Fatal(err)
	}
	if err = write(ownership.Token{NodeID: "other"}, "other"); !errors.Is(err, ownership.ErrLost) {
		t.Fatalf("changed Epoch=0 owner accepted: %v", err)
	}
}

func TestCommittedResultsCountTowardMemoryCapacity(t *testing.T) {
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 46}
	s, err := New[testState](testRegistry(t), func(_ persistence.Key, s *entity.Session) *testState { return &testState{Session: s} }, Limits{MaxBytes: 225})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.EnsurePlayer(ctx, key); err != nil {
		t.Fatal(err)
	}
	for i := byte(1); i <= 3; i++ {
		op := persistence.Operation{Owner: ownership.Token{}, Command: uint32(i), ID: fmt.Sprint(i), Digest: [32]byte{i}, MaxResponseBytes: 4}
		_, err = s.Execute(ctx, key, op, func(st *testState) ([]byte, error) {
			p, e := entity.Get[testEntity](st.Session)
			if e != nil {
				return nil, e
			}
			p.Name = fmt.Sprint(i)
			return []byte("x"), nil
		})
		if i < 3 && err != nil {
			t.Fatalf("operation %d: %v", i, err)
		}
		if i == 3 && !errors.Is(err, persistence.ErrCapacity) {
			t.Fatalf("third committed result should exceed capacity, got %v", err)
		}
	}
	got, err := s.Execute(ctx, key, persistence.Operation{Owner: ownership.Token{}, Command: 9, ReadOnly: true, MaxResponseBytes: 32}, func(st *testState) ([]byte, error) {
		p, e := entity.Get[testEntity](st.Session)
		if e != nil {
			return nil, e
		}
		return []byte(p.Name), nil
	})
	if err != nil || string(got) != "2" {
		t.Fatalf("capacity failure published candidate: %q %v", got, err)
	}
	if got, err := s.Execute(ctx, key, persistence.Operation{Owner: ownership.Token{}, Command: 2, ID: "2", Digest: [32]byte{2}, MaxResponseBytes: 4}, func(*testState) ([]byte, error) { return nil, errors.New("committed response must remain available") }); err != nil || string(got) != "x" {
		t.Fatalf("capacity failure discarded durable replay: %q %v", got, err)
	}
}

func TestConcurrentEvictRejectsActiveRequest(t *testing.T) {
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 47}
	token := ownership.Token{}
	s, err := New[testState](testRegistry(t), func(_ persistence.Key, s *entity.Session) *testState { return &testState{Session: s} }, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.EnsurePlayer(ctx, key); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, e := s.Execute(ctx, key, persistence.Operation{Owner: token, Command: 1, ID: "active", Digest: [32]byte{1}, MaxResponseBytes: 4}, func(st *testState) ([]byte, error) {
			close(started)
			<-release
			p, er := entity.Get[testEntity](st.Session)
			if er != nil {
				return nil, er
			}
			p.Name = "safe"
			return []byte("ok"), nil
		})
		done <- e
	}()
	<-started
	evicted := make(chan error, 1)
	go func() { evicted <- s.Evict(key, token) }()
	select {
	case e := <-evicted:
		if e == nil {
			t.Fatal("active cache was evicted")
		}
	case <-time.After(time.Second):
		close(release)
		<-done
		t.Fatal("Evict waited on active request instead of rejecting it")
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if err = s.Evict(key, token); err != nil {
		t.Fatal(err)
	}
	got, err := s.Execute(ctx, key, persistence.Operation{Owner: token, Command: 2, ReadOnly: true, MaxResponseBytes: 8}, func(st *testState) ([]byte, error) {
		p, e := entity.Get[testEntity](st.Session)
		if e != nil {
			return nil, e
		}
		return []byte(p.Name), nil
	})
	if err != nil || string(got) != "safe" {
		t.Fatalf("active write lost after reuse: %q %v", got, err)
	}
}

func TestDeferredEntityOverlayAndDurableMerge(t *testing.T) {
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 42}
	token := ownership.Token{NodeID: "single", Epoch: 0}
	s, err := New[testState](testRegistry(t), func(_ persistence.Key, session *entity.Session) *testState { return &testState{Session: session} }, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EnsurePlayer(ctx, key); err != nil {
		t.Fatal(err)
	}
	op := func(id string, cmd uint32, policy persistence.Durability, name string) (string, error) {
		out, e := s.ExecuteWithPolicy(ctx, key, persistence.Operation{Owner: token, Command: cmd, ID: id, Digest: [32]byte{byte(cmd)}, MaxResponseBytes: 32}, policy, func(st *testState) ([]byte, error) {
			p, e := entity.Get[testEntity](st.Session)
			if e != nil {
				return nil, e
			}
			p.Name = name
			return []byte(name), nil
		})
		return string(out), e
	}
	if _, err = op("a", 1, persistence.Deferred, "first"); err != nil {
		t.Fatal(err)
	}
	if got, err := op("b", 2, persistence.Durable, "second"); err != nil || got != "second" {
		t.Fatalf("durable operation: got=%q err=%v", got, err)
	}
	if err = s.Flush(ctx, key, token); err != nil {
		t.Fatal(err)
	}
	got, err := s.Execute(ctx, key, persistence.Operation{Owner: token, Command: 3, ID: "read", Digest: [32]byte{3}, ReadOnly: true, MaxResponseBytes: 32}, func(st *testState) ([]byte, error) {
		p, e := entity.Get[testEntity](st.Session)
		if e != nil {
			return nil, e
		}
		return []byte(p.Name), nil
	})
	if err != nil || string(got) != "second" {
		t.Fatalf("read after commits: %q %v", got, err)
	}
}
