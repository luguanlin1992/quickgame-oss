package excelgen

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func workbook(t *testing.T, path string, rows [][]any) {
	t.Helper()
	f := excelize.NewFile()
	defer f.Close()
	for i, row := range rows {
		start, err := excelize.CoordinatesToCellName(1, i+1)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.SetSheetRow("Sheet1", start, &row); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateSnapshot(t *testing.T) {
	root, config := project(t)
	excel := filepath.Join(root, "config", "excel")
	workbook(t, filepath.Join(excel, "template", "Entry.xlsx"), [][]any{{"Entry", "int:amount:数量", "str:code:代码"}})
	workbook(t, filepath.Join(excel, "Record.xlsx"), [][]any{
		{"id", "name", "entries"}, {"int", "str", "arr:Entry"}, {"", "", ""}, {"all", "server", "server"}, {"编号", "名称", "条目"},
		{1, "alpha", `[{"amount":3,"code":"A"}]`}, {2, "beta", `[{"amount":7,"code":"B"}]`},
	})
	workbook(t, filepath.Join(excel, "Mode.xlsx"), [][]any{{"id", "label"}, {"int", "str"}, {"", ""}, {"all", "server"}, {"编号", "名称"}, {5, "easy"}})
	workbook(t, filepath.Join(excel, "Tree.xlsx"), [][]any{
		{"id", "level", "tier", "value"}, {"int", "int", "long", "str"}, {"", "id", "level", ""},
		{"all", "server", "server", "server"}, {"编号", "层级", "分层", "值"}, {1, 2, 3000000000, "nested"},
	})
	if err := Generate(config, "both"); err != nil {
		t.Fatal(err)
	}
	_, source, _, _ := runtime.Caller(0)
	moduleRoot := filepath.Clean(filepath.Join(filepath.Dir(source), "../.."))
	goMod := "module excelgentest\n\ngo 1.26.0\n\nrequire github.com/luguanlin1992/quickgame-oss/QuickGameCore v0.0.0\nreplace github.com/luguanlin1992/quickgame-oss/QuickGameCore => " + moduleRoot + "\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0644); err != nil {
		t.Fatal(err)
	}
	test := `package data
import ("testing"; "os")
func TestSnapshotBehavior(t *testing.T) {
 s, err := LoadSnapshot(os.DirFS("../config/json")); if err != nil { t.Fatal(err) }
 record, ok := s.LookupRecord(1); if !ok || record.Name != "alpha" || record.Entries[0].Amount != 3 { t.Fatalf("record=%+v found=%v", record, ok) }
 record.Name = "changed"; record.Entries[0].Amount = 90
 again, _ := s.LookupRecord(1); if again.Name != "alpha" || again.Entries[0].Amount != 3 { t.Fatalf("snapshot mutated: %+v", again) }
 mode, ok := s.LookupMode(5); if !ok || mode.Label != "easy" { t.Fatalf("mode=%+v found=%v", mode, ok) }
	 nested, ok := s.LookupTree(1, 2, 3000000000); if !ok || nested.Tier != 3000000000 { t.Fatalf("nested=%+v found=%v", nested, ok) }
 if _, ok := s.LookupRecord(999); ok { t.Fatal("unexpected record") }
 if s.Version() == "" { t.Fatal("empty version") }
}`
	if err := os.WriteFile(filepath.Join(root, "generated", "snapshot_test.go"), []byte(test), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "./generated")
	cmd.Dir, cmd.Env = root, append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated snapshot: %v\n%s", err, out)
	}
}

