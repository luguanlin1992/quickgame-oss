package postgres

import (
	"context"
	"errors"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/storage/postgres/dbgen"
	"github.com/jackc/pgx/v5"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"log/slog"
	"strconv"
	"sync"
)

// CacheLimits 限制每玩家未保存操作数和序列化缓存预算；零值采用默认值。
// MaxBytes 统计资产、实体、幂等载荷及候选快照，不是 Go 堆分配的精确上限。
type CacheLimits struct{ MaxPending, MaxBytes int }

// Writeback 是显式启用的玩家缓存存储；旧 Store 保持原同步数据库语义。
// 每个玩家的互斥锁保护直接调用者；业务调度仍必须使用玩家 actor 串行边界。
type Writeback struct {
	store  *Store
	limits CacheLimits
	mu     sync.Mutex // 仅保护缓存索引，不能在持锁期间执行数据库 I/O。
	caches map[persistence.Key]*playerCache
}
type document struct {
	schema entity.Schema
	raw    []byte
	found  bool
}
type snapshot struct {
	coins int64
	items map[int64]int64
	docs  map[string]document
}
type operationKey struct {
	command uint32
	id      string
}
type savedOperation struct {
	op   persistence.Operation
	body []byte
}
type pendingCommit struct {
	next       snapshot
	operations map[operationKey]savedOperation
}
type playerCache struct {
	mu                sync.Mutex // 覆盖加载、执行、保存和未知提交确认，禁止调用者重入同一玩家。
	owner             ownership.Token
	loaded            bool
	version           int64                           // 最后确认的数据库业务版本，归属续租不修改它。
	current, baseline snapshot                        // 内容发布后不可原地修改；请求与候选使用独立副本。
	operations        map[operationKey]savedOperation // 仅尚未确认持久化的成功结果。
	pending           *pendingCommit                  // 提交结果未知时保留候选，确认前禁止继续业务。
}

// NewWriteback 创建有界延迟保存存储；构造不访问数据库。
func NewWriteback(db Database, logger *slog.Logger, limits CacheLimits) (*Writeback, error) {
	if db == nil {
		return nil, errors.New("database is required")
	}
	if limits.MaxPending == 0 {
		limits.MaxPending = 1024
	}
	if limits.MaxBytes == 0 {
		limits.MaxBytes = 8 << 20
	}
	if limits.MaxPending < 1 || limits.MaxBytes < 1 {
		return nil, errors.New("cache limits must be positive")
	}
	s := NewWithLogger(db, logger)
	if s.registrationErr != nil {
		return nil, s.registrationErr
	}
	return &Writeback{store: s, limits: limits, caches: make(map[persistence.Key]*playerCache)}, nil
}
func (s *Writeback) slot(key persistence.Key) *playerCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.caches[key]
	if c == nil {
		c = &playerCache{}
		s.caches[key] = c
	}
	return c
}
func cloneSnapshot(v snapshot) snapshot {
	n := snapshot{coins: v.coins, items: make(map[int64]int64, len(v.items)), docs: make(map[string]document, len(v.docs))}
	for k, v := range v.items {
		n.items[k] = v
	}
	for k, v := range v.docs {
		n.docs[k] = v
	}
	return n
}
func cloneOperations(v map[operationKey]savedOperation) map[operationKey]savedOperation {
	n := make(map[operationKey]savedOperation, len(v)+1)
	for k, v := range v {
		n[k] = v
	}
	return n
}
func snapshotBytes(v snapshot) int {
	n := 64 + len(v.items)*32
	for k, d := range v.docs {
		n += len(k) + len(d.raw) + 128
	}
	return n
}
func operationBytes(v map[operationKey]savedOperation) int {
	n := 0
	for k, o := range v {
		n += len(k.id) + len(o.body) + len(o.op.ConfigVersion) + 256
	}
	return n
}
func (s *Writeback) fits(c *playerCache, next snapshot, ops map[operationKey]savedOperation) bool {
	return len(ops) <= s.limits.MaxPending && snapshotBytes(c.baseline)+snapshotBytes(c.current)+snapshotBytes(next)+operationBytes(c.operations)+operationBytes(ops) <= s.limits.MaxBytes
}
func dbKey(key persistence.Key) (int64, string) {
	return int64(key.RealmID), strconv.FormatInt(key.PlayerID, 10)
}

