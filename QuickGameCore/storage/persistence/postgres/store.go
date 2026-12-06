// Package postgres 提供 PostgreSQL 玩家实体与幂等写回。
package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
)

// Limits 限制待确认操作和缓存序列化数据；零值使用安全默认值。
type Limits struct {
	MaxPending int // 单个玩家最多保留的未提交幂等操作数。
	MaxBytes   int // 单个玩家缓存实体 JSON 和幂等载荷的预算。
}
type document struct {
	schema entity.Schema
	raw    []byte
	found  bool
}
type opKey struct {
	command uint32
	id      string
}
type saved struct {
	op   persistence.Operation
	body []byte
}
type candidate struct {
	docs       map[string]document
	operations map[opKey]saved
}
type slot struct {
	mu               sync.Mutex
	active           int
	loaded           bool
	owner            ownership.Token
	version          int64
	current, durable map[string]document
	pending          map[opKey]saved
	uncertain        *candidate
}

// Store 在玩家串行边界下管理请求工作副本、实体版本和幂等响应。
type Store[S any] struct {
	pool     *pgxpool.Pool
	registry *entity.Registry
	newState func(persistence.Key, *entity.Session) *S
	limits   Limits
	// commitAck 仅供包内故障注入：模拟服务端提交成功但客户端未收到确认。
	commitAck func() error
	mu        sync.Mutex
	slots     map[persistence.Key]*slot
}

// New 创建 PostgreSQL 存储；不会隐式迁移或在构造阶段访问数据库。
func New[S any](pool *pgxpool.Pool, registry *entity.Registry, newState func(persistence.Key, *entity.Session) *S, limits Limits) (*Store[S], error) {
	if pool == nil || registry == nil || newState == nil {
		return nil, errors.New("pool, registry and state factory are required")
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
	return &Store[S]{pool: pool, registry: registry, newState: newState, limits: limits, slots: map[persistence.Key]*slot{}}, nil
}
func (s *Store[S]) acquire(key persistence.Key) *slot {
	s.mu.Lock()
	c := s.slots[key]
	if c == nil {
		c = &slot{current: map[string]document{}, durable: map[string]document{}, pending: map[opKey]saved{}}
		s.slots[key] = c
	}
	c.active++
	s.mu.Unlock()
	c.mu.Lock()
	return c
}
func (s *Store[S]) release(c *slot) { c.mu.Unlock(); s.mu.Lock(); c.active--; s.mu.Unlock() }
func dbKey(k persistence.Key) (int64, int64) {
	return int64(k.RealmID), k.PlayerID
}
func storageError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, persistence.ErrUnavailable) || errors.Is(err, persistence.ErrConflict) || errors.Is(err, persistence.ErrResultUnknown) {
		return err
	}
	return fmt.Errorf("%w: %w", persistence.ErrUnavailable, err)
}
func cloneDocs(src map[string]document) map[string]document {
	n := make(map[string]document, len(src))
	for k, v := range src {
		v.raw = append([]byte(nil), v.raw...)
		v.schema.Fields = append([]entity.Field(nil), v.schema.Fields...)
		n[k] = v
	}
	return n
}
func cloneOps(src map[opKey]saved) map[opKey]saved {
	n := make(map[opKey]saved, len(src))
	for k, v := range src {
		v.body = append([]byte(nil), v.body...)
		n[k] = v
	}
	return n
}