func TestGenerateSnapshotRejectsTableTemplateConflictBeforePublishing(t *testing.T) {
	root, config := project(t)
	excel := filepath.Join(root, "config", "excel")
	workbook(t, filepath.Join(excel, "template", "Entry.xlsx"), [][]any{{"Entry", "int:value:值"}})
	workbook(t, filepath.Join(excel, "Entry.xlsx"), [][]any{{"id", "value"}, {"int", "int"}, {"", "id"}, {"all", "server"}, {"编号", "值"}, {1, 2}})
	prior := []byte("previous artifact")
	if err := os.MkdirAll(filepath.Join(root, "generated"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "generated", "snapshot_gen.go"), prior, 0644); err != nil {
		t.Fatal(err)
	}
	err := Generate(config, "both")
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "entry") {
		t.Fatalf("expected template/table name conflict, got %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "generated", "snapshot_gen.go"))
	if err != nil || string(got) != string(prior) {
		t.Fatalf("existing artifact changed: %q, %v", got, err)
	}
}

func TestGenerateSnapshotRejectsReservedTableNameBeforePublishing(t *testing.T) {
	root, config := project(t)
	workbook(t, filepath.Join(root, "config", "excel", "Snapshot.xlsx"), [][]any{{"id", "value"}, {"int", "int"}, {"", ""}, {"all", "server"}, {"编号", "值"}, {1, 2}})
	if err := os.MkdirAll(filepath.Join(root, "generated"), 0755); err != nil {
		t.Fatal(err)
	}
	prior := []byte("previous artifact")
	path := filepath.Join(root, "generated", "snapshot_gen.go")
	if err := os.WriteFile(path, prior, 0644); err != nil {
		t.Fatal(err)
	}
	err := Generate(config, "both")
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "snapshot") {
		t.Fatalf("expected reserved-name conflict, got %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(prior) {
		t.Fatalf("existing artifact changed: %q, %v", got, err)
	}
}

func TestGenerateSnapshotSupportsNaturalVersionAndExcelJSONTables(t *testing.T) {
	root, config := project(t)
	excel := filepath.Join(root, "config", "excel")
	workbook(t, filepath.Join(excel, "Version.xlsx"), [][]any{{"id", "label"}, {"int", "str"}, {"", ""}, {"all", "server"}, {"编号", "标签"}, {1, "v1"}})
	workbook(t, filepath.Join(excel, "ExcelJSON.xlsx"), [][]any{{"id", "label"}, {"int", "str"}, {"", ""}, {"all", "server"}, {"编号", "标签"}, {2, "json"}})
	if err := Generate(config, "both"); err != nil {
		t.Fatal(err)
	}
	writeExternalGeneratedModule(t, root)
	test := `package data
import ("os"; "testing")
func TestNaturalNames(t *testing.T) {
 s, err := LoadSnapshot(os.DirFS("../config/json")); if err != nil { t.Fatal(err) }
 version, ok := s.LookupVersion(1); if !ok || version.Label != "v1" { t.Fatalf("version=%+v, found=%v", version, ok) }
 row, ok := s.LookupExcelJSON(2); if !ok || row.Label != "json" { t.Fatalf("row=%+v, found=%v", row, ok) }
}`
	compileGenerated(t, root, test)
}

func TestGenerateSnapshotWithNoServerTables(t *testing.T) {
	root, config := project(t)
	workbook(t, filepath.Join(root, "config", "excel", "ClientOnly.xlsx"), [][]any{{"id", "label"}, {"int", "str"}, {"", ""}, {"client", "client"}, {"编号", "标签"}, {1, "browser"}})
	if err := Generate(config, "both"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "config", "json", "ClientOnly.json"))
	if err != nil {
		t.Fatal(err)
	}
	var jsonTable map[string]map[string]any
	if err := json.Unmarshal(data, &jsonTable); err != nil || jsonTable["1"]["label"] != "browser" {
		t.Fatalf("client JSON changed: %s (%v)", data, err)
	}
	test := `package data
import ("testing"; "testing/fstest")
func TestEmptyServerSnapshot(t *testing.T) {
 s, err := LoadSnapshot(fstest.MapFS{}); if err != nil { t.Fatal(err) }
 if s == nil || s.Version() == "" { t.Fatal("empty server snapshot was not created") }
}`
	compileGenerated(t, root, test)
}

