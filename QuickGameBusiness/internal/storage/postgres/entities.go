package postgres

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
)

// entityBackend 绑定已锁定的玩家和外层事务。只能由 Store 创建；
// 所有实体共享玩家行锁和归属校验，Save 不提交，也不单独重试。
type entityBackend struct {
	tx     pgx.Tx
	realm  int64
	player string
}

func (b entityBackend) Load(ctx context.Context, s entity.Schema) ([]byte, bool, error) {
	if err := s.Validate(); err != nil {
		return nil, false, err
	}
	var raw []byte
	err := b.tx.QueryRow(ctx, s.SelectSQL(), b.realm, b.player).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	return raw, err == nil, err
}
func (b entityBackend) Save(ctx context.Context, s entity.Schema, raw []byte) error {
	if err := s.Validate(); err != nil {
		return err
	}
	_, err := b.tx.Exec(ctx, s.UpsertSQL(), b.realm, b.player, string(raw))
	return err
}
