package postgres

import (
	"context"
	"errors"
	"example.local/demo/internal/storage/postgres/dbgen"
	"github.com/jackc/pgx/v5"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"strconv"
	"time"
)

// Lookup 以数据库时间读取有效归属；路由目录缺失不等于玩家离线。
func (c *Coordinator) Lookup(ctx context.Context, key ownership.Key) (ownership.Token, error) {
	var token ownership.Token
	if key.RealmID == 0 || key.PlayerID <= 0 {
		return token, ownership.ErrLost
	}
	err := c.db.QueryRow(ctx, `SELECT owner_node,owner_epoch FROM game_players WHERE realm_id=$1 AND player_id=$2 AND owner_node<>'' AND lease_until>clock_timestamp()`, int64(key.RealmID), strconv.FormatInt(key.PlayerID, 10)).Scan(&token.NodeID, &token.Epoch)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ownership.ErrLost
	}
	return token, err
}

// Admit 以行锁串行化推送接纳和登录接管。成功回调后不再因清理错误声称没有入队。
// 检查租约的时刻为接纳判定点；既有消息可能在随后接管完成后才写至客户端。
func (c *Coordinator) Admit(ctx context.Context, key ownership.Key, token ownership.Token, enqueue func() error) (accepted bool, err error) {
	if token.NodeID != c.nodeID || token.Epoch <= 0 || key.RealmID == 0 || key.PlayerID <= 0 || enqueue == nil {
		return false, ownership.ErrLost
	}
	tx, err := c.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return false, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		e := tx.Rollback(cleanup)
		if e != nil && !errors.Is(e, pgx.ErrTxClosed) {
			err = errors.Join(err, e)
		}
	}()
	realm, id := int64(key.RealmID), strconv.FormatInt(key.PlayerID, 10)
	if _, err = dbgen.New(tx).LockPlayer(ctx, dbgen.LockPlayerParams{RealmID: realm, PlayerID: id}); err != nil {
		return false, err
	}
	if err = checkOwner(ctx, tx, realm, id, token); err != nil {
		return false, err
	}
	if err = ctx.Err(); err != nil {
		return false, err
	}
	err = enqueue()
	return err == nil, err
}
