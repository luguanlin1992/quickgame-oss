package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"example.local/demo/internal/storage/postgres/dbgen"
	"github.com/jackc/pgx/v5"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"strconv"
	"time"
)

// LeaseDuration 是玩家归属租约的有效时长。
const LeaseDuration = 30 * time.Second

// RenewInterval 是后台批量续约的间隔，应短于 LeaseDuration。
const RenewInterval = 10 * time.Second

// Coordinator 用 PostgreSQL 玩家行维护跨实例租约和单调递增 epoch。
type Coordinator struct {
	db     Database // 归属租约和 epoch 所在的权威数据库接口。
	nodeID string   // 此协调器实例唯一标识，写入 owner_node 列。
}

// NewCoordinator 创建本进程的归属协调器，并生成实例唯一 node ID。
func NewCoordinator(db Database) (*Coordinator, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	return &Coordinator{db: db, nodeID: hex.EncodeToString(id[:])}, nil
}

// NodeID 返回当前进程的归属节点标识。
func (c *Coordinator) NodeID() string { return c.nodeID }

// Touch 在玩家行锁内校验当前 epoch，并续租有效归属。
func (c *Coordinator) Touch(ctx context.Context, key ownership.Key, token ownership.Token) error {
	if token.NodeID != c.nodeID || token.Epoch <= 0 {
		return ownership.ErrLost
	}
	tx, err := c.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer rollback(tx)
	realm, id := int64(key.RealmID), strconv.FormatInt(key.PlayerID, 10)
	if _, err = dbgen.New(tx).LockPlayer(ctx, dbgen.LockPlayerParams{RealmID: realm, PlayerID: id}); err != nil {
		return err
	}
	// 取得行锁后重新检查实时租期，等待锁时过期也不能复活。
	if err = checkOwner(ctx, tx, realm, id, token); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE game_players SET lease_until=clock_timestamp()+interval '30 seconds'
	 WHERE realm_id=$1 AND player_id=$2 AND owner_node=$3 AND owner_epoch=$4 AND lease_until>clock_timestamp()`, realm, id, token.NodeID, token.Epoch)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ownership.ErrLost
	}
	if err = tx.Commit(ctx); err != nil {
		return commitError(err)
	}
	return nil
}

// Claim 在持久化事务中递增归属 epoch，使旧实例 token 立即失效。
// Commit 报错时仍返回候选 token 供幂等清理；调用者不能把它当作已确认归属。
func (c *Coordinator) Claim(ctx context.Context, key ownership.Key) (ownership.Token, error) {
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
	q := dbgen.New(tx)
	realm, id := int64(key.RealmID), strconv.FormatInt(key.PlayerID, 10)
	if err = q.EnsurePlayer(ctx, dbgen.EnsurePlayerParams{RealmID: realm, PlayerID: id}); err != nil {
		return ownership.Token{}, err
	}
	if _, err = q.LockPlayer(ctx, dbgen.LockPlayerParams{RealmID: realm, PlayerID: id}); err != nil {
		return ownership.Token{}, err
	}
	token := ownership.Token{NodeID: c.nodeID}
	err = tx.QueryRow(ctx, `UPDATE game_players SET owner_node=$3,owner_epoch=owner_epoch+1,
 lease_until=clock_timestamp()+interval '30 seconds'
 WHERE realm_id=$1 AND player_id=$2 AND owner_epoch<9223372036854775807 RETURNING owner_epoch`, realm, id, c.nodeID).Scan(&token.Epoch)
	if err != nil {
		return ownership.Token{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return token, commitError(err)
	}
	return token, nil
}

// checkOwner 必须在持有玩家行锁的事务内调用。旧 epoch、失效租约和无 token 均拒绝。
// 只有从未加入归属协议的离线测试/工具行（epoch=0）允许无 token。
func checkOwner(ctx context.Context, tx pgx.Tx, realm int64, id string, token ownership.Token) error {
	var valid bool
	err := tx.QueryRow(ctx, `SELECT CASE WHEN owner_epoch=0 THEN $3='' AND $4::bigint=0
 ELSE owner_node=$3 AND owner_epoch=$4 AND owner_node<>'' AND lease_until>clock_timestamp() END
 FROM game_players WHERE realm_id=$1 AND player_id=$2`, realm, id, token.NodeID, token.Epoch).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ownership.ErrLost
	}
	return nil
}

func (c *Coordinator) Guard(ctx context.Context, key ownership.Key, token ownership.Token, run func() ([]byte, error)) ([]byte, error) {
	if token.NodeID != c.nodeID || token.Epoch <= 0 || run == nil {
		return nil, ownership.ErrLost
	}
	tx, err := c.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer rollback(tx)
	realm, id := int64(key.RealmID), strconv.FormatInt(key.PlayerID, 10)
	if _, err = dbgen.New(tx).LockPlayer(ctx, dbgen.LockPlayerParams{RealmID: realm, PlayerID: id}); err != nil {
		return nil, err
	}
	if err = checkOwner(ctx, tx, realm, id, token); err != nil {
		return nil, err
	}
	body, err := run()
	if err != nil {
		return nil, err
	}
	if err = checkOwner(ctx, tx, realm, id, token); err != nil {
		return nil, err
	}
	return body, nil // 仅保护临时业务，回滚释放行锁。
}

// Renew 批量续期本节点持有的租约，跳过当前被其他事务锁定的玩家行。
func (c *Coordinator) Renew(ctx context.Context) error {
	// 先锁定且跳过在途事务，再用实时数据库时钟校验。过期租约不能复活。
	_, err := c.db.Exec(ctx, `WITH held AS MATERIALIZED (
 SELECT realm_id,player_id FROM game_players WHERE owner_node=$1 FOR UPDATE SKIP LOCKED
 ) UPDATE game_players p SET lease_until=clock_timestamp()+interval '30 seconds'
 FROM held h WHERE p.realm_id=h.realm_id AND p.player_id=h.player_id
 AND p.owner_node=$1 AND p.lease_until>clock_timestamp()`, c.nodeID)
	return err
}

// Release 清除仍标记为本节点的租约；应用应先停止续租和玩家流量。
func (c *Coordinator) Release(ctx context.Context) error {
	_, err := c.db.Exec(ctx, `UPDATE game_players SET owner_node='',lease_until='-infinity' WHERE owner_node=$1`, c.nodeID)
	return err
}

// ReleasePlayer 只释放本实例的指定归属代次；零行代表已释放或已被接管。
// 即使提交成功但响应丢失，重试也不会清除新 epoch 的归属。
func (c *Coordinator) ReleasePlayer(ctx context.Context, key ownership.Key, token ownership.Token) error {
	if key.RealmID == 0 || key.PlayerID <= 0 || token.NodeID != c.nodeID || token.Epoch <= 0 {
		return ownership.ErrLost
	}
	_, err := c.db.Exec(ctx, `UPDATE game_players SET owner_node='',lease_until='-infinity'
 WHERE realm_id=$1 AND player_id=$2 AND owner_node=$3 AND owner_epoch=$4`, int64(key.RealmID), strconv.FormatInt(key.PlayerID, 10), token.NodeID, token.Epoch)
	return err
}
