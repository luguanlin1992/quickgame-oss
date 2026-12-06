package configgen

import (
	"bytes"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"
	"github.com/xuri/excelize/v2"
)

const schemaText = `{"tables":[{"name":"Records","key":"ID","fields":[{"name":"ID","type":"int64","min":1},{"name":"Name","type":"string","required":true},{"name":"Enabled","type":"bool"}]}]}`

func TestGenerateCSVAndStableCode(t *testing.T) {
	s, err := gamedata.DecodeSchema([]byte(schemaText))
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{"Records.csv": {Data: []byte("\xef\xbb\xbfID,Name,Enabled\n9007199254740993,测试,true\n")}}
	code, data, err := Generate(s, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "tables_gen.go", code, parser.AllErrors); err != nil {
		t.Fatal(err)
	}
	if _, err := gamedata.Parse(s, data); err != nil {
		t.Fatal(err)
	}
	again, againData, err := Generate(s, files)
	if err != nil || !bytes.Equal(code, again) || !bytes.Equal(data, againData) {
		t.Fatal("generation is not deterministic", err)
	}
	for _, csv := range []string{"ID,Name,Enabled\nabc,测试,true\n", "ID,ID,Enabled\n1,测试,true\n", "ID,Name\n1,测试\n", "ID,Name,Enabled\n1,测试,nope\n"} {
		files["Records.csv"] = &fstest.MapFile{Data: []byte(csv)}
		if _, _, err := Generate(s, files); err == nil || !strings.Contains(err.Error(), "Records.csv") {
			t.Fatalf("missing file context: %v", err)
		}
	}
}

func TestGenerateExcelStrictValidationAndNumericParsing(t *testing.T) {
	dir := t.TempDir()
	schema, err := gamedata.DecodeSchema([]byte(`{"tables":[{"name":"Records","key":"ID","fields":[{"name":"ID","type":"int64","min":1},{"name":"Name","type":"string","required":true}]},{"name":"Links","key":"ID","fields":[{"name":"ID","type":"int64","min":1},{"name":"RecordID","type":"int64","ref":"Records"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, rows [][]any) {
		t.Helper()
		book := excelize.NewFile()
		for r, row := range rows {
			for c, value := range row {
				cell, _ := excelize.CoordinatesToCellName(c+1, r+1)
				if err := book.SetCellValue("Sheet1", cell, value); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := book.SaveAs(filepath.Join(dir, name+".xlsx")); err != nil {
			t.Fatal(err)
		}
		_ = book.Close()
	}
	const largeID = "9007199254740993"
	write("Records", [][]any{{"ID", "Name"}, {"long", "str"}, {"", ""}, {"", ""}, {"key", ""}, {largeID, "样例记录"}})
	write("Links", [][]any{{"ID", "RecordID"}, {"long", "long"}, {"", ""}, {"", ""}, {"key", ""}, {1, largeID}})
	_, data, err := GenerateExcel(schema, dir)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := gamedata.Parse(schema, data)
	if err != nil {
		t.Fatal(err)
	}
	if string(pkg.Tables["Records"][0]["ID"]) != largeID {
		t.Fatalf("unexpected integer: %s", pkg.Tables["Records"][0]["ID"])
	}
	write("Records", [][]any{{"ID", "Name"}, {"long", "str"}, {"", ""}, {"", ""}, {"key", ""}, {1.9, "样例记录"}})
	if _, _, err := GenerateExcel(schema, dir); err == nil {
		t.Fatal("fractional integer cell accepted")
	}
	for _, tc := range []struct {
		name string
		rows [][]any
		want string
	}{
		{"Records", [][]any{{"ID", "Name"}, {"long", "str"}, {"", ""}, {"", ""}, {"key", ""}, {1, "A"}, {"", ""}, {1, "B"}}, "Records.xlsx line 8 column 1 field ID: Records row 2 field ID: duplicate key"},
		{"Records", [][]any{{"ID", "Name"}, {"long", "str"}, {"", ""}, {"", ""}, {"key", ""}, {1, "A", "unexpected"}}, "outside schema columns"},
		{"Links", [][]any{{"ID", "RecordID"}, {"long", "long"}, {"", ""}, {"", ""}, {"key", ""}, {2, 99}}, "missing reference"},
	} {
		// 先恢复通过校验的另一张表，单独验证当前损坏表。
		if tc.name == "Records" {
			write("Links", [][]any{{"ID", "RecordID"}, {"long", "long"}, {"", ""}, {"", ""}, {"key", ""}, {1, 1}})
		} else {
			write("Records", [][]any{{"ID", "Name"}, {"long", "str"}, {"", ""}, {"", ""}, {"key", ""}, {1, "样例记录"}})
		}
		write(tc.name, tc.rows)
		if _, _, err := GenerateExcel(schema, dir); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("got %v, want %q", err, tc.want)
		}
	}
}

func TestSemanticErrorsReportPhysicalCSVLocation(t *testing.T) {
	schema, err := gamedata.DecodeSchema([]byte(schemaText))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		csv  string
		want string
	}{
		{"ID,Name,Enabled\n1,\"多行\n名称\",true\n\n0,第二行,true\n", "Records.csv line 5 column 1 field ID"},
		{"ID,Name,Enabled\n1,\"多行\n名称\",true\n\n1,重复,true\n", "Records.csv line 5 column 1 field ID"},
	} {
		_, _, err := Generate(schema, fstest.MapFS{"Records.csv": {Data: []byte(tt.csv)}})
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Fatalf("got %v want %s", err, tt.want)
		}
	}
}
