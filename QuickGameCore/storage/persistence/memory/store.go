// Package memory 提供不依赖数据库的开发期玩家存储。
package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
)

// Limits 限制内存存储的待写操作数和 JSON 缓存预算；零值采用默认值。
type Limits struct {
	MaxPending int // 单个玩家最多保留的未持久化幂等操作数。
	MaxBytes   int // 单个玩家缓存 JSON 与幂等载荷的预算。
}

// Store 按玩家隔离请求工作副本；本实现所有持久数据仅存活于进程生命周期。
type Store[S any] struct {
	registry *entity.Registry
	newState func(persistence.Key, *entity.Session) *S
	limits   Limits
	mu       sync.Mutex
	slots    map[persistence.Key]*slot
	// records 是内存后端的权威数据，缓存槽驱逐时不会删除持久实体或操作结果。
	records map[persistence.Key]*record
}
type doc struct {
	schema entity.Schema
	raw    []byte
	found  bool
}
type opKey struct {
	command uint32
	id      string
}
type result struct {
	digest [32]byte
	body   []byte
	config string
}
type record struct {
	exists  bool
	bound   bool
	docs    map[string]doc
	results map[opKey]result
}
type slot struct {
	mu               sync.Mutex
	active           int // 在索引锁下计数，Evict 据此拒绝删除有排队调用的槽。
	backing          *record
	exists           bool
	owner            ownership.Token
	ownerSet         bool // 零 token 本身合法，需用标志区分尚未绑定。
	bound            bool
	current, durable map[string]doc
	pending          map[opKey]result
	results          map[opKey]result
}

// New 创建内存写回存储；构造不会连接或访问任何数据库。
func New[S any](registry *entity.Registry, newState func(persistence.Key, *entity.Session) *S, limits Limits) (*Store[S], error) {
	if registry == nil || newState == nil {
		return nil, errors.New("registry and state factory are required")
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
	return &Store[S]{registry: registry, newState: newState, limits: limits, slots: map[persistence.Key]*slot{}, records: map[persistence.Key]*record{}}, nil
}

func (s *Store[S]) get(key persistence.Key) *slot {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.slots[key]
	r := s.records[key]
	if r == nil {
		r = &record{docs: map[string]doc{}, results: map[opKey]result{}}
		s.records[key] = r
	}
	if c == nil {
		c = &slot{backing: r, exists: r.exists, bound: r.bound, current: copyDocs(r.docs), durable: copyDocs(r.docs), pending: map[opKey]result{}, results: cloneResults(r.results)}
		s.slots[key] = c
	}
	c.active++
	c.mu.Lock()
	return c
}
func (s *Store[S]) release(c *slot) { c.mu.Unlock(); s.mu.Lock(); c.active--; s.mu.Unlock() }
func copyDocs(src map[string]doc) map[string]doc {
	dst := make(map[string]doc, len(src))
	for k, v := range src {
		v.raw = append([]byte(nil), v.raw...)
		dst[k] = v
	}
	return dst
}
func cloneResults(src map[opKey]result) map[opKey]result {
	dst := make(map[opKey]result, len(src))
	for k, v := range src {
		v.body = append([]byte(nil), v.body...)
		dst[k] = v
	}
	return dst
}
func persist(c *slot, r *record) {
	r.exists = c.exists
	r.bound = c.bound
	r.docs = copyDocs(c.durable)
	r.results = cloneResults(c.results)
}

// EnsurePlayer 建立内存中的已绑定玩家记录，模拟首次成功认证后的按需建档。
func (s *Store[S]) EnsurePlayer(ctx context.Context, key persistence.Key) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if key.RealmID == 0 || key.PlayerID == 0 {
		return errors.New("invalid player key")
	}
	c := s.get(key)
	defer s.release(c)
	if !c.exists {
		c.exists = true
		c.bound = true
		c.backing.exists = true
		c.backing.bound = true
	}
	return nil
}

// Execute 保持旧接口的同步持久化语义。
func (s *Store[S]) Execute(ctx context.Context, key persistence.Key, op persistence.Operation, run func(*S) ([]byte, error)) ([]byte, error) {
	return s.ExecuteWithPolicy(ctx, key, op, persistence.Durable, run)
}

