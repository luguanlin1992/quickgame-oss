package architecture

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// 在临时外部 module 中编译实际生成结果，捕捉 internal 导入和仓库目录假设。
func TestGenerateInExternalModule(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		p := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(cwd, name string, args ...string) []byte {
		t.Helper()
		c := exec.Command(name, args...)
		c.Dir = cwd
		c.Env = append(os.Environ(), "GOWORK=off")
		b, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, e, b)
		}
		return b
	}
	write("go.mod", "module consumer.example/generated\n\ngo 1.26.0\nrequire github.com/luguanlin1992/quickgame-oss/QuickGameCore v0.0.0\nreplace github.com/luguanlin1992/quickgame-oss/QuickGameCore => "+strconv.Quote(root)+"\n")
	write("models.json", `{"models":[{"name":"Settings","version":1,"fields":[{"name":"Value","type":"int64"}]}]}`)
	write("tables.json", `{"tables":[{"name":"Things","key":"ID","fields":[{"name":"ID","type":"int64"}]}]}`)
	write("source/Things.csv", "ID\n1\n")
	for _, tool := range []string{"gamegen", "modelgen"} {
		run(root, "go", "build", "-o", filepath.Join(dir, tool), "./cmd/"+tool)
	}
	modelArgs := []string{"-schema", "models.json", "-out", "gen/models/models_gen.go"}
	tableArgs := []string{"-schema", "tables.json", "-source", "source", "-out", "gen/tables", "-dist", "data.json"}
	run(dir, filepath.Join(dir, "modelgen"), modelArgs...)
	run(dir, filepath.Join(dir, "gamegen"), tableArgs...)
	before, err := os.ReadFile(filepath.Join(dir, "gen/models/models_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	run(dir, filepath.Join(dir, "modelgen"), modelArgs...)
	after, err := os.ReadFile(filepath.Join(dir, "gen/models/models_gen.go"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("non deterministic model output", err)
	}
	run(dir, filepath.Join(dir, "modelgen"), append(modelArgs, "-check")...)
	run(dir, filepath.Join(dir, "gamegen"), append(tableArgs, "-check")...)
	write("generated_test.go", `package generated_test
import("testing";"consumer.example/generated/gen/models";"consumer.example/generated/gen/tables")
func TestGeneratedModels(t *testing.T){c:=models.Components{};c.Settings.Value=9;rows,e:=c.Encode();if e!=nil{t.Fatal(e)};got,e:=models.Decode(rows);if e!=nil||got.Settings.Value!=9{t.Fatalf("roundtrip: %v %v",got,e)};if _,e=tables.Load(tables.Default());e!=nil{t.Fatal(e)}}`)
	run(dir, "go", "test", "-mod=mod", "./...")
	write("source/Things.csv", "ID\n2\n")
	c := exec.Command(filepath.Join(dir, "gamegen"), append(tableArgs, "-check")...)
	c.Dir = dir
	if err := c.Run(); err == nil {
		t.Fatal("stale external tables accepted")
	}
}

// Go 实体生成器必须能在独立业务 module 使用，新增字段无需改注册或存储代码。
func TestGoEntitiesInExternalModule(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(cwd, name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(), "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	write("go.mod", "module consumer.example/entities\n\ngo 1.26.0\nrequire github.com/luguanlin1992/quickgame-oss/QuickGameCore v0.0.0\nreplace github.com/luguanlin1992/quickgame-oss/QuickGameCore => "+strconv.Quote(root)+"\n")
	write("models/record.go", "package models\nimport \"time\"\n//entity:player table=records\ntype Record struct { Name string `json:\"name\"`; Values map[string][]int64 `json:\"values\" db:\"jsonb\"`; Updated time.Time `json:\"updated\"` }\n")
	run(root, "go", "build", "-o", filepath.Join(dir, "modelgen"), "./cmd/modelgen")
	args := []string{"-source", "models", "-migrations", "migrations"}
	run(dir, filepath.Join(dir, "modelgen"), args...)
	run(dir, filepath.Join(dir, "modelgen"), append(args, "-check")...)
	write("entities_test.go", `package consumer_test
import("context";"testing";"consumer.example/entities/models";"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity")
type backend struct{data []byte}
func(b *backend) Load(context.Context,entity.Schema)([]byte,bool,error){return b.data,b.data!=nil,nil}
func(b *backend) Save(_ context.Context,_ entity.Schema,data []byte)error{b.data=append([]byte(nil),data...);return nil}
func TestEntity(t *testing.T){r:=new(entity.Registry);if err:=models.RegisterEntities(r);err!=nil{t.Fatal(err)};b:=new(backend);s:=entity.NewSession(context.Background(),r,b,false);p,err:=entity.Get[models.Record](s);if err!=nil{t.Fatal(err)};p.Name="外部实体";p.Values=map[string][]int64{"x":{9}};if err:=s.Flush();err!=nil{t.Fatal(err)};s.Close();s=entity.NewSession(context.Background(),r,b,false);p,err=entity.Get[models.Record](s);if err!=nil||p.Name!="外部实体"||p.Values["x"][0]!=9{t.Fatal(p,err)}}`)
	run(dir, "go", "test", "-mod=mod", "./...")
}
