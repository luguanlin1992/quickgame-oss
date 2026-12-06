// Package postgres 为 pj0 自有账号认证提供 PostgreSQL 存储。
package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"pj0.local/server/internal/game/state"
)

// Accounts 实现 PostgreSQL 账号认证和玩家事务存储。
type Accounts struct {
	pool *pgxpool.Pool
}

// NewAccountStore 复用 bootstrap 管理的连接池，仅负责项目自有账号认证表。
func NewAccountStore(pool *pgxpool.Pool) *Accounts { return &Accounts{pool: pool} }

const selectAccount = `SELECT player_id, password_hash FROM pj0_accounts
	WHERE username = $1 AND password_login = $2`

// Find 查找已有账号。
func (s *Accounts) Find(ctx context.Context, key state.AccountKey) (state.Account, bool, error) {
	var account state.Account
	err := s.pool.QueryRow(ctx, selectAccount, key.Username, key.PasswordLogin).
		Scan(&account.PlayerID, &account.PasswordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return state.Account{}, false, nil
	}
	return account, err == nil, err
}

// GetOrCreate 保留并发首次登录中最先提交的账号。
func (s *Accounts) GetOrCreate(ctx context.Context, key state.AccountKey, passwordHash []byte) (state.Account, bool, error) {
	var account state.Account
	err := s.pool.QueryRow(ctx, `
		INSERT INTO pj0_accounts (username, password_login, password_hash)
		VALUES ($1, $2, $3) ON CONFLICT (username, password_login) DO NOTHING
		RETURNING player_id, password_hash`, key.Username, key.PasswordLogin, passwordHash).
		Scan(&account.PlayerID, &account.PasswordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		err = s.pool.QueryRow(ctx, selectAccount, key.Username, key.PasswordLogin).
			Scan(&account.PlayerID, &account.PasswordHash)
		return account, false, err
	}
	return account, err == nil, err
}

// FindByPlayerID 仅在提交后的业务通知中查找账号标签。
func (s *Accounts) FindByPlayerID(ctx context.Context, id int64) (state.AccountKey, bool, error) {
	var key state.AccountKey
	err := s.pool.QueryRow(ctx, `SELECT username,password_login FROM pj0_accounts WHERE player_id=$1`, id).Scan(&key.Username, &key.PasswordLogin)
	if errors.Is(err, pgx.ErrNoRows) {
		return state.AccountKey{}, false, nil
	}
	return key, err == nil, err
}