func TestGenerateNamedWorkbookPreservesDirectorySnapshotAndOtherTables(t *testing.T) {
	root, config := project(t)
	excel := filepath.Join(root, "config", "excel")
	workbook(t, filepath.Join(excel, "Alpha.xlsx"), [][]any{{"id", "value"}, {"int", "str"}, {"", ""}, {"all", "server"}, {"编号", "值"}, {1, "alpha"}})
	workbook(t, filepath.Join(excel, "Beta.xlsx"), [][]any{{"id", "value"}, {"int", "str"}, {"", ""}, {"all", "server"}, {"编号", "值"}, {2, "beta"}})
	if err := Generate(config, "both"); err != nil {
		t.Fatal(err)
	}
	paths := []string{"../generated/snapshot_gen.go", "../generated/beta_gen.go"}
	var before [][]byte
	for _, path := range paths {
		data, err := os.ReadFile(filepath.Join(filepath.Dir(config), filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		before = append(before, data)
	}
	workbook(t, filepath.Join(excel, "Alpha.xlsx"), [][]any{{"id", "value"}, {"int", "str"}, {"", ""}, {"all", "server"}, {"编号", "值"}, {1, "updated"}})
	if err := Generate(config, "go", "Alpha.xlsx"); err != nil {
		t.Fatal(err)
	}
	for i, path := range paths {
		data, err := os.ReadFile(filepath.Join(filepath.Dir(config), filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(data, before[i]) {
			t.Fatalf("selective generation changed %s", path)
		}
	}
}

func writeExternalGeneratedModule(t *testing.T, root string) {
	t.Helper()
	_, source, _, _ := runtime.Caller(0)
	moduleRoot := filepath.Clean(filepath.Join(filepath.Dir(source), "../.."))
	goMod := "module excelgentest\n\ngo 1.26.0\n\nrequire github.com/luguanlin1992/quickgame-oss/QuickGameCore v0.0.0\nreplace github.com/luguanlin1992/quickgame-oss/QuickGameCore => " + moduleRoot + "\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0644); err != nil {
		t.Fatal(err)
	}
}

func compileGenerated(t *testing.T, root, testSource string) {
	t.Helper()
	writeExternalGeneratedModule(t, root)
	if err := os.WriteFile(filepath.Join(root, "generated", "snapshot_test.go"), []byte(testSource), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "./generated", "-count=1")
	cmd.Dir, cmd.Env = root, append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated package: %v\n%s", err, out)
	}
}

func project(t *testing.T) (root, path string) {
	t.Helper()
	root = t.TempDir()
	path = filepath.Join(root, "config", "excelgen.json")
	if err := os.Mkdir(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"excel_dir":"excel","json_dir":"json","go_dir":"../generated","go_package":"data"}`), 0644); err != nil {
		t.Fatal(err)
	}
	return root, path
}

func TestGenerateNestedJSONAndLoadTypedGo(t *testing.T) {
	root, config := project(t)
	excel := filepath.Join(root, "config", "excel")
	workbook(t, filepath.Join(excel, "template", "common.xlsx"), [][]any{{"Entry", "int:amount:数量", "str:code:代码", "long:count:个数"}})
	workbook(t, filepath.Join(excel, "样例_Record.xlsx"), [][]any{
		{"id", "clientLabel", "name", "level", "entries", "tier", "active", "weights", "note"},
		{"int", "str", "str", "int", "arr:Entry", "long", "bool", "data/map:int:int", "str"},
		{"", "", "", "id", "id", "level", "level", "", ""},
		{"all", "client", "server", "all", "server", "all", "server", "server", "server"},
		{"编号", "客户端字段", "名称", "层级", "条目", "分层", "启用", "权重", "备注"},
		{1.9, "仅客户端", "样例甲", 2, `[{"amount":"3","code":true,"count":"9007199254740993"}]`, "3000000000", `"true"`, `{"7":"9"}`, 123},
		{1, "重复值", "重复值", 2, `[{"amount":9}]`, "3000000001", false},
		{"", "停止"},
		{2, "跳过"},
	})
	workbook(t, filepath.Join(excel, "Slot.xlsx"), [][]any{
		{"id", "uiSlot", "Entry", "entry"},
		{"int", "int", "int", "int"},
		{"", "id", "id", "id"},
		{"all", "client", "server", "client"},
		{"编号", "客户端槽位", "条目", "客户端条目"},
		{1, 2, 3, 4},
	})
	if err := Generate(config, "both"); err != nil {
		t.Fatal(err)
	}

	b, err := os.ReadFile(filepath.Join(root, "config", "json", "Record.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"1":{"id":1,"clientLabel":"仅客户端","name":"样例甲","weights":{"7":"9"},"note":123,"level":{"2":{"level":2,"entries":[{"amount":"3","code":true,"count":"9007199254740993"}],"tier":{"3000000000":{"tier":3000000000,"active":"true"},"3000000001":{"tier":3000000001,"active":false}}}}}}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("JSON = %s", b)
	}

	// 编译并运行真实生成代码，覆盖多级有类型索引的解码。
	_, source, _, _ := runtime.Caller(0)
	moduleRoot := filepath.Clean(filepath.Join(filepath.Dir(source), "../.."))
	goMod := "module excelgentest\n\ngo 1.26.0\n\nrequire github.com/luguanlin1992/quickgame-oss/QuickGameCore v0.0.0\nreplace github.com/luguanlin1992/quickgame-oss/QuickGameCore => " + moduleRoot + "\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0644); err != nil {
		t.Fatal(err)
	}
	test := `package data

import (
  "reflect"
  "testing"
)

func TestLoad(t *testing.T) {
	table, err := LoadRecord("../config/json")
	if err != nil {
		t.Fatal(err)
	}
	record := table[1]
	level := record.Levels[2]
	if record.ID != 1 || record.Name != "样例甲" || record.Weights[7] != 9 || record.Note != "123" || level.Entries[0].Amount != 3 ||
		level.Entries[0].Code != "true" || level.Entries[0].Count != 9007199254740993 ||
		!level.Tiers[3000000000].Active || level.Tiers[3000000001].Active {
		t.Fatalf("decoded %+v", record)
	}
	if _, exists := reflect.TypeOf(record).FieldByName("ClientLabel"); exists {
		t.Fatal("client-only field was generated in Go")
	}
	slots, err := LoadSlot("../config/json")
	if err != nil {
		t.Fatal(err)
	}
	slot := slots[1].UiSlots[2]
	if slot.Entry != 3 {
		t.Fatalf("decoded slot %+v", slot)
	}
	if _, exists := reflect.TypeOf(slot).FieldByName("UiSlot"); exists {
		t.Fatal("client-only index key was generated as a Go row field")
	}
}
`
	if err := os.WriteFile(filepath.Join(root, "generated", "load_test.go"), []byte(test), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "./generated")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated loader: %v\n%s", err, out)
	}
}

func TestGenerateRejectsInvalidCellBeforePublishing(t *testing.T) {
	root, config := project(t)
	workbook(t, filepath.Join(root, "config", "excel", "Record.xlsx"), [][]any{
		{"id", "tags"}, {"int", "arr:str"}, {"", ""}, {"all", "server"}, {"编号", "标签"}, {1, `["正常"][]`},
	})
	err := Generate(config, "both")
	if err == nil || !strings.Contains(err.Error(), "B6") {
		t.Fatalf("expected invalid cell B6, got %v", err)
	}
	for _, path := range []string{"config/json/Record.json", "generated/item_gen.go"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(path))); !os.IsNotExist(err) {
			t.Fatalf("invalid workbook published %s: %v", path, err)
		}
	}
	if err := Generate(config, "go"); err != nil {
		t.Fatalf("schema-only generation failed: %v", err)
	}
}
