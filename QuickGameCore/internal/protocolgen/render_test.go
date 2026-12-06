package protocolgen

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"testing"
)

func renderFixture() []Module {
	return []Module{{Source: "a.proto", RelativeDir: "a", Package: "a", MessageImport: "test.local/game/gen/api", MessagePackage: "api", Protocols: []Protocol{
		{ID: 100, Mode: "N", Name: "Add", RequestGo: "AddRequest", ResponseGo: "AddResponse"},
		{ID: 101, Mode: "R", Name: "Read", RequestGo: "ReadRequest", ResponseGo: "ReadResponse"},
		{ID: 102, Mode: "W", Name: "Write", RequestGo: "WriteRequest", ResponseGo: "WriteResponse"},
		{ID: 103, Mode: "N", Stateless: true, Name: "Ping", RequestGo: "PingRequest", ResponseGo: "PingResponse"},
	}}}
}
func TestRenderRegistration(t *testing.T) {
	out, e := Render(testConfig(), renderFixture())
	if e != nil {
		t.Fatal(e)
	}
	var calls []string
	for _, o := range out {
		f, e := parser.ParseFile(token.NewFileSet(), o.Path, o.Data, 0)
		if e != nil {
			t.Fatal(e)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if s, ok := c.Fun.(*ast.SelectorExpr); ok {
					if id, ok := s.X.(*ast.Ident); ok && id.Name == "dispatch" {
						calls = append(calls, s.Sel.Name)
					}
				}
			}
			return true
		})
	}
	if !reflect.DeepEqual(calls, []string{"Register", "RegisterRead", "RegisterWrite", "RegisterStateless"}) {
		t.Fatalf("calls %v", calls)
	}
}
func TestRenderRoutes(t *testing.T) {
	ms := renderFixture()
	m := ms[0]
	m.RelativeDir = "b"
	m.Package = "b"
	m.Protocols = []Protocol{{ID: 200, Mode: "N", Name: "Other", RequestGo: "OtherRequest", ResponseGo: "OtherResponse"}}
	ms = append(ms, m)
	a, e := Render(testConfig(), ms)
	if e != nil {
		t.Fatal(e)
	}
	b, e := Render(testConfig(), []Module{ms[1], ms[0]})
	if e != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("non-deterministic", e)
	}
	count := 0
	for _, o := range a {
		if o.Path == "gen/api/commands_gen.go" {
			count++
			if !bytes.Contains(o.Data, []byte("CommandOther")) {
				t.Fatal("merged constant missing")
			}
		}
	}
	if count != 1 {
		t.Fatal("constant files", count)
	}
}

func TestRenderCommandConstantsSortedByID(t *testing.T) {
	ms := renderFixture()
	ms[0].Protocols = []Protocol{
		{ID: 30, Mode: "N", Name: "Third", RequestGo: "ThirdRequest", ResponseGo: "ThirdResponse"},
		{ID: 10, Mode: "N", Name: "First", RequestGo: "FirstRequest", ResponseGo: "FirstResponse"},
		{ID: 20, Mode: "N", Name: "Second", RequestGo: "SecondRequest", ResponseGo: "SecondResponse"},
	}
	out, err := Render(testConfig(), ms)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range out {
		if o.Path != "gen/api/commands_gen.go" {
			continue
		}
		first := bytes.Index(o.Data, []byte("const CommandFirst uint32 = 10"))
		second := bytes.Index(o.Data, []byte("const CommandSecond uint32 = 20"))
		third := bytes.Index(o.Data, []byte("const CommandThird uint32 = 30"))
		if first < 0 || second < first || third < second {
			t.Fatalf("command constants are not sorted by ID:\n%s", o.Data)
		}
		return
	}
	t.Fatal("command constants file missing")
}

func TestRenderRejectsDuplicateCommandIDs(t *testing.T) {
	ms := renderFixture()
	ms[0].Protocols = []Protocol{
		{ID: 10, Mode: "N", Name: "First", RequestGo: "FirstRequest", ResponseGo: "FirstResponse"},
		{ID: 10, Mode: "N", Name: "Second", RequestGo: "SecondRequest", ResponseGo: "SecondResponse"},
	}
	if _, err := Render(testConfig(), ms); err == nil {
		t.Fatal("Render accepted duplicate command IDs")
	}
}

func TestPlanHandlers(t *testing.T) {
	ms := renderFixture()
	ms[0].Protocols = ms[0].Protocols[:1]
	for _, tc := range []struct {
		name, file, body string
		count            int
		fail             bool
	}{
		{"missing", "", "", 1, false},
		{"exists", "handler.go", "package a\nfunc Add(){}", 0, false},
		{"test only", "handler_test.go", "package a\nfunc Add(){}", 1, false},
		{"method", "handler.go", "package a\ntype T struct{}\nfunc (T) Add(){}", 1, false},
		{"build tagged", "handler.go", "//go:build custom\n\npackage a\nfunc Add(){}", 0, true},
		{"build tab", "handler.go", "//go:build\tcustom\n\npackage a\nfunc Add(){}", 0, true},
		{"legacy build", "handler.go", "//+build custom\n\npackage a\nfunc Add(){}", 0, true},
		{"cgo", "handler.go", "package a\nimport \"C\"\nfunc Add(){}", 0, true},
		{"os suffix", "handler_linux.go", "package a\nfunc Add(){}", 0, true},
		{"syntax", "handler.go", "package a\nfunc Add(", 0, true},
		{"wrong package", "handler.go", "package other\nfunc Add(){}", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.file != "" {
				put(t, root, "internal/game/a/"+tc.file, tc.body)
			}
			out, e := PlanHandlers(root, testConfig(), ms)
			if (e != nil) != tc.fail || !tc.fail && len(out) != tc.count {
				t.Fatalf("%v %v", out, e)
			}
			if len(out) > 0 && (!out[0].CreateOnly || out[0].Path != "internal/game/a/add_handler.go") {
				t.Fatalf("%+v", out[0])
			}
		})
	}
}
