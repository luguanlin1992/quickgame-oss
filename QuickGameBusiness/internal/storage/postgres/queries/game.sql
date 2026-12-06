-- name: EnsurePlayer :exec
-- 初始化缺失玩家时不覆盖已经存在的资产或资料。
INSERT INTO game_players (realm_id, player_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: InitPlayer :exec
-- 初始化命令仅插入新玩家；既有玩家由冲突忽略保护。
INSERT INTO game_players (realm_id, player_id, coins) VALUES ($1, $2, $3);

-- name: LockPlayer :one
-- 在事务内锁定玩家行；持久化 handler 和归属校验共享此锁。
SELECT coins, version, owner_node, owner_epoch, lease_until FROM game_players WHERE realm_id=$1 AND player_id=$2 FOR UPDATE;

-- name: GetItems :many
SELECT item_id, quantity FROM game_items WHERE realm_id=$1 AND player_id=$2 ORDER BY item_id;

-- name: SavePlayer :exec
UPDATE game_players SET coins=$3, version=version+1 WHERE realm_id=$1 AND player_id=$2;

-- name: ClearItems :exec
DELETE FROM game_items WHERE realm_id=$1 AND player_id=$2;

-- name: AddItem :exec
INSERT INTO game_items (realm_id, player_id, item_id, quantity) VALUES ($1,$2,$3,$4);

-- name: GetOperation :one
-- 幂等记录保存原始请求摘要和成功响应，用于安全重放。
SELECT request_digest, response FROM game_operations WHERE realm_id=$1 AND player_id=$2 AND command=$3 AND operation_id=$4;

-- name: SaveOperation :exec
INSERT INTO game_operations (realm_id, player_id, command, operation_id, request_digest, response, config_version)
VALUES ($1,$2,$3,$4,$5,$6,$7);


-- name: UpsertItem :exec
-- 写回仅更新发生变化的背包条目。
INSERT INTO game_items (realm_id, player_id, item_id, quantity) VALUES ($1,$2,$3,$4)
ON CONFLICT (realm_id, player_id, item_id) DO UPDATE SET quantity=EXCLUDED.quantity;

-- name: DeleteItem :exec
DELETE FROM game_items WHERE realm_id=$1 AND player_id=$2 AND item_id=$3;

-- name: EnsureBattleRevision :exec
INSERT INTO battle_leaderboard_revisions (realm_id, revision) VALUES ($1, 0) ON CONFLICT DO NOTHING;

-- name: LockBattleRevision :one
SELECT revision FROM battle_leaderboard_revisions WHERE realm_id=$1 FOR UPDATE;

-- name: InsertBattleResult :one
INSERT INTO battle_results (realm_id,battle_id,config_version,started_at,ended_at,winner_id,revision)
VALUES ($1,$2,$3,$4,$5,$6,$7)
ON CONFLICT (realm_id,battle_id) DO NOTHING
RETURNING revision;

-- name: GetBattleResultRevision :one
SELECT revision FROM battle_results WHERE realm_id=$1 AND battle_id=$2;

-- name: SetBattleRevision :exec
UPDATE battle_leaderboard_revisions SET revision=$2 WHERE realm_id=$1;

-- name: InsertBattleResultPlayer :exec
INSERT INTO battle_result_players (realm_id,battle_id,player_id,final_hp,alive,"left") VALUES ($1,$2,$3,$4,$5,$6);

-- name: AddBattleWin :exec
INSERT INTO battle_win_counts (realm_id,player_id,wins) VALUES ($1,$2,1)
ON CONFLICT (realm_id,player_id) DO UPDATE SET wins=battle_win_counts.wins+1;

-- name: GetBattleRevision :one
SELECT revision FROM battle_leaderboard_revisions WHERE realm_id=$1;

-- name: ListBattleWins :many
SELECT player_id,wins FROM battle_win_counts WHERE realm_id=$1 ORDER BY wins DESC, player_id::numeric ASC LIMIT $2;
