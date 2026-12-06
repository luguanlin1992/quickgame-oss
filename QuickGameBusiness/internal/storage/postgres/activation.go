package postgres

import (
	"context"
	"errors"
	"example.local/demo/internal/storage/postgres/dbgen"
	"github.com/jackc/pgx/v5"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"math"
	"strconv"
)

// TryAcquireIdle 在既有玩家行锁内获取空闲归属，不创建玩家也不接管有效租约。
// 返回的 token 只有在事务提交被确认后才可用于执行；提交结果未知时仅供条件清理。
func (c *Coordinator) TryAcquireIdle(ctx context.Context, key ownership.Key) (ownership.Token, error) {
	if key.RealmID == 0 || key.PlayerID <= 0 {
		return ownership.Token{}, errors.New("invalid player key")
	}
	tx, err := c.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ownership.Token{}, err
	}
	defer rollback(tx)
	if _, err = tx.Exec(ctx, "SET LOCAL synchronous_commit = on"); err != nil {
		return ownership.Token{}, err
	}
	realm, id := int64(key.RealmID), strconv.FormatInt(key.PlayerID, 10)
	row, err := dbgen.New(tx).LockPlayer(ctx, dbgen.LockPlayerParams{RealmID: realm, PlayerID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return ownership.Token{}, ownership.ErrPlayerNotFound
	}
	if err != nil {
		return ownership.Token{}, err
	}
	var leaseActive bool
	// 先等待与登录 Claim 相同的行锁，再取数据库当前时间，锁等待期间过期的租约不能冒充有效。
	err = tx.QueryRow(ctx, `SELECT lease_until>clock_timestamp() FROM game_players
		WHERE realm_id=$1 AND player_id=$2`, realm, id).Scan(&leaseActive)
	if err != nil {
		return ownership.Token{}, err
	}
	if row.OwnerNode != "" && row.OwnerEpoch > 0 && leaseActive {
		current := ownership.Token{NodeID: row.OwnerNode, Epoch: row.OwnerEpoch}
		if row.OwnerNode != c.nodeID {
			return current, &ownership.OccupiedError{Token: current}
		}
		// 同一节点重复激活复用当前代次；提交锁定事务后才确认返回。
		if err = tx.Commit(ctx); err != nil {
			return current, commitError(err)
		}
		return current, nil
	}
	if row.OwnerEpoch == math.MaxInt64 {
		return ownership.Token{}, errors.New("ownership epoch exhausted")
	}
	var candidate ownership.Token
	candidate.NodeID = c.nodeID
	err = tx.QueryRow(ctx, `UPDATE game_players SET owner_node=$3,owner_epoch=owner_epoch+1,
		lease_until=clock_timestamp()+interval '30 seconds'
		WHERE realm_id=$1 AND player_id=$2 RETURNING owner_epoch`, realm, id, c.nodeID).Scan(&candidate.Epoch)
	if err != nil {
		return ownership.Token{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return candidate, commitError(err)
	}
	return candidate, nil
}

var _ ownership.IdleAcquirer = (*Coordinator)(nil)
