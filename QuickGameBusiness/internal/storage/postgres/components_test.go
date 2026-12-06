package postgres

import (
	"context"
	"errors"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"example.local/demo/models"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
	"testing"
)

func TestGeneratedComponentsCommitAndRollback(t *testing.T) {
	s, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 73}
	if err := s.InitPlayer(ctx, key, 100); err != nil {
		t.Fatal(err)
	}
	_, err := s.Execute(ctx, key, operation("profile"), func(p *state.Player) ([]byte, error) { mustProfile(t, p).Nickname = "猫"; return []byte("saved"), nil })
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Execute(ctx, key, operation("invalid"), func(p *state.Player) ([]byte, error) {
		mustProfile(t, p).Level = -1
		_ = p.Assets.Spend(10)
		return nil, nil
	})
	if err == nil {
		t.Fatal("invalid component saved")
	}
	_, err = s.Execute(ctx, key, operation("failed"), func(p *state.Player) ([]byte, error) {
		mustProfile(t, p).Nickname = "丢弃"
		return nil, errors.New("failed")
	})
	if err == nil {
		t.Fatal("business error lost")
	}
	_, err = New(pool).Execute(ctx, key, persistence.Operation{ReadOnly: true, Command: gamev1.CommandProfileGet, MaxResponseBytes: 1024}, func(p *state.Player) ([]byte, error) {
		if mustProfile(t, p).Nickname != "猫" || mustProfile(t, p).Level != 0 || p.Assets.Balance() != 100 {
			t.Fatal("rollback/reload failed", mustProfile(t, p), p.Assets.Balance())
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestForwardMigrationPreservesExistingAssets(t *testing.T) {
	pool := legacyTestPool(t, 1)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 99}
	if err := New(pool).InitPlayer(ctx, key, 123); err != nil {
		t.Fatal(err)
	}
	if err := CheckVersion(ctx, pool); err == nil {
		t.Fatal("old schema accepted at startup")
	}
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if err := CheckVersion(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var balance int64
	if err := pool.QueryRow(ctx, "SELECT coins FROM game_players WHERE player_id='99'").Scan(&balance); err != nil || balance != 123 {
		t.Fatal(balance, err)
	}
}

func TestProfileStoredInIndependentColumns(t *testing.T) {
	s, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 2, PlayerID: 81}
	_, err := s.Execute(ctx, key, operation("columns"), func(p *state.Player) ([]byte, error) {
		mustProfile(t, p).Nickname = "独立列"
		mustProfile(t, p).Level = 18
		mustProfile(t, p).TutorialDone = true
		return []byte("ok"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var name string
	var level int64
	var done bool
	if err := pool.QueryRow(ctx, `SELECT nickname,level,tutorial_done FROM player_profiles WHERE realm_id=2 AND player_id='81'`).Scan(&name, &level, &done); err != nil || name != "独立列" || level != 18 || !done {
		t.Fatal(name, level, done, err)
	}
}

// mustProfile 仅简化测试断言；业务必须传播加载失败。
func mustProfile(t *testing.T, p *state.Player) *models.Profile {
	t.Helper()
	v, err := entity.Get[models.Profile](p.Entities)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