// ExecuteWithPolicy 在请求私有实体工作单元中执行；成功编码并通过容量检查后才发布。
func (s *Store[S]) ExecuteWithPolicy(ctx context.Context, key persistence.Key, op persistence.Operation, policy persistence.Durability, run func(*S) ([]byte, error)) ([]byte, error) {
	if key.RealmID == 0 || key.PlayerID == 0 || op.Command == 0 || op.MaxResponseBytes <= 0 || run == nil || policy > persistence.Deferred {
		return nil, errors.New("invalid persistence operation")
	}
	if !op.ReadOnly && !persistence.ValidOperationID(op.ID) {
		return nil, errors.New("invalid operation id")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := s.get(key)
	defer s.release(c)
	if !c.exists || !c.bound {
		return nil, ownership.ErrPlayerNotFound
	}
	if op.Owner.Epoch != 0 {
		return nil, ownership.ErrLost
	}
	if !c.ownerSet {
		c.owner = op.Owner
		c.ownerSet = true
	} else if c.owner != op.Owner {
		return nil, ownership.ErrLost
	}
	k := opKey{op.Command, op.ID}
	if !op.ReadOnly {
		if old, ok := c.pending[k]; ok {
			body, replayErr := replay(op, old)
			if replayErr == nil && policy == persistence.Durable && len(c.pending) > 0 {
				c.current = copyDocs(c.current)
				c.durable = copyDocs(c.current)
				c.results = merge(c.results, c.pending)
				persist(c, c.backing)
				c.pending = map[opKey]result{}
			}
			return body, replayErr
		}
		if old, ok := c.results[k]; ok {
			body, replayErr := replay(op, old)
			if replayErr == nil && policy == persistence.Durable && len(c.pending) > 0 {
				c.durable = copyDocs(c.current)
				c.results = merge(c.results, c.pending)
				persist(c, c.backing)
				c.pending = map[opKey]result{}
			}
			return body, replayErr
		}
	}
	next := copyDocs(c.current)
	backend := &sessionBackend{docs: next}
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
	res := result{digest: op.Digest, body: append([]byte(nil), body...), config: op.ConfigVersion}
	pending := make(map[opKey]result, len(c.pending)+1)
	for k, v := range c.pending {
		pending[k] = v
	}
	pending[k] = res
	allResults := merge(c.results, pending)
	if len(pending) > s.limits.MaxPending || docBytes(next)+operationBytes(allResults) > s.limits.MaxBytes {
		return nil, persistence.ErrCapacity
	}
	if policy == persistence.Durable {
		c.current = copyDocs(next)
		c.durable = copyDocs(next)
		c.results = allResults
		c.pending = map[opKey]result{}
		persist(c, c.backing)
	} else {
		c.current = next
		c.pending = pending
	}
	return append([]byte(nil), body...), nil
}
func replay(op persistence.Operation, r result) ([]byte, error) {
	if !bytes.Equal(op.Digest[:], r.digest[:]) {
		return nil, persistence.ErrConflict
	}
	if len(r.body) > op.MaxResponseBytes {
		return nil, persistence.ErrResponseTooLarge
	}
	return append([]byte(nil), r.body...), nil
}
func merge(a, b map[opKey]result) map[opKey]result {
	n := make(map[opKey]result, len(a)+len(b))
	for k, v := range a {
		n[k] = v
	}
	for k, v := range b {
		n[k] = v
	}
	return n
}
func docBytes(d map[string]doc) int {
	n := 0
	for k, v := range d {
		n += len(k) + len(v.raw) + 64
	}
	return n
}
func operationBytes(o map[opKey]result) int {
	n := 0
	for k, v := range o {
		n += len(k.id) + len(v.body) + len(v.config) + 64
	}
	return n
}

// Flush 将一个玩家的延迟实体与幂等结果作为同一内存提交发布。
func (s *Store[S]) Flush(ctx context.Context, key persistence.Key, token ownership.Token) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c := s.get(key)
	defer s.release(c)
	if !c.exists {
		return nil
	}
	if !c.bound {
		return ownership.ErrLost
	}
	if token.Epoch != 0 || c.ownerSet && token != c.owner {
		return ownership.ErrLost
	}
	if len(c.pending) > 0 {
		c.durable = copyDocs(c.current)
		c.results = merge(c.results, c.pending)
		c.pending = map[opKey]result{}
		persist(c, c.backing)
	}
	return nil
}

// Evict 只允许删除干净缓存，且持有索引锁防止并发调用复用旧槽而丢失写入。
func (s *Store[S]) Evict(key persistence.Key, token ownership.Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.slots[key]
	if c == nil {
		return nil
	}
	if c.active > 0 {
		return fmt.Errorf("cannot evict active player cache")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active > 0 {
		return fmt.Errorf("cannot evict active player cache")
	}
	if c.bound && c.ownerSet && token != c.owner {
		return ownership.ErrLost
	}
	if len(c.pending) > 0 || !equalDocs(c.current, c.durable) {
		return errors.New("cannot evict dirty player cache")
	}
	delete(s.slots, key)
	return nil
}
func equalDocs(a, b map[string]doc) bool {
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

type sessionBackend struct{ docs map[string]doc }

func (b *sessionBackend) Load(_ context.Context, schema entity.Schema) ([]byte, bool, error) {
	if err := schema.Validate(); err != nil {
		return nil, false, err
	}
	d, ok := b.docs[schema.Table]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), d.raw...), d.found, nil
}
func (b *sessionBackend) Save(_ context.Context, schema entity.Schema, raw []byte) error {
	if err := schema.Validate(); err != nil {
		return err
	}
	b.docs[schema.Table] = doc{schema: schema, raw: append([]byte(nil), raw...), found: true}
	return nil
}
