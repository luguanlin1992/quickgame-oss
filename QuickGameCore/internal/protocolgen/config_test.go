package protocolgen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func put(t *testing.T, root, name, data string) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}
func testConfig() Config {
	return Config{ProtoRoot: "api", Module: "test.local/game", StateImport: "test.local/game/internal/state", StateType: "Player", BusinessDir: "internal/game", RoutesDir: "internal/game", RoutesPackage: "game"}
}
func configFile(t *testing.T, c Config) (string, string) {
	t.Helper()
	root := t.TempDir()
	put(t, root, "go.mod", "module test.local/game\n\ngo 1.26.0\n")
	b, e := json.Marshal(c)
	if e != nil {
		t.Fatal(e)
	}
	put(t, root, "protocolgen.json", string(b))
	return root, filepath.Join(root, "protocolgen.json")
}
func TestLoadConfig(t *testing.T) {
	root, p := configFile(t, testConfig())
	root, _ = filepath.EvalSymlinks(root)
	c, r, e := LoadConfig(p)
	if e != nil || r != root || c.Module != "test.local/game" {
		t.Fatalf("%+v %s %v", c, r, e)
	}
	for _, tc := range []struct {
		name   string
		change func(*Config)
	}{
		{"module", func(c *Config) { c.Module = "wrong" }}, {"identifier", func(c *Config) { c.StateType = "[]Player" }},
		{"absolute", func(c *Config) { c.BusinessDir = "/tmp/out" }}, {"escape", func(c *Config) { c.ProtoRoot = "../api" }},
		{"cycle", func(c *Config) { c.StateImport = c.Module + "/" + c.RoutesDir }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testConfig()
			tc.change(&c)
			_, p := configFile(t, c)
			if _, _, e := LoadConfig(p); e == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
	put(t, root, "protocolgen.json", `{"unknown":true}`)
	if _, _, e := LoadConfig(p); e == nil {
		t.Fatal("unknown field accepted")
	}
	_, p = configFile(t, testConfig())
	root = filepath.Dir(p)
	if e := os.Symlink(t.TempDir(), filepath.Join(root, "api")); e != nil {
		t.Fatal(e)
	}
	if _, _, e := LoadConfig(p); e == nil {
		t.Fatal("symlink accepted")
	}
}
func TestDiscover(t *testing.T) {
	c := testConfig()
	root := t.TempDir()
	put(t, root, "api/z.proto", "")
	put(t, root, "api/a/x.proto", "")
	got, e := Discover(root, c)
	if e != nil || !reflect.DeepEqual(got, []string{"a/x.proto", "z.proto"}) {
		t.Fatalf("%v %v", got, e)
	}
	c.Exclude = []string{"missing.proto"}
	if _, e := Discover(root, c); e == nil {
		t.Fatal("missing exclusion")
	}
	c.Exclude = []string{"z.proto", "z.proto"}
	if _, e := Discover(root, c); e == nil {
		t.Fatal("duplicate exclusion")
	}
	c.Exclude = nil
	if e := os.Symlink(t.TempDir(), filepath.Join(root, "api/link")); e != nil {
		t.Fatal(e)
	}
	if _, e := Discover(root, c); e == nil {
		t.Fatal("symlink scan allowed")
	}
	empty := t.TempDir()
	if e := os.Mkdir(filepath.Join(empty, "api"), 0755); e != nil {
		t.Fatal(e)
	}
	if _, e := Discover(empty, c); e == nil {
		t.Fatal("empty root accepted")
	}
}

func TestDiscoverRejectsFlagFilename(t *testing.T) {
	for _, filename := range []string{"--descriptor_set_out=clobber.proto", "@arguments.proto"} {
		t.Run(filename, func(t *testing.T) {
			root := t.TempDir()
			put(t, root, filepath.Join("api", filename), "")
			if _, e := Discover(root, testConfig()); e == nil {
				t.Fatal("proto 文件名不能成为 protoc 命令行参数")
			}
		})
	}
}

func TestLoadSplitProjectLayoutAndManifest(t *testing.T) {
	root := t.TempDir()
	put(t, root, "server/go.mod", "module test.local/game\n")
	put(t, root, "proto/proto/a.proto", `syntax = "proto3";`)
	name := filepath.Join(root, "proto", "protocolgen.json")
	put(t, root, "proto/protocolgen.json", `{"project_root":"..","proto_root":"proto","server_dir":"server","client_dir":"client/generated","module":"test.local/game","state_import":"test.local/game/internal/game/state","state_type":"Player","business_dir":"internal/game","routes_dir":"internal/game","routes_package":"game","protoc":"tools/protoc","protoc_gen_go":"tools/protoc-gen-go","protoc_gen_es":"client/node_modules/.bin/protoc-gen-es","protoc_version":"libprotoc 36.2","manifest":"proto/.protocolgen-manifest.json"}`)
	layout, err := loadExecutionLayout(name)
	root, _ = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	base, _ := filepath.EvalSymlinks(filepath.Dir(name))
	if layout.root != root || layout.proto != filepath.Join(root, "proto", "proto") || layout.server != filepath.Join(root, "server") || layout.manifest != "proto/.protocolgen-manifest.json" || layout.protoc != filepath.Join(base, "tools", "protoc") {
		t.Fatalf("布局解析错误: %+v", layout)
	}
}

func TestSplitLayoutRejectsProtoAndConfigSymlinks(t *testing.T) {
	root := t.TempDir()
	put(t, root, "server/go.mod", "module test.local/game\n")
	put(t, root, "real/a.proto", `syntax = "proto3";`)
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	config := `{"project_root":".","proto_root":"linked","server_dir":"server","module":"test.local/game","state_import":"test.local/game/internal/state","state_type":"Player","business_dir":"internal/game","routes_dir":"internal/game","routes_package":"game"}`
	put(t, root, "protocolgen.json", config)
	if _, err := loadExecutionLayout(filepath.Join(root, "protocolgen.json")); err == nil {
		t.Fatal("proto_root 符号链接被接受")
	}
	if err := os.Symlink(filepath.Join(root, "protocolgen.json"), filepath.Join(root, "linked-config.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadExecutionLayout(filepath.Join(root, "linked-config.json")); err == nil {
		t.Fatal("配置文件符号链接被接受")
	}
}