// EnsurePlayer 按需创建公共玩家主键行；调用方应只在认证绑定成功后调用。
func (s *Store[S]) EnsurePlayer(ctx context.Context, key persistence.Key) error {
	if key.RealmID == 0 || key.PlayerID == 0 {
		return errors.New("invalid player key")
	}
	realm, id := dbKey(key)
	_, err := s.pool.Exec(ctx, `INSERT INTO game_players(realm_id,player_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, realm, id)
	return storageError(ctx, err)
}
func (s *Store[S]) load(ctx context.Context, key persistence.Key, op persistence.Operation, c *slot) error {
	if c.loaded {
		if c.owner != op.Owner {
			return ownership.ErrLost
		}
		return s.resolve(ctx, key, c)
	}
	if op.Owner.Epoch != 0 {
		return ownership.ErrLost
	}
	realm, id := dbKey(key)
	var version int64
	if err := s.pool.QueryRow(ctx, `SELECT version FROM game_players WHERE realm_id=$1 AND player_id=$2`, realm, id).Scan(&version); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ownership.ErrPlayerNotFound
		}
		return storageError(ctx, err)
	}
	c.loaded = true
	c.owner = op.Owner
	c.version = version
	c.current = map[string]document{}
	c.durable = map[string]document{}
	c.pending = map[opKey]saved{}
	return nil
}

// Execute 保持现有契约：只有事务提交成功才返回业务响应。
func (s *Store[S]) Execute(ctx context.Context, key persistence.Key, op persistence.Operation, run func(*S) ([]byte, error)) ([]byte, error) {
	return s.ExecuteWithPolicy(ctx, key, op, persistence.Durable, run)
}

// ExecuteWithPolicy 在独立请求覆盖层运行 handler，只有验证和响应编码均成功才发布候选。
func (s *Store[S]) ExecuteWithPolicy(ctx context.Context, key persistence.Key, op persistence.Operation, policy persistence.Durability, run func(*S) ([]byte, error)) ([]byte, error) {
	if key.RealmID == 0 || key.PlayerID == 0 || op.Command == 0 || op.Command > math.MaxInt32 || op.MaxResponseBytes <= 0 || op.MaxResponseBytes > 16<<20 || run == nil || policy > persistence.Deferred {
		return nil, errors.New("invalid persistence operation")
	}
	if op.Owner.Epoch != 0 {
		return nil, ownership.ErrLost
	}
	if !op.ReadOnly && !persistence.ValidOperationID(op.ID) {
		return nil, errors.New("invalid operation id")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := s.acquire(key)
	defer s.release(c)
	if err := s.load(ctx, key, op, c); err != nil {
		return nil, err
	}
	if c.uncertain != nil {
		return nil, persistence.ErrResultUnknown
	}
	k := opKey{op.Command, op.ID}
	if !op.ReadOnly {
		if old, ok := c.pending[k]; ok {
			body, replayErr := replay(op, old)
			if replayErr == nil && policy == persistence.Durable && len(c.pending) > 0 {
				replayErr = s.commit(ctx, key, c, candidate{docs: cloneDocs(c.current), operations: cloneOps(c.pending)})
			}
			return body, replayErr
		}
		var digest, body []byte
		err := s.pool.QueryRow(ctx, `SELECT request_digest,response FROM game_operations WHERE realm_id=$1 AND player_id=$2 AND command=$3 AND operation_id=$4`, int64(key.RealmID), key.PlayerID, int32(op.Command), op.ID).Scan(&digest, &body)
		if err == nil {
			replayed, replayErr := replayBytes(op, digest, body)
			if replayErr == nil && policy == persistence.Durable && len(c.pending) > 0 {
				replayErr = s.commit(ctx, key, c, candidate{docs: cloneDocs(c.current), operations: cloneOps(c.pending)})
			}
			return replayed, replayErr
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, storageError(ctx, err)
		}
	}
	next := cloneDocs(c.current)
	backend := &entityBackend{pool: s.pool, key: key, slot: c, docs: next}
	session := entity.NewSession(ctx, s.registry, backend, op.ReadOnly)
	defer session.Close()
	state := s.newState(key, session)
	if state == nil {
		return nil, errors.New("state factory returned nil")
	}
	body, err := run(state)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if len(body) > op.MaxResponseBytes {
		return nil, persistence.ErrResponseTooLarge
	}
	if err = session.Flush(); err != nil {
		return nil, err
	}
	if op.ReadOnly {
		return append([]byte(nil), body...), nil
	}
	ops := cloneOps(c.pending)
	ops[k] = saved{op: op, body: append([]byte(nil), body...)}
	if len(ops) > s.limits.MaxPending || docsBytes(next)+opsBytes(ops) > s.limits.MaxBytes {
		return nil, persistence.ErrCapacity
	}
	if policy == persistence.Deferred {
		c.current = next
		c.pending = ops
		return append([]byte(nil), body...), nil
	}
	if err = s.commit(ctx, key, c, candidate{docs: next, operations: ops}); err != nil {
		return nil, err
	}
	return append([]byte(nil), body...), nil
}
func replay(op persistence.Operation, r saved) ([]byte, error) {
	return replayBytes(op, r.op.Digest[:], r.body)
}
func replayBytes(op persistence.Operation, digest, body []byte) ([]byte, error) {
	if !bytes.Equal(op.Digest[:], digest) {
		return nil, persistence.ErrConflict
	}
	if len(body) > op.MaxResponseBytes {
		return nil, persistence.ErrResponseTooLarge
	}
	return append([]byte(nil), body...), nil
}
func docsBytes(d map[string]document) int {
	n := 0
	for k, v := range d {
		n += len(k) + len(v.raw) + 128
	}
	return n
}
func opsBytes(o map[opKey]saved) int {
	n := 0
	for k, v := range o {
		n += len(k.id) + len(v.body) + len(v.op.ConfigVersion) + 128
	}
	return n
}

// Flush 提交一个玩家的全部延迟实体变化与操作响应。
func (s *Store[S]) Flush(ctx context.Context, key persistence.Key, token ownership.Token) error {
	c := s.acquire(key)
	defer s.release(c)
	if !c.loaded {
		return nil
	}
	if token != c.owner || token.Epoch != 0 {
		return ownership.ErrLost
	}
	if c.uncertain != nil {
		if err := s.resolve(ctx, key, c); err != nil {
			return err
		}
	}
	if len(c.pending) == 0 {
		return nil
	}
	return s.commit(ctx, key, c, candidate{docs: cloneDocs(c.current), operations: cloneOps(c.pending)})
}

// Evict 仅删除干净槽；索引锁、槽锁和引用计数共同阻止并发重建造成写入丢失。
func (s *Store[S]) Evict(key persistence.Key, token ownership.Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.slots[key]
	if c == nil {
		return nil
	}
	if c.active > 0 {
		return errors.New("cannot evict active player cache")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active > 0 {
		return errors.New("cannot evict active player cache")
	}
	if c.loaded && c.owner != token {
		return ownership.ErrLost
	}
	if c.uncertain != nil || len(c.pending) > 0 || !sameDocs(c.current, c.durable) {
		return errors.New("cannot evict dirty or uncertain player cache")
	}
	delete(s.slots, key)
	return nil
}
func sameDocs(a, b map[string]document) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		w, ok := b[k]
		if !ok || v.found != w.found || !bytes.Equal(v.raw, w.raw) {
			return false
		}
	}
	return true
}

type entityBackend struct {
	pool *pgxpool.Pool
	key  persistence.Key
	slot *slot
	docs map[string]document
}

func (b *entityBackend) Load(ctx context.Context, schema entity.Schema) ([]byte, bool, error) {
	if err := schema.Validate(); err != nil {
		return nil, false, err
	}
	if d, ok := b.docs[schema.Table]; ok {
		return append([]byte(nil), d.raw...), d.found, nil
	}
	if d, ok := b.slot.durable[schema.Table]; ok {
		b.docs[schema.Table] = d
		return append([]byte(nil), d.raw...), d.found, nil
	}
	realm, id := dbKey(b.key)
	var raw []byte
	err := b.pool.QueryRow(ctx, schema.SelectSQL(), realm, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		b.docs[schema.Table] = document{schema: schema}
		return nil, false, nil
	}
	if err != nil {
		return nil, false, storageError(ctx, err)
	}
	d := document{schema: schema, raw: append([]byte(nil), raw...), found: true}
	b.docs[schema.Table] = d
	return append([]byte(nil), raw...), true, nil
}
func (b *entityBackend) Save(_ context.Context, schema entity.Schema, raw []byte) error {
	if err := schema.Validate(); err != nil {
		return err
	}
	b.docs[schema.Table] = document{schema: schema, raw: append([]byte(nil), raw...), found: true}
	return nil
}

func (s *Store[S]) commit(ctx context.Context, key persistence.Key, c *slot, next candidate) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return storageError(ctx, err)
	}
	defer tx.Rollback(ctx)
	realm, id := dbKey(key)
	var version int64
	if err = tx.QueryRow(ctx, `SELECT version FROM game_players WHERE realm_id=$1 AND player_id=$2 FOR UPDATE`, realm, id).Scan(&version); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ownership.ErrPlayerNotFound
		}
		return storageError(ctx, err)
	}
	if version != c.version {
		return fmt.Errorf("%w: player version changed", persistence.ErrUnavailable)
	}
	if version == math.MaxInt64 {
		return errors.New("player version exhausted")
	}
	for _, d := range next.docs {
		if !d.found {
			continue
		}
		if _, err = tx.Exec(ctx, d.schema.UpsertSQL(), realm, id, d.raw); err != nil {
			return storageError(ctx, err)
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE game_players SET version=version+1 WHERE realm_id=$1 AND player_id=$2`, realm, id); err != nil {
		return storageError(ctx, err)
	}
	for _, v := range next.operations {
		// pgx 将 nil []byte 编码为 SQL NULL；协议合法的空响应需要写成 empty bytea。
		response := v.body
		if response == nil {
			response = []byte{}
		}
		if _, err = tx.Exec(ctx, `INSERT INTO game_operations(realm_id,player_id,command,operation_id,request_digest,response,config_version) VALUES($1,$2,$3,$4,$5,$6,$7)`, realm, id, int32(v.op.Command), v.op.ID, v.op.Digest[:], response, v.op.ConfigVersion); err != nil {
			return storageError(ctx, err)
		}
	}
	if err = tx.Commit(ctx); err != nil {
		if errors.Is(err, pgx.ErrTxCommitRollback) {
			return persistence.ErrUnavailable
		}
		c.uncertain = &next
		return persistence.ErrResultUnknown
	}
	if s.commitAck != nil {
		if err = s.commitAck(); err != nil {
			c.uncertain = &next
			return persistence.ErrResultUnknown
		}
	}
	c.version++
	c.current = cloneDocs(next.docs)
	c.durable = cloneDocs(next.docs)
	c.pending = map[opKey]saved{}
	c.uncertain = nil
	return nil
}
func (s *Store[S]) resolve(ctx context.Context, key persistence.Key, c *slot) error {
	if c.uncertain == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cand := c.uncertain
	var version int64
	realm, id := dbKey(key)
	err := s.pool.QueryRow(ctx, `SELECT version FROM game_players WHERE realm_id=$1 AND player_id=$2`, realm, id).Scan(&version)
	if err != nil {
		return persistence.ErrResultUnknown
	}
	if version == c.version+1 {
		for k, v := range cand.operations {
			var digest, body []byte
			e := s.pool.QueryRow(ctx, `SELECT request_digest,response FROM game_operations WHERE realm_id=$1 AND player_id=$2 AND command=$3 AND operation_id=$4`, realm, id, int32(k.command), k.id).Scan(&digest, &body)
			if e != nil || !bytes.Equal(digest, v.op.Digest[:]) || !bytes.Equal(body, v.body) {
				return persistence.ErrResultUnknown
			}
		}
		c.version = version
		c.current = cloneDocs(cand.docs)
		c.durable = cloneDocs(cand.docs)
		c.pending = map[opKey]saved{}
		c.uncertain = nil
		return nil
	}
	if version == c.version {
		return s.commit(ctx, key, c, *cand)
	}
	return persistence.ErrResultUnknown
}