func (s *Writeback) load(ctx context.Context, key persistence.Key, token ownership.Token, c *playerCache) error {
	if c.loaded && c.owner == token {
		return s.resolvePending(ctx, key, c)
	}
	// 归属代次只能前进；旧调用不得替换更新代次的本地缓存。
	if c.loaded && token.Epoch <= c.owner.Epoch {
		return ownership.ErrLost
	}
	realm, id := dbKey(key)
	if err := dbgen.New(s.store.db).EnsurePlayer(ctx, dbgen.EnsurePlayerParams{RealmID: realm, PlayerID: id}); err != nil {
		return err
	}
	tx, err := s.store.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer rollback(tx)
	row, err := dbgen.New(tx).LockPlayer(ctx, dbgen.LockPlayerParams{RealmID: realm, PlayerID: id})
	if err != nil {
		return err
	}
	if err = checkOwner(ctx, tx, realm, id, token); err != nil {
		return err
	}
	items, err := dbgen.New(tx).GetItems(ctx, dbgen.GetItemsParams{RealmID: realm, PlayerID: id})
	if err != nil {
		return err
	}
	snap := snapshot{coins: row.Coins, items: map[int64]int64{}, docs: map[string]document{}}
	for _, item := range items {
		snap.items[item.ItemID] = item.Quantity
	}
	if snapshotBytes(snap)*3 > s.limits.MaxBytes {
		return persistence.ErrCapacity
	}
	c.owner = token
	c.loaded = true
	c.version = row.Version
	c.current = snap
	c.baseline = cloneSnapshot(snap)
	c.operations = map[operationKey]savedOperation{}
	c.pending = nil
	return nil
}

// cacheBackend 只写请求私有副本；原始 JSON 作为不可变值缓存，Session 不接触缓存指针。
type cacheBackend struct {
	store *Writeback
	key   persistence.Key
	cache *playerCache
	next  *snapshot
}

func (b *cacheBackend) Load(ctx context.Context, schema entity.Schema) ([]byte, bool, error) {
	if err := schema.Validate(); err != nil {
		return nil, false, err
	}
	if d, ok := b.next.docs[schema.Table]; ok {
		return append([]byte(nil), d.raw...), d.found, nil
	}
	if d, ok := b.cache.baseline.docs[schema.Table]; ok {
		b.next.docs[schema.Table] = d
		return append([]byte(nil), d.raw...), d.found, nil
	}
	realm, id := dbKey(b.key)
	tx, err := b.store.store.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, false, err
	}
	defer rollback(tx)
	if err = b.store.checkVersion(ctx, tx, b.key, b.cache); err != nil {
		return nil, false, err
	}
	raw, found, err := (entityBackend{tx: tx, realm: realm, player: id}).Load(ctx, schema)
	if err != nil {
		return nil, false, err
	}
	d := document{schema: schema, raw: append([]byte(nil), raw...), found: found}
	// 原始数据库值可作为基线缓存；业务工作副本尚未发布。
	b.next.docs[schema.Table] = d
	if snapshotBytes(*b.next)*3+operationBytes(b.cache.operations) > b.store.limits.MaxBytes {
		return nil, false, persistence.ErrCapacity
	}
	b.cache.baseline.docs[schema.Table] = d
	return raw, found, nil
}
func (b *cacheBackend) Save(_ context.Context, schema entity.Schema, raw []byte) error {
	if err := schema.Validate(); err != nil {
		return err
	}
	b.next.docs[schema.Table] = document{schema: schema, raw: append([]byte(nil), raw...), found: true}
	return nil
}

// Execute 保持 Store 契约，与延迟操作共享同一最新内存状态。
func (s *Writeback) Execute(ctx context.Context, key persistence.Key, op persistence.Operation, run func(*state.Player) ([]byte, error)) ([]byte, error) {
	return s.ExecuteWithPolicy(ctx, key, op, persistence.Durable, run)
}

// Evict 仅在玩家已停止执行且没有待保存或待确认数据时释放缓存。
// 调用者须保证无同 key 的并发重新创建；旧 token 不影响新缓存。
func (s *Writeback) Evict(key persistence.Key, token ownership.Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.caches[key]
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded && c.owner != token {
		return ownership.ErrLost
	}
	if c.pending != nil || len(c.operations) > 0 {
		return errors.New("cannot evict dirty player cache")
	}
	delete(s.caches, key)
	return nil
}
