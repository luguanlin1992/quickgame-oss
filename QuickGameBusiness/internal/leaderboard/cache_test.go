package leaderboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"

	"example.local/demo/internal/battle"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type sourceProbe struct {
	revision int64
	entries  []battle.WinEntry
	realms   []uint32
}

// redisProbe 只覆盖排行榜调用的 GET/EVAL；其 Eval 以互斥临界区模拟 Lua 的原子修订比较。
type redisProbe struct {
	redis.UniversalClient
	mu              sync.Mutex
	values          map[string]string
	getErr, evalErr error
}

func newRedisProbe() *redisProbe { return &redisProbe{values: make(map[string]string)} }
func (r *redisProbe) Get(ctx context.Context, key string) *redis.StringCmd {
	cmd := redis.NewStringCmd(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.getErr != nil {
		cmd.SetErr(r.getErr)
		return cmd
	}
	value, ok := r.values[key]
	if !ok {
		cmd.SetErr(redis.Nil)
	} else {
		cmd.SetVal(value)
	}
	return cmd
}
func (r *redisProbe) Eval(ctx context.Context, _ string, keys []string, args ...interface{}) *redis.Cmd {
	cmd := redis.NewCmd(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.evalErr != nil {
		cmd.SetErr(r.evalErr)
		return cmd
	}
	var incoming int64
	switch v := args[0].(type) {
	case int64:
		incoming = v
	case int:
		incoming = int64(v)
	case string:
		incoming, _ = strconv.ParseInt(v, 10, 64)
	default:
		incoming, _ = strconv.ParseInt(fmt.Sprint(v), 10, 64)
	}
	var old cachedBoard
	if json.Unmarshal([]byte(r.values[keys[0]]), &old) == nil && old.Revision > incoming {
		cmd.SetVal(int64(0))
		return cmd
	}
	var payload string
	switch v := args[1].(type) {
	case []byte:
		payload = string(v)
	case string:
		payload = v
	default:
		payload = fmt.Sprint(v)
	}
	r.values[keys[0]] = payload
	cmd.SetVal(int64(1))
	return cmd
}

func (s *sourceProbe) LeaderboardRevision(_ context.Context, realm uint32) (int64, error) {
	s.realms = append(s.realms, realm)
	return s.revision, nil
}
func (s *sourceProbe) TopWins(_ context.Context, realm uint32, limit int) (int64, []battle.WinEntry, error) {
	s.realms = append(s.realms, realm)
	return s.revision, s.entries, nil
}

func TestTopUsesPostgresWhenRedisIsDisabled(t *testing.T) {
	source := &sourceProbe{revision: 3, entries: []battle.WinEntry{{PlayerID: 8, Wins: 4}, {PlayerID: 12, Wins: 4}}}
	service, err := New(source, nil, "unit")
	if err != nil {
		t.Fatal(err)
	}
	got, err := service.Top(context.Background(), 9)
	if err != nil || len(got) != 2 || got[0].PlayerID != 8 || got[1].PlayerID != 12 {
		t.Fatalf("Top() = %#v, %v", got, err)
	}
	if len(source.realms) != 2 || source.realms[0] != 9 || source.realms[1] != 9 {
		t.Fatalf("unexpected realm queries: %v", source.realms)
	}
}

func TestTopReturnsEmptyPostgresLeaderboard(t *testing.T) {
	service, err := New(&sourceProbe{}, nil, "unit")
	if err != nil {
		t.Fatal(err)
	}
	got, err := service.Top(context.Background(), 1)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty Top() = %#v, %v", got, err)
	}
}

func TestNewTreatsTypedNilRedisClientAsDisabled(t *testing.T) {
	var client *redis.Client
	service, err := New(&sourceProbe{revision: 1, entries: []battle.WinEntry{{PlayerID: 3, Wins: 1}}}, client, "unit")
	if err != nil {
		t.Fatal(err)
	}
	if service.cache != nil {
		t.Fatal("typed nil Redis client must disable cache")
	}
	got, err := service.Top(context.Background(), 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("Top() with typed nil cache = %#v, %v", got, err)
	}
}

func TestTopRedisHitAndLostKeyRefill(t *testing.T) {
	ctx := context.Background()
	source := &sourceProbe{revision: 4, entries: []battle.WinEntry{{PlayerID: 5, Wins: 7}}}
	cache := newRedisProbe()
	service, _ := New(source, cache, "alpha")
	first, err := service.Top(ctx, 2)
	if err != nil || len(first) != 1 {
		t.Fatalf("initial Top=%v, %v", first, err)
	}
	if len(source.realms) != 2 {
		t.Fatalf("first query should read revision and rows, got calls %v", source.realms)
	}
	second, err := service.Top(ctx, 2)
	if err != nil || len(second) != 1 {
		t.Fatalf("cached Top=%v, %v", second, err)
	}
	if len(source.realms) != 3 {
		t.Fatalf("matching revision should avoid PG row query, calls=%v", source.realms)
	}
	cache.mu.Lock()
	delete(cache.values, "alpha:leaderboard:2")
	cache.mu.Unlock()
	if _, err = service.Top(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if len(source.realms) != 5 {
		t.Fatalf("lost key should query PG and refill, calls=%v", source.realms)
	}
}

func TestSameRevisionCorruptCacheIsReplacedFromPostgres(t *testing.T) {
	ctx := context.Background()
	source := &sourceProbe{revision: 4, entries: []battle.WinEntry{{PlayerID: 4, Wins: 3}}}
	cache := newRedisProbe()
	service, _ := New(source, cache, "alpha")
	cache.values["alpha:leaderboard:1"] = `{"revision":4,"entries":[{"PlayerID":4,"Wins":4},{"PlayerID":4,"Wins":2}]}`
	got, err := service.Top(ctx, 1)
	if err != nil || len(got) != 1 || got[0].Wins != 3 {
		t.Fatalf("fallback Top()=%#v, %v", got, err)
	}
	var repaired cachedBoard
	if err = json.Unmarshal([]byte(cache.values["alpha:leaderboard:1"]), &repaired); err != nil || repaired.Revision != 4 || len(repaired.Entries) != 1 || repaired.Entries[0].Wins != 3 {
		t.Fatalf("same revision corrupt value not repaired: %#v, %v", repaired, err)
	}
}

func TestCacheEntriesRejectDuplicatePlayerIDs(t *testing.T) {
	if validEntries([]battle.WinEntry{{PlayerID: 4, Wins: 5}, {PlayerID: 4, Wins: 3}}) {
		t.Fatal("cache entries with duplicate player IDs must be rejected")
	}
}

func TestTopFallsBackWhenRedisFails(t *testing.T) {
	ctx := context.Background()
	source := &sourceProbe{revision: 2, entries: []battle.WinEntry{{PlayerID: 9, Wins: 3}}}
	cache := newRedisProbe()
	service, _ := New(source, cache, "alpha")
	cache.getErr = errors.New("redis unavailable")
	got, err := service.Top(ctx, 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("GET failure Top=%v, %v", got, err)
	}
	cache.getErr = nil
	cache.evalErr = errors.New("redis unavailable")
	got, err = service.Top(ctx, 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("EVAL failure Top=%v, %v", got, err)
	}
}

func TestOldRevisionBackfillCannotReplaceNewerCache(t *testing.T) {
	ctx := context.Background()
	source := &sourceProbe{revision: 4, entries: []battle.WinEntry{{PlayerID: 1, Wins: 2}}}
	cache := newRedisProbe()
	service, _ := New(source, cache, "alpha")
	newer, _ := json.Marshal(cachedBoard{Revision: 5, Entries: []battle.WinEntry{{PlayerID: 7, Wins: 8}}})
	cache.values["alpha:leaderboard:3"] = string(newer)
	_, err := service.refreshAt(ctx, 3, 4)
	if err != nil {
		t.Fatal(err)
	}
	var got cachedBoard
	if err = json.Unmarshal([]byte(cache.values["alpha:leaderboard:3"]), &got); err != nil {
		t.Fatal(err)
	}
	if got.Revision != 5 || got.Entries[0].PlayerID != 7 {
		t.Fatalf("old fill replaced new cache: %#v", got)
	}
}

func TestLeaderboardCacheIsolatedByNamespaceAndRealm(t *testing.T) {
	ctx := context.Background()
	cache := newRedisProbe()
	sourceA := &sourceProbe{revision: 1, entries: []battle.WinEntry{{PlayerID: 1, Wins: 1}}}
	sourceB := &sourceProbe{revision: 1, entries: []battle.WinEntry{{PlayerID: 2, Wins: 2}}}
	a, _ := New(sourceA, cache, "alpha")
	b, _ := New(sourceB, cache, "beta")
	if _, err := a.Top(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Top(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Top(ctx, 1); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"alpha:leaderboard:1", "alpha:leaderboard:2", "beta:leaderboard:1"} {
		if _, ok := cache.values[key]; !ok {
			t.Errorf("missing isolated key %q", key)
		}
	}
	if cache.values["alpha:leaderboard:1"] == cache.values["beta:leaderboard:1"] {
		t.Fatal("namespace cache entries collided")
	}
}

func TestRedisLuaBackfillHandlesMalformedAndNewerValues(t *testing.T) {
	server, err := miniredis.Run()
	if err != nil {
		t.Skipf("miniredis 需要本地监听权限：%v", err)
	}
	t.Cleanup(server.Close)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	source := &sourceProbe{revision: 4, entries: []battle.WinEntry{{PlayerID: 4, Wins: 3}}}
	service, err := New(source, client, "lua-test")
	if err != nil {
		t.Fatal(err)
	}
	key := "lua-test:leaderboard:1"
	for _, malformed := range []string{"not-json", `[]`, `{"revision":"invalid","entries":[]}`, `{"revision":4,"entries":[{"PlayerID":4,"Wins":0}]}`} {
		if err = client.Set(ctx, key, malformed, 0).Err(); err != nil {
			t.Fatal(err)
		}
		if _, err = service.Top(ctx, 1); err != nil {
			t.Fatalf("Top with malformed Redis value %q: %v", malformed, err)
		}
		var board cachedBoard
		raw, getErr := client.Get(ctx, key).Bytes()
		if getErr != nil || json.Unmarshal(raw, &board) != nil || board.Revision != 4 || len(board.Entries) != 1 {
			t.Fatalf("malformed value was not repaired: %q, %v", raw, getErr)
		}
	}
	newer, _ := json.Marshal(cachedBoard{Revision: 5, Entries: []battle.WinEntry{{PlayerID: 5, Wins: 8}}})
	if err = client.Set(ctx, key, newer, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err = service.refreshAt(ctx, 1, 4); err != nil {
		t.Fatal(err)
	}
	raw, err := client.Get(ctx, key).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var board cachedBoard
	if err = json.Unmarshal(raw, &board); err != nil || board.Revision != 5 || board.Entries[0].PlayerID != 5 {
		t.Fatalf("old backfill overwrote newer Redis value: %s (%v)", raw, err)
	}
}
