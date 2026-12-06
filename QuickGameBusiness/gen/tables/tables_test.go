package tables

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"
)

func TestImmutableRowsAndDeletion(t *testing.T) {
	first, err := Load(Default())
	if err != nil {
		t.Fatal(err)
	}
	row, ok := first.Items(1)
	if !ok || row.Name != "生命药水" {
		t.Fatal(row)
	}
	row.Name = "modified"
	unchanged, _ := first.Items(1)
	if unchanged.Name != "生命药水" {
		t.Fatal("mutable row exposed")
	}
	schema, err := gamedata.DecodeSchema([]byte(schemaDefinition))
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := gamedata.Parse(schema, Default())
	if err != nil {
		t.Fatal(err)
	}
	pkg.Tables["Offers"] = []gamedata.Row{}
	pkg.Tables["Items"] = []gamedata.Row{{"ID": json.RawMessage(`2`), "Name": json.RawMessage(`"新药水"`), "MaxStack": json.RawMessage(`50`)}}
	data, err := gamedata.Build(schema, pkg.Tables)
	if err != nil {
		t.Fatal(err)
	}
	next, err := Load(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := next.Items(1); ok {
		t.Fatal("deleted row survived")
	}
	if _, ok := first.Items(1); !ok {
		t.Fatal("old snapshot changed")
	}
	if first.Version() == next.Version() {
		t.Fatal("version did not change")
	}
}

// 快照的所有权不能通过整体赋值被查询方夺走。
func TestPublishedSnapshotCannotBeReplacedByReader(t *testing.T) {
	manager, err := gamedata.New(Load, Default())
	if err != nil {
		t.Fatal(err)
	}
	version := manager.Current().Version()
	snapshot := manager.Current()
	snapshot = Snapshot{}
	if snapshot.Version() != "" {
		t.Fatal("local assignment failed")
	}
	if manager.Current().Version() != version {
		t.Fatal("reader replaced published snapshot")
	}
}

func TestBattleRulesDefaultsAndRejectsInvalidValues(t *testing.T) {
	snapshot, err := Load(Default())
	if err != nil {
		t.Fatal(err)
	}
	rules, ok := snapshot.BattleRules(1)
	if !ok || rules.FuseMs != 3000 || rules.MaxBombs != 4 || rules.Damage != 10 || rules.InitialHP != 100 {
		t.Fatalf("unexpected battle rules: %+v, found=%v", rules, ok)
	}
	if _, ok := snapshot.BattleRules(2); ok {
		t.Fatal("BattleRules must contain only ID=1")
	}

	for _, bad := range []string{"FuseMs", "MaxBombs", "Damage", "InitialHP"} {
		t.Run(bad, func(t *testing.T) {
			data := string(Default())
			value := map[string]string{"FuseMs": `"FuseMs":3000`, "MaxBombs": `"MaxBombs":4`, "Damage": `"Damage":10`, "InitialHP": `"InitialHP":100`}[bad]
			data = strings.Replace(data, value, `"`+bad+`":0`, 1)
			if _, err := Load([]byte(data)); err == nil {
				t.Fatalf("accepted zero %s", bad)
			}
		})
	}
}
