package postgres

import (
	"bytes"
	"context"
	"errors"
	"example.local/demo/internal/game/model"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/storage/postgres/dbgen"
	"github.com/jackc/pgx/v5"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"math"
	"sort"
)

// ExecuteWithPolicy 在工作副本中执行业务；Deferred 只发布内存，Durable 同时保存此前脏状态。
// 返回的字节与缓存分离；handler 不得保留工作状态用于异步副作用。
func (s *Writeback) ExecuteWithPolicy(ctx context.Context, key persistence.Key, op persistence.Operation, policy persistence.Durability, run func(*state.Player) ([]byte, error)) ([]byte, error) {
	if key.RealmID == 0 || key.PlayerID <= 0 || op.Command == 0 || op.Command > math.MaxInt32 || op.MaxResponseBytes <= 0 || op.MaxResponseBytes > 16<<20 || run == nil || policy > persistence.Deferred {
		return nil, errors.New("invalid persistence operation")
	}
	if !op.ReadOnly && !persistence.ValidOperationID(op.ID) {
		return nil, errors.New("invalid operation id")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c := s.slot(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := s.load(ctx, key, op.Owner, c); err != nil {
		return nil, err
	}
	k := operationKey{op.Command, op.ID}
	if !op.ReadOnly {
		if previous, ok := c.operations[k]; ok {
			body, err := replay(op, previous.op.Digest[:], previous.body)
			if err != nil {
				return nil, err
			}
			if policy == persistence.Durable {
				if err = s.flushCache(ctx, key, c); err != nil {
					return nil, err
				}
			}
			return body, nil
		}
		realm, id := dbKey(key)
		previous, err := dbgen.New(s.store.db).GetOperation(ctx, dbgen.GetOperationParams{RealmID: realm, PlayerID: id, Command: int32(op.Command), OperationID: op.ID})
		if err == nil {
			return replay(op, previous.RequestDigest, previous.Response)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if len(c.operations) >= s.limits.MaxPending {
			if err = s.flushCache(ctx, key, c); err != nil {
				return nil, err
			}
		}
	}
	next := cloneSnapshot(c.current)
	assets, err := model.NewAssetsWithLogger(next.coins, next.items, s.store.log)
	if err != nil {
		return nil, err
	}
	backend := &cacheBackend{store: s, key: key, cache: c, next: &next}
	entities := entity.NewSession(ctx, s.store.registry, backend, op.ReadOnly)
	defer entities.Close()
	working := &state.Player{Assets: assets, Entities: entities, Logger: s.store.log}
	body, err := run(working)
	if err != nil {
		return nil, err
	}
	if working.Assets != assets || working.Entities != entities {
		return nil, errors.New("handler replaced working state")
	}
	if len(body) > op.MaxResponseBytes {
		return nil, persistence.ErrResponseTooLarge
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = entities.Flush(); err != nil {
		return nil, err
	}
	if op.ReadOnly {
		// 缓存仅保存后端加载的原始字节；只读 handler 对实体指针的修改不会进入 next。
		c.current.docs = next.docs
		return append([]byte(nil), body...), nil
	}
	next.coins = assets.Balance()
	next.items = assets.Items()
	ops := cloneOperations(c.operations)
	ops[k] = savedOperation{op: op, body: append([]byte{}, body...)}
	if !s.fits(c, next, ops) {
		if err = s.flushCache(ctx, key, c); err != nil {
			return nil, err
		}
		ops = map[operationKey]savedOperation{k: ops[k]}
		if !s.fits(c, next, ops) {
			return nil, persistence.ErrCapacity
		}
	}
	if policy == persistence.Durable {
		if err = s.commit(ctx, key, c, next, ops); err != nil {
			return nil, err
		}
	} else {
		c.current = next
		c.operations = ops
	}
	return append([]byte(nil), body...), nil
}
func replay(op persistence.Operation, digest, body []byte) ([]byte, error) {
	if !bytes.Equal(digest, op.Digest[:]) {
		return nil, persistence.ErrConflict
	}
	if len(body) > op.MaxResponseBytes {
		return nil, persistence.ErrResponseTooLarge
	}
	return append([]byte(nil), body...), nil
}
func (s *Writeback) checkVersion(ctx context.Context, tx pgx.Tx, key persistence.Key, c *playerCache) error {
	realm, id := dbKey(key)
	row, err := dbgen.New(tx).LockPlayer(ctx, dbgen.LockPlayerParams{RealmID: realm, PlayerID: id})
	if err != nil {
		return err
	}
	if err = checkOwner(ctx, tx, realm, id, c.owner); err != nil {
		return err
	}
	if row.Version != c.version {
		return errors.New("persistent player version changed outside cache")
	}
	return nil
}

// Flush 不创建缺失缓存，不刷新旧 epoch；成功前保持脏状态和幂等结果。
func (s *Writeback) Flush(ctx context.Context, key persistence.Key, token ownership.Token) error {
	s.mu.Lock()
	c := s.caches[key]
	s.mu.Unlock()
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loaded {
		return nil
	}
	if c.owner != token {
		return ownership.ErrLost
	}
	err := s.flushCache(ctx, key, c)
	if errors.Is(err, ownership.ErrLost) {
		// 失去归属后永远不能提交旧状态；允许生命周期释放失效缓存。
		c.loaded = false
		c.pending = nil
		c.operations = nil
		c.current = snapshot{}
		c.baseline = snapshot{}
	}
	return err
}
func (s *Writeback) flushCache(ctx context.Context, key persistence.Key, c *playerCache) error {
	if err := s.resolvePending(ctx, key, c); err != nil {
		return err
	}
	if len(c.operations) == 0 {
		return nil
	}
	return s.commit(ctx, key, c, c.current, c.operations)
}
func (s *Writeback) commit(ctx context.Context, key persistence.Key, c *playerCache, next snapshot, ops map[operationKey]savedOperation) error {
	tx, err := s.store.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer rollback(tx)
	if _, err = tx.Exec(ctx, "SET LOCAL synchronous_commit = on"); err != nil {
		return err
	}
	if err = s.checkVersion(ctx, tx, key, c); err != nil {
		return err
	}
	if c.version == math.MaxInt64 {
		return errors.New("player version exhausted")
	}
	realm, id := dbKey(key)
	q := dbgen.New(tx)
	// 每个保存批次推进版本；即使业务状态没变，幂等结果仍需要可靠保存。
	if err = q.SavePlayer(ctx, dbgen.SavePlayerParams{RealmID: realm, PlayerID: id, Coins: next.coins}); err != nil {
		return err
	}
	for item, quantity := range next.items {
		if c.baseline.items[item] == quantity {
			continue
		}
		if err = q.UpsertItem(ctx, dbgen.UpsertItemParams{RealmID: realm, PlayerID: id, ItemID: item, Quantity: quantity}); err != nil {
			return err
		}
	}
	for item := range c.baseline.items {
		if _, ok := next.items[item]; !ok {
			if err = q.DeleteItem(ctx, dbgen.DeleteItemParams{RealmID: realm, PlayerID: id, ItemID: item}); err != nil {
				return err
			}
		}
	}
	tables := make([]string, 0, len(next.docs))
	for table := range next.docs {
		tables = append(tables, table)
	}
	sort.Strings(tables)
	for _, table := range tables {
		d := next.docs[table]
		old := c.baseline.docs[table]
		if !d.found || old.found && bytes.Equal(d.raw, old.raw) {
			continue
		}
		if err = (entityBackend{tx: tx, realm: realm, player: id}).Save(ctx, d.schema, d.raw); err != nil {
			return err
		}
	}
	for _, o := range ops {
		if err = q.SaveOperation(ctx, dbgen.SaveOperationParams{RealmID: realm, PlayerID: id, Command: int32(o.op.Command), OperationID: o.op.ID, RequestDigest: o.op.Digest[:], Response: o.body, ConfigVersion: o.op.ConfigVersion}); err != nil {
			return err
		}
	}
	if err = checkOwner(ctx, tx, realm, id, c.owner); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		err = commitError(err)
		if errors.Is(err, persistence.ErrResultUnknown) {
			c.pending = &pendingCommit{next: next, operations: ops}
		}
		return err
	}
	s.confirm(c, next)
	return nil
}
func (s *Writeback) confirm(c *playerCache, next snapshot) {
	c.current = next
	c.baseline = cloneSnapshot(next)
	c.version++
	c.operations = map[operationKey]savedOperation{}
	c.pending = nil
}
func (s *Writeback) resolvePending(ctx context.Context, key persistence.Key, c *playerCache) error {
	if c.pending == nil {
		return nil
	}
	tx, err := s.store.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer rollback(tx)
	realm, id := dbKey(key)
	q := dbgen.New(tx)
	row, err := q.LockPlayer(ctx, dbgen.LockPlayerParams{RealmID: realm, PlayerID: id})
	if err != nil {
		return err
	}
	if err = checkOwner(ctx, tx, realm, id, c.owner); err != nil {
		return err
	}
	found := 0
	for _, o := range c.pending.operations {
		previous, e := q.GetOperation(ctx, dbgen.GetOperationParams{RealmID: realm, PlayerID: id, Command: int32(o.op.Command), OperationID: o.op.ID})
		if errors.Is(e, pgx.ErrNoRows) {
			continue
		}
		if e != nil {
			return e
		}
		if !bytes.Equal(previous.RequestDigest, o.op.Digest[:]) || !bytes.Equal(previous.Response, o.body) {
			return persistence.ErrConflict
		}
		found++
	}
	if found == len(c.pending.operations) && row.Version == c.version+1 {
		s.confirm(c, c.pending.next)
		return nil
	}
	if found == 0 && row.Version == c.version {
		c.pending = nil
		return nil
	}
	return persistence.ErrResultUnknown
}
