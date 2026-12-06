package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"example.local/demo/internal/game/state"
	"example.local/demo/models"
	"github.com/jackc/pgx/v5"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/persistence"
)

func TestLegacyProfileMigrationAndValidation(t *testing.T) {
	for _, bad := range []bool{false, true} {
		t.Run(map[bool]string{false: "preserve", true: "reject"}[bad], func(t *testing.T) {
			pool := legacyTestPool(t, 3)
			ctx := context.Background()
			if _, err := pool.Exec(ctx, `INSERT INTO game_players(realm_id,player_id,coins) VALUES(1,'180',123);
   INSERT INTO game_components(realm_id,player_id,model_name,data) VALUES(1,'180','Profile','{"version":1,"data":{"Nickname":"旧玩家","Level":8,"TutorialDone":true}}');`); err != nil {
				t.Fatal(err)
			}
			if bad {
				if _, err := pool.Exec(ctx, `UPDATE game_components SET data=jsonb_set(data,'{version}','2')`); err != nil {
					t.Fatal(err)
				}
			}
			err := Migrate(ctx, pool)
			if bad {
				if err == nil {
					t.Fatal("incompatible version migrated")
				}
				var exists bool
				if err := pool.QueryRow(ctx, `SELECT to_regclass('player_profiles') IS NOT NULL`).Scan(&exists); err != nil || exists {
					t.Fatal("partial migration survived", exists, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var name string
			var level, coins int64
			var done bool
			if err := pool.QueryRow(ctx, `SELECT p.nickname,p.level,p.tutorial_done,g.coins FROM player_profiles p JOIN game_players g USING(realm_id,player_id) WHERE p.player_id='180'`).Scan(&name, &level, &done, &coins); err != nil || name != "旧玩家" || level != 8 || !done || coins != 123 {
				t.Fatal(name, level, done, coins, err)
			}
		})
	}
}

func TestEntityNoopReadonlyAndUnknownColumns(t *testing.T) {
	s, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 181}
	read := persistence.Operation{ReadOnly: true, Command: 1, MaxResponseBytes: 100}
	_, err := s.Execute(ctx, key, read, func(p *state.Player) ([]byte, error) { mustProfile(t, p).Nickname = "不保存"; return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM player_profiles`).Scan(&count); err != nil || count != 0 {
		t.Fatal("readonly inserted entity", count, err)
	}
	_, err = s.Execute(ctx, key, operation("create-profile"), func(p *state.Player) ([]byte, error) { mustProfile(t, p).Nickname = "保存"; return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	// 用 xmin 观察是否真实发出 UPDATE；仅比较数据无法发现无意义重写。
	var before, after string
	if err := pool.QueryRow(ctx, `SELECT xmin::text FROM player_profiles`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	_, err = s.Execute(ctx, key, operation("no-change"), func(p *state.Player) ([]byte, error) { _ = mustProfile(t, p); return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT xmin::text FROM player_profiles`).Scan(&after); err != nil || before != after {
		t.Fatal("unchanged row rewritten", before, after, err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE player_profiles ADD COLUMN future_value text NOT NULL DEFAULT 'preserve'`); err != nil {
		t.Fatal(err)
	}
	_, err = s.Execute(ctx, key, operation("known-change"), func(p *state.Player) ([]byte, error) { mustProfile(t, p).Level = 9; return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	var value string
	if err := pool.QueryRow(ctx, `SELECT future_value FROM player_profiles`).Scan(&value); err != nil || value != "preserve" {
		t.Fatal("unknown column overwritten", value, err)
	}
}

type complexEntity struct {
	Items   map[string][]int64 `json:"items" db:"jsonb"`
	Updated time.Time          `json:"updated"`
	Score   int64              `json:"score"`
	Ratio   float64            `json:"ratio"`
}

func TestEntityJSONBTimeAndLargeIntegerRoundTrip(t *testing.T) {
	_, pool := fixture(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `INSERT INTO game_players(realm_id,player_id) VALUES(1,'182');CREATE TABLE entity_details(realm_id bigint,player_id text,items jsonb NOT NULL,updated timestamptz NOT NULL,score bigint NOT NULL,ratio double precision NOT NULL,PRIMARY KEY(realm_id,player_id))`)
	if err != nil {
		t.Fatal(err)
	}
	r := new(entity.Registry)
	schema := entity.Schema{Table: "entity_details", Fields: []entity.Field{{GoName: "Items", Column: "items", Type: "jsonb"}, {GoName: "Updated", Column: "updated", Type: "timestamptz"}, {GoName: "Score", Column: "score", Type: "bigint"}, {GoName: "Ratio", Column: "ratio", Type: "double precision"}}}
	if err := entity.Register[complexEntity](r, schema); err != nil {
		t.Fatal(err)
	}
	timestamp := time.Date(2026, 10, 6, 8, 0, 0, 123456000, time.UTC)
	transact := func(fn func(*complexEntity)) {
		t.Helper()
		tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer rollback(tx)
		session := entity.NewSession(ctx, r, entityBackend{tx: tx, realm: 1, player: "182"}, false)
		defer session.Close()
		v, err := entity.Get[complexEntity](session)
		if err != nil {
			t.Fatal(err)
		}
		fn(v)
		if err := session.Flush(); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	transact(func(v *complexEntity) {
		v.Items = map[string][]int64{"a": {1, 2}}
		v.Score = 9223372036854775807
		v.Updated = timestamp
		v.Ratio = 0.5
	})
	transact(func(v *complexEntity) {
		if v.Score != 9223372036854775807 || !v.Updated.Equal(timestamp) || v.Ratio != 0.5 || v.Items["a"][1] != 2 {
			t.Fatal(v)
		}
		v.Items["a"][1] = 3
	})
	transact(func(v *complexEntity) {
		if v.Items["a"][1] != 3 {
			t.Fatal("nested modification lost")
		}
		v.Items = nil
	})
	transact(func(v *complexEntity) {
		if v.Items != nil {
			t.Fatal("JSON null not preserved")
		}
	})
}

func TestEntitySessionFailureAndLifetime(t *testing.T) {
	s, pool := fixture(t)
	ctx := context.Background()
	key := persistence.Key{RealmID: 1, PlayerID: 183}
	if err := s.InitPlayer(ctx, key, 100); err != nil {
		t.Fatal(err)
	}
	var retained *entity.Session
	_, err := s.Execute(ctx, key, operation("rollback-entity"), func(p *state.Player) ([]byte, error) {
		retained = p.Entities
		mustProfile(t, p).Nickname = "丢弃"
		_ = p.Assets.Spend(10)
		return nil, errors.New("business error")
	})
	if err == nil {
		t.Fatal("error lost")
	}
	if _, err := entity.Get[models.Profile](retained); err == nil {
		t.Fatal("session remains usable")
	}
	_, err = s.Execute(ctx, key, operation("ignore-load-error"), func(p *state.Player) ([]byte, error) {
		_, _ = entity.Get[complexEntity](p.Entities)
		_ = p.Assets.Spend(10)
		return nil, nil
	})
	if err == nil {
		t.Fatal("ignored load error committed")
	}
	var coins int64
	if err := pool.QueryRow(ctx, `SELECT coins FROM game_players WHERE player_id='183'`).Scan(&coins); err != nil || coins != 100 {
		t.Fatal(coins, err)
	}
}

func TestEntityWith64Columns(t *testing.T) {
	_, pool := fixture(t)
	ctx := context.Background()
	schema := entity.Schema{Table: "many_fields"}
	columns := []string{"realm_id bigint", "player_id text"}
	for i := 0; i < 64; i++ {
		name := fmt.Sprintf("field_%d", i)
		schema.Fields = append(schema.Fields, entity.Field{GoName: fmt.Sprintf("Field%d", i), Column: name, Type: "bigint"})
		columns = append(columns, name+" bigint DEFAULT 0")
	}
	if _, err := pool.Exec(ctx, "CREATE TABLE many_fields ("+strings.Join(columns, ",")+");INSERT INTO many_fields(realm_id,player_id) VALUES(1,'1')"); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(tx)
	raw, found, err := (entityBackend{tx: tx, realm: 1, player: "1"}).Load(ctx, schema)
	if err != nil || !found {
		t.Fatal(found, err)
	}
	var fields map[string]int64
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 64 {
		t.Fatal(len(fields), err)
	}
}
