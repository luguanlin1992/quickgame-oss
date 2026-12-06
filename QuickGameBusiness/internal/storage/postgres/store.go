// Package postgres 是持久化契约的 PostgreSQL 实现，数据库是资产的唯一权威来源。
package postgres

import (
	"bytes"
	"context"
	"errors"
	"example.local/demo/internal/game/model"
	"example.local/demo/internal/game/state"
	"example.local/demo/internal/storage/postgres/dbgen"
	"example.local/demo/models"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"log/slog"
	"math"
	"strconv"
	"time"
)

// Database 是 PostgreSQL store 所需的查询和事务能力集合。
type Database interface {
	dbgen.DBTX
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

// Store 在 PostgreSQL 事务中保存权威玩家资产、组件和幂等结果。
type Store struct {
	registry        *entity.Registry // 不可替换的实体类型注册表，工作副本在 Session 中。
	registrationErr error            // 注册失败时拒绝执行事务，不能漏存未注册模型。
	db              Database
	log             *slog.Logger // 资产操作日志器；nil 在构造时替换为默认日志器。
}

// New 创建 PostgreSQL store，并使用默认结构化日志器。
func New(db Database) *Store { return NewWithLogger(db, slog.Default()) }

// NewWithLogger 创建使用指定日志器的 PostgreSQL store；nil 使用默认日志器。
func NewWithLogger(db Database, logger *slog.Logger) *Store {
	if logger == nil {
		logger = slog.Default()
	}
	registry := new(entity.Registry)
	err := models.RegisterEntities(registry)
	return &Store{db: db, log: logger, registry: registry, registrationErr: err}
}

// Open 创建并连通 PostgreSQL 连接池，同时设置连接、语句和行锁超时。
func Open(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	return OpenWithMaxConns(ctx, dsn, 16)
}

// OpenWithMaxConns 创建具有显式连接上限的连接池。
func OpenWithMaxConns(ctx context.Context, dsn string, maxConns int32) (*pgxpool.Pool, error) {
	if maxConns <= 0 {
		return nil, errors.New("database connection limit must be positive")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid database connection configuration")
	}
	cfg.MaxConns = maxConns
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = "5000"
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = "3000"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("database pool creation failed")
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, errors.New("database connection failed")
	}
	return pool, nil
}

// InitPlayer 仅创建不存在的玩家，不覆盖已有玩家及其资产。
func (s *Store) InitPlayer(ctx context.Context, key persistence.Key, coins int64) error {
	if key.RealmID == 0 || key.PlayerID <= 0 || coins < 0 {
		return errors.New("invalid initial player")
	}
	return dbgen.New(s.db).InitPlayer(ctx, dbgen.InitPlayerParams{RealmID: int64(key.RealmID), PlayerID: strconv.FormatInt(key.PlayerID, 10), Coins: coins})
}

func rollback(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = tx.Rollback(ctx)
}

