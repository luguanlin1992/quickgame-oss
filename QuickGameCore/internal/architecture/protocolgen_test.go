package architecture

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/internal/protocolgen"
)

// 真实编译和执行独立 module 的生成结果，捕捉错误类型配对、模式与框架源码路径依赖。
func TestProtocolGenerateInExternalModule(t *testing.T) {
	for _, tool := range []struct{ name, want string }{{"protoc", "libprotoc 35.0"}, {"protoc-gen-go", "protoc-gen-go v1.36.6"}} {
		b, e := exec.Command(tool.name, "--version").CombinedOutput()
		if e != nil || strings.TrimSpace(string(b)) != tool.want {
			t.Skipf("需要 %s: %s %v", tool.want, b, e)
		}
	}
	framework, e := filepath.Abs("../..")
	if e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(t.TempDir(), "external game")
	if e = os.MkdirAll(root, 0755); e != nil {
		t.Fatal(e)
	}
	write := func(name, data string) {
		t.Helper()
		p := filepath.Join(root, name)
		if e := os.MkdirAll(filepath.Dir(p), 0755); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(data), 0644); e != nil {
			t.Fatal(e)
		}
	}
	write("go.mod", "module consumer.example/protocol\n\ngo 1.26.0\nrequire github.com/luguanlin1992/quickgame-oss/QuickGameCore v0.0.0\nreplace github.com/luguanlin1992/quickgame-oss/QuickGameCore => "+strconv.Quote(framework)+"\n")
	cfg := protocolgen.Config{ProtoRoot: "api", Module: "consumer.example/protocol", StateImport: "consumer.example/protocol/state", StateType: "Player", BusinessDir: "game", RoutesDir: "game", RoutesPackage: "game", Exclude: []string{"common.proto"}}
	b, _ := json.Marshal(cfg)
	write("protocolgen.json", string(b))
	write("state/state.go", "package state\ntype Player struct{}")
	header := "syntax = \"proto3\";\npackage api;\noption go_package = \"consumer.example/protocol/gen/api;api\";\n"
	write("api/common.proto", header+"message Item { int64 value = 1; }\nmessage AuxiliaryRequest {}\n")
	write("api/ops.proto", header+`import "common.proto";
// 1001001_N_空响应
message EmptyRequest { Item item = 1; }
// 1001001_N_空响应
message EmptyResponse {}
// 1001002_R_读取
message ReadRequest {}
// 1001002_R_读取
message ReadResponse {}
// 1001003_W_写入
message WriteRequest { string operation_id = 1; }
// 1001003_W_写入
message WriteResponse {}
// 1001004_N_无状态
// @stateless
message PingRequest {}
// 1001004_N_无状态
message PingResponse {}
`)
	config := filepath.Join(root, "protocolgen.json")
	generate := func(check bool) {
		t.Helper()
		if e := protocolgen.Run(context.Background(), config, "protoc", check); e != nil {
			t.Fatal(e)
		}
	}
	goTest := func(wantOK bool) {
		t.Helper()
		cmd := exec.Command("go", "test", "-mod=mod", "./...")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GOWORK=off")
		out, e := cmd.CombinedOutput()
		if (e == nil) != wantOK {
			t.Fatalf("go test: %v\n%s", e, out)
		}
	}
	generate(false)
	goTest(true)
	handler := func(name, body, resp string) string {
		return "package ops\nimport(\"context\";\"consumer.example/protocol/state\";\"consumer.example/protocol/gen/api\")\nfunc " + name + "(context.Context,*state.Player,*api." + name + "Request)(*api." + resp + ",error){" + body + "}\n"
	}
	empty := handler("Empty", "return &api.EmptyResponse{},nil", "EmptyResponse")
	write("game/ops/empty_handler.go", empty)
	write("game/ops/ping_handler.go", handler("Ping", "return nil,nil", "PingResponse"))
	generate(false)
	generate(true)
	got, _ := os.ReadFile(filepath.Join(root, "game/ops/empty_handler.go"))
	if string(got) != empty {
		t.Fatal("business overwritten")
	}
	write("game/routes_test.go", `package game
import("context";"errors";"testing";"consumer.example/protocol/gen/api";"consumer.example/protocol/state";"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch";"google.golang.org/protobuf/proto")
func TestGeneratedRoutes(t *testing.T){
r,e:=Routes();if e!=nil{t.Fatal(e)};r.Freeze()
body,e:=proto.Marshal(&api.WriteRequest{OperationId:"operation-123"});if e!=nil{t.Fatal(e)}
for _,x:=range []struct{id uint32;mode dispatch.Mode;retains bool}{{1001001,dispatch.Transient,true},{1001002,dispatch.Read,false},{1001003,dispatch.Write,false},{1001004,dispatch.Transient,false}}{var b []byte;if x.id==1001003{b=body};p,e:=r.Prepare(x.id,b);if e!=nil||p.Mode!=x.mode||p.RetainsState!=x.retains{t.Fatalf("%d: %+v %v",x.id,p,e)};if x.id==1001003&&p.OperationID!="operation-123"{t.Fatal("id lost")}}
if b,e:=r.Execute(context.Background(),new(state.Player),1001001,nil);e!=nil||len(b)!=0{t.Fatalf("empty response %x %v",b,e)}
if _,e:=r.Execute(context.Background(),new(state.Player),1001004,nil);!errors.Is(e,dispatch.ErrInvalidResponse){t.Fatalf("nil response %v",e)}
}`)
	goTest(true)
	write("game/ops/empty_handler.go", handler("Empty", "return &api.ReadResponse{},nil", "ReadResponse"))
	generate(false)
	goTest(false)
	write("game/ops/empty_handler.go", empty)
	write("api/extra.proto", header+"// 1002001_N_新增\nmessage ExtraRequest {}\n// 1002001_N_新增\nmessage ExtraResponse {}\n")
	if e = protocolgen.Run(context.Background(), config, "protoc", true); e == nil {
		t.Fatal("stale check accepted")
	}
	if _, e = os.Stat(filepath.Join(root, "game/extra")); !os.IsNotExist(e) {
		t.Fatal("check wrote skeleton")
	}
	generate(false)
	goTest(true)
	// 删除整个模块的协议后，仅检查生成文件清理；遗留业务函数由开发者自行处理。
	write("api/extra.proto", header+"message Legacy {}\n")
	generate(false)
	if _, e = os.Stat(filepath.Join(root, "game/extra/register_gen.go")); !os.IsNotExist(e) {
		t.Fatal("obsolete registration kept")
	}
	if _, e = os.Stat(filepath.Join(root, "game/extra/extra_handler.go")); e != nil {
		t.Fatal("handwritten file deleted", e)
	}
	generate(true)
}
