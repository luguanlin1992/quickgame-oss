// Package leaderboard 提供 PostgreSQL 权威、Redis 可丢弃的区服胜场榜。
package leaderboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"example.local/demo/internal/battle"
	"github.com/redis/go-redis/v9"
)

// Source 是权威榜单数据源；修订号和榜单快照由同一 PostgreSQL 事务读取。
type Source interface {
	LeaderboardRevision(context.Context, uint32) (int64, error)
	TopWins(context.Context, uint32, int) (int64, []battle.WinEntry, error)
}

type cachedBoard struct {
	Revision int64             `json:"revision"`
	Entries  []battle.WinEntry `json:"entries"`
}

// Service 负责校验 Redis 缓存并在缓存不可用时直接回退 PostgreSQL。
type Service struct {
	source    Source
	cache     redis.UniversalClient
	namespace string
}

// New 创建排行榜服务；cache 可为 nil，此时所有查询直接读取 PostgreSQL。
func New(source Source, cache redis.UniversalClient, namespace string) (*Service, error) {
	if source == nil {
		return nil, errors.New("leaderboard source is required")
	}
	namespace = strings.Trim(strings.TrimSpace(namespace), ":")
	if namespace == "" {
		return nil, errors.New("leaderboard namespace is required")
	}
	// 防止调用方把 nil 的具体 Redis 指针转换为非 nil interface 后被当作可用连接。
	if isNilClient(cache) {
		cache = nil
	}
	return &Service{source: source, cache: cache, namespace: namespace}, nil
}

func isNilClient(client redis.UniversalClient) bool {
	if client == nil {
		return true
	}
	v := reflect.ValueOf(client)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}

func (s *Service) key(realm uint32) string {
	return fmt.Sprintf("%s:leaderboard:%d", s.namespace, realm)
}

// Top 每次先向 PostgreSQL 取当前修订号，只返回与该修订完全一致的缓存。
func (s *Service) Top(ctx context.Context, realmID uint32) ([]battle.WinEntry, error) {
	if realmID == 0 {
		return nil, errors.New("realm id must be positive")
	}
	revision, err := s.source.LeaderboardRevision(ctx, realmID)
	if err != nil {
		return nil, err
	}
	if s.cache != nil {
		if raw, getErr := s.cache.Get(ctx, s.key(realmID)).Bytes(); getErr == nil {
			var board cachedBoard
			if json.Unmarshal(raw, &board) == nil && board.Revision == revision && validEntries(board.Entries) {
				return board.Entries, nil
			}
		}
	}
	return s.refreshAt(ctx, realmID, revision)
}

func validEntries(entries []battle.WinEntry) bool {
	if entries == nil || len(entries) > 10 {
		return false
	}
	players := make(map[int64]struct{}, len(entries))
	for i, entry := range entries {
		if entry.PlayerID <= 0 || entry.Wins <= 0 {
			return false
		}
		if _, duplicate := players[entry.PlayerID]; duplicate {
			return false
		}
		players[entry.PlayerID] = struct{}{}
		if i > 0 {
			prev := entries[i-1]
			if prev.Wins < entry.Wins || (prev.Wins == entry.Wins && prev.PlayerID >= entry.PlayerID) {
				return false
			}
		}
	}
	return true
}

// Refresh 尽力用 PostgreSQL 当前快照刷新缓存；缓存错误不向结算调用方传播。
func (s *Service) Refresh(ctx context.Context, realmID uint32) {
	if s.cache == nil || realmID == 0 {
		return
	}
	revision, err := s.source.LeaderboardRevision(ctx, realmID)
	if err != nil {
		return
	}
	_, _ = s.refreshAt(ctx, realmID, revision)
}

func (s *Service) refreshAt(ctx context.Context, realm uint32, revision int64) ([]battle.WinEntry, error) {
	gotRevision, entries, err := s.source.TopWins(ctx, realm, 10)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []battle.WinEntry{}
	}
	// TopWins 在单个只读事务内返回自洽的修订号和榜单；并发新提交留待下一次查询发现。
	if s.cache != nil {
		payload, marshalErr := json.Marshal(cachedBoard{Revision: gotRevision, Entries: entries})
		if marshalErr == nil {
			// 旧的慢查询不得覆盖 Redis 中较新的修订号。
			const replaceIfNewer = `local old=redis.call('GET', KEYS[1]); if old then local ok,obj=pcall(cjson.decode,old); if ok and type(obj)=='table' then local oldRevision=tonumber(obj.revision); local newRevision=tonumber(ARGV[1]); if oldRevision and newRevision and oldRevision > newRevision then return 0 end end end; redis.call('SET',KEYS[1],ARGV[2]); return 1`
			_ = s.cache.Eval(ctx, replaceIfNewer, []string{s.key(realm)}, gotRevision, payload).Err()
		}
	}
	return entries, nil
}