// Execute 在玩家行锁和单个事务内运行 handler、保存状态及幂等响应。
// 提交错误可能代表结果未知；调用者应使用相同 operation ID 重试。
func (s *Store) Execute(ctx context.Context, key persistence.Key, op persistence.Operation, run func(*state.Player) ([]byte, error)) ([]byte, error) {
	if s.registrationErr != nil {
		return nil, s.registrationErr
	}
	s.log.Info("购买事务开始", "realm_id", key.RealmID, "player_id", key.PlayerID, "command", op.Command, "operation_id", op.ID, "read_only", op.ReadOnly)
	if key.RealmID == 0 || key.PlayerID <= 0 || op.Command == 0 || op.Command > math.MaxInt32 || op.MaxResponseBytes <= 0 || op.MaxResponseBytes > 16<<20 || run == nil {
		return nil, errors.New("invalid persistence operation")
	}
	if !op.ReadOnly && !persistence.ValidOperationID(op.ID) {
		return nil, errors.New("invalid operation id")
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		s.log.Error("购买事务开启失败", "error", err)
		return nil, err
	}
	s.log.Info("购买事务已开启", "realm_id", key.RealmID, "player_id", key.PlayerID)
	defer rollback(tx)
	if _, err = tx.Exec(ctx, "SET LOCAL synchronous_commit = on"); err != nil {
		return nil, err
	}
	q := dbgen.New(tx)
	realm, id := int64(key.RealmID), strconv.FormatInt(key.PlayerID, 10)
	if err = q.EnsurePlayer(ctx, dbgen.EnsurePlayerParams{RealmID: realm, PlayerID: id}); err != nil {
		return nil, err
	}
	row, err := q.LockPlayer(ctx, dbgen.LockPlayerParams{RealmID: realm, PlayerID: id})
	if err != nil {
		return nil, err
	}
	if err = checkOwner(ctx, tx, realm, id, op.Owner); err != nil {
		return nil, err
	}
	s.log.Info("玩家资产已加载并锁定", "realm_id", key.RealmID, "player_id", key.PlayerID, "balance", row.Coins, "version", row.Version)
	if !op.ReadOnly {
		previous, lookupErr := q.GetOperation(ctx, dbgen.GetOperationParams{RealmID: realm, PlayerID: id, Command: int32(op.Command), OperationID: op.ID})
		if lookupErr == nil {
			if !bytes.Equal(previous.RequestDigest, op.Digest[:]) {
				return nil, persistence.ErrConflict
			}
			if len(previous.Response) > op.MaxResponseBytes {
				return nil, persistence.ErrResponseTooLarge
			}
			return previous.Response, nil // 只读重放，defer 释放锁，无需提交。
		}
		if !errors.Is(lookupErr, pgx.ErrNoRows) {
			return nil, lookupErr
		}
	}
	items, err := q.GetItems(ctx, dbgen.GetItemsParams{RealmID: realm, PlayerID: id})
	if err != nil {
		return nil, err
	}
	inventory := make(map[int64]int64, len(items))
	for _, item := range items {
		inventory[item.ItemID] = item.Quantity
	}
	assets, err := model.NewAssetsWithLogger(row.Coins, inventory, s.log)
	if err != nil {
		return nil, err
	}
	entities := entity.NewSession(ctx, s.registry, entityBackend{tx: tx, realm: realm, player: id}, op.ReadOnly)
	defer entities.Close()
	working := &state.Player{Assets: assets, Logger: s.log, Entities: entities}
	s.log.Info("开始执行购买业务", "realm_id", key.RealmID, "player_id", key.PlayerID, "balance", assets.Balance())
	body, err := run(working)
	if err != nil {
		s.log.Error("购买业务执行失败，事务将回滚", "realm_id", key.RealmID, "player_id", key.PlayerID, "error", err)
		return nil, err
	}
	s.log.Info("购买业务执行完成，准备保存", "realm_id", key.RealmID, "player_id", key.PlayerID, "balance", assets.Balance())
	if len(body) > op.MaxResponseBytes {
		return nil, persistence.ErrResponseTooLarge
	}
	if working.Entities != entities {
		return nil, errors.New("handler replaced entity session")
	}
	if err = entities.Flush(); err != nil {
		return nil, err
	}
	if !op.ReadOnly {
		if working.Assets != assets {
			return nil, errors.New("handler replaced asset working state")
		}
		if err = q.SavePlayer(ctx, dbgen.SavePlayerParams{RealmID: realm, PlayerID: id, Coins: assets.Balance()}); err != nil {
			return nil, err
		}
		s.log.Info("玩家余额已写入事务", "realm_id", key.RealmID, "player_id", key.PlayerID, "balance", assets.Balance())
		if err = q.ClearItems(ctx, dbgen.ClearItemsParams{RealmID: realm, PlayerID: id}); err != nil {
			return nil, err
		}
		for item, quantity := range assets.Items() {
			if err = q.AddItem(ctx, dbgen.AddItemParams{RealmID: realm, PlayerID: id, ItemID: item, Quantity: quantity}); err != nil {
				return nil, err
			}
		}
		if body == nil {
			body = []byte{}
		}
		if err = q.SaveOperation(ctx, dbgen.SaveOperationParams{RealmID: realm, PlayerID: id, Command: int32(op.Command), OperationID: op.ID, RequestDigest: op.Digest[:], Response: body, ConfigVersion: op.ConfigVersion}); err != nil {
			return nil, err
		}
	}
	if err = checkOwner(ctx, tx, realm, id, op.Owner); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		s.log.Error("购买事务提交失败，结果可能未知", "realm_id", key.RealmID, "player_id", key.PlayerID, "operation_id", op.ID, "error", err)
		return nil, commitError(err)
	}
	s.log.Info("购买事务提交成功，数据库已确认", "realm_id", key.RealmID, "player_id", key.PlayerID, "operation_id", op.ID, "balance", assets.Balance())
	return body, nil
}

func commitError(err error) error {
	var pgerr *pgconn.PgError
	if errors.Is(err, pgx.ErrTxCommitRollback) || errors.As(err, &pgerr) && (pgerr.Code == "40001" || pgerr.Code == "40P01") {
		return err
	}
	return fmt.Errorf("%w: %v", persistence.ErrResultUnknown, err)
}
