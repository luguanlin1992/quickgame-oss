package postgres

import (
	"context"
	"errors"
	"math"
	"strconv"

	"example.local/demo/internal/battle"
	"example.local/demo/internal/storage/postgres/dbgen"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// BattleStore 在 PostgreSQL 中原子保存对局结果、参与者、胜场和排行榜修订号。
type BattleStore struct{ db Database }

// NewBattleStore 创建战绩存储。
func NewBattleStore(db Database) *BattleStore { return &BattleStore{db: db} }

func validateBattleResult(r battle.Result) error {
	if r.RealmID == 0 || r.BattleID == "" || r.WinnerID < 0 || len(r.BattleID) > 200 || r.ConfigVersion == "" || len(r.ConfigVersion) > 200 || r.StartedAt.IsZero() || r.EndedAt.Before(r.StartedAt) || len(r.Players) < 2 {
		return errors.New("invalid battle result")
	}
	seen := make(map[int64]bool, len(r.Players))
	winnerFound := r.WinnerID == 0
	for _, p := range r.Players {
		if p.PlayerID <= 0 || seen[p.PlayerID] || p.HP < 0 || p.Alive != (p.HP > 0 && !p.Left) || p.Alive && p.PlayerID != r.WinnerID {
			return errors.New("invalid battle participant")
		}
		seen[p.PlayerID] = true
		if p.PlayerID == r.WinnerID && p.Alive {
			winnerFound = true
		}
	}
	if !winnerFound {
		return errors.New("battle winner must be a living participant")
	}
	return nil
}

// SaveBattleResult 幂等保存结果；提交错误可重试相同 battle_id 来确认是否已提交。
func (s *BattleStore) SaveBattleResult(ctx context.Context, r battle.Result) (bool, int64, error) {
	if err := validateBattleResult(r); err != nil {
		return false, 0, err
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return false, 0, err
	}
	defer rollback(tx)
	q := dbgen.New(tx)
	realm := int64(r.RealmID)
	if err = q.EnsureBattleRevision(ctx, realm); err != nil {
		return false, 0, err
	}
	current, err := q.LockBattleRevision(ctx, realm)
	if err != nil {
		return false, 0, err
	}
	winner := ""
	if r.WinnerID != 0 {
		winner = strconv.FormatInt(r.WinnerID, 10)
	}
	next := current + 1
	insertedRevision, err := q.InsertBattleResult(ctx, dbgen.InsertBattleResultParams{RealmID: realm, BattleID: r.BattleID, ConfigVersion: r.ConfigVersion, StartedAt: pgtype.Timestamptz{Time: r.StartedAt, Valid: true}, EndedAt: pgtype.Timestamptz{Time: r.EndedAt, Valid: true}, WinnerID: pgtype.Text{String: winner, Valid: r.WinnerID != 0}, Revision: next})
	if errors.Is(err, pgx.ErrNoRows) {
		revision, lookupErr := q.GetBattleResultRevision(ctx, dbgen.GetBattleResultRevisionParams{RealmID: realm, BattleID: r.BattleID})
		if lookupErr != nil {
			return false, 0, lookupErr
		}
		if err = tx.Commit(ctx); err != nil {
			return false, 0, commitError(err)
		}
		return false, revision, nil
	}
	if err != nil {
		return false, 0, err
	}
	for _, p := range r.Players {
		pid := strconv.FormatInt(p.PlayerID, 10)
		if err = q.InsertBattleResultPlayer(ctx, dbgen.InsertBattleResultPlayerParams{RealmID: realm, BattleID: r.BattleID, PlayerID: pid, FinalHp: p.HP, Alive: p.Alive, Left: p.Left}); err != nil {
			return false, 0, err
		}
	}
	if r.WinnerID != 0 {
		if err = q.AddBattleWin(ctx, dbgen.AddBattleWinParams{RealmID: realm, PlayerID: winner}); err != nil {
			return false, 0, err
		}
	}
	if err = q.SetBattleRevision(ctx, dbgen.SetBattleRevisionParams{RealmID: realm, Revision: insertedRevision}); err != nil {
		return false, 0, err
	}
	if err = tx.Commit(ctx); err != nil {
		return false, 0, commitError(err)
	}
	return true, insertedRevision, nil
}

// LeaderboardRevision 返回区服排行榜修订号；尚无战绩的区服修订号为零。
func (s *BattleStore) LeaderboardRevision(ctx context.Context, realmID uint32) (int64, error) {
	if realmID == 0 {
		return 0, errors.New("invalid realm id")
	}
	rev, err := dbgen.New(s.db).GetBattleRevision(ctx, int64(realmID))
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return rev, err
}

// TopWins 返回指定区服胜场榜，胜场降序、玩家 ID 数值升序保证排序稳定。
func (s *BattleStore) TopWins(ctx context.Context, realmID uint32, limit int) (int64, []battle.WinEntry, error) {
	if realmID == 0 || limit < 0 || int64(limit) > math.MaxInt32 {
		return 0, nil, errors.New("invalid leaderboard query")
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return 0, nil, err
	}
	defer rollback(tx)
	q := dbgen.New(tx)
	rev, err := q.GetBattleRevision(ctx, int64(realmID))
	if errors.Is(err, pgx.ErrNoRows) {
		rev = 0
	} else if err != nil {
		return 0, nil, err
	}
	rows, err := q.ListBattleWins(ctx, dbgen.ListBattleWinsParams{RealmID: int64(realmID), Limit: int32(limit)})
	if err != nil {
		return 0, nil, err
	}
	entries := make([]battle.WinEntry, 0, len(rows))
	for _, row := range rows {
		id, parseErr := strconv.ParseInt(row.PlayerID, 10, 64)
		if parseErr != nil {
			return 0, nil, parseErr
		}
		entries = append(entries, battle.WinEntry{PlayerID: id, Wins: row.Wins})
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, nil, err
	}
	return rev, entries, nil
}
