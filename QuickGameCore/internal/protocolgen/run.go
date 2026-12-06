package protocolgen

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

func runTool(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	b, e := cmd.CombinedOutput()
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s 执行失败: %w\n%s", name, e, b)
	}
	return b, nil
}

// Run 在临时目录生成并校验全部产物，确认成功后再统一交给发布器。
func Run(ctx context.Context, configPath, protoc string, check bool) error {
	l, e := loadExecutionLayout(configPath)
	if e != nil {
		return e
	}
	if protoc != "" {
		l.protoc = protoc
	}
	if strings.ContainsAny(l.protoc, `/\\`) && !filepath.IsAbs(l.protoc) {
		l.protoc, e = filepath.Abs(l.protoc)
		if e != nil {
			return e
		}
	}
	sources, e := Discover(l.root, l.config)
	if e != nil {
		return e
	}
	for _, tool := range []struct{ name, want string }{{l.protoc, l.protocVersion}, {l.goPlugin, l.goVersion}} {
		if tool.want == "" {
			continue
		}
		b, err := runTool(ctx, l.root, tool.name, "--version")
		if err != nil {
			return err
		}
		got := strings.TrimSpace(string(b))
		if got != tool.want {
			return fmt.Errorf("需要 %s，实际为 %s", tool.want, got)
		}
	}
	goPlugin, e := exec.LookPath(l.goPlugin)
	if e != nil {
		return fmt.Errorf("protoc_gen_go: %w", e)
	}
	esPlugin := ""
	if l.esPlugin != "" {
		esPlugin, e = exec.LookPath(l.esPlugin)
		if e != nil {
			return fmt.Errorf("protoc_gen_es: %w", e)
		}
	}
	tmp, e := os.MkdirTemp("", "protocolgen-*")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	descriptor := filepath.Join(tmp, "protocol.pb")
	args := []string{"--proto_path=.", "--descriptor_set_out=" + descriptor, "--include_imports", "--include_source_info"}
	args = append(args, sources...)
	if _, e = runTool(ctx, l.proto, l.protoc, args...); e != nil {
		return e
	}
	b, e := os.ReadFile(descriptor)
	if e != nil {
		return e
	}
	set := new(descriptorpb.FileDescriptorSet)
	if e = proto.Unmarshal(b, set); e != nil {
		return e
	}
	modules, e := Parse(set, sources, l.config)
	if e != nil {
		return e
	}
	outputs, e := Render(l.config, modules)
	if e != nil {
		return e
	}
	handlers, e := PlanHandlers(l.server, l.config, modules)
	if e != nil {
		return e
	}
	outputs = append(outputs, handlers...)
	generated := filepath.Join(tmp, "generated")
	if e = os.Mkdir(generated, 0755); e != nil {
		return e
	}
	args = []string{"--proto_path=.", "--plugin=protoc-gen-go=" + goPlugin, "--go_out=" + generated, "--go_opt=module=" + l.config.Module}
	if esPlugin != "" {
		ts := filepath.Join(tmp, "ts")
		if e = os.Mkdir(ts, 0755); e != nil {
			return e
		}
		args = append(args, "--plugin=protoc-gen-es="+esPlugin, "--es_out="+ts, "--es_opt=target=ts")
	}
	args = append(args, sources...)
	if _, e = runTool(ctx, l.proto, l.protoc, args...); e != nil {
		return e
	}
	goFiles, e := collectGenerated(generated, "gen/", ".pb.go")
	if e != nil {
		return e
	}
	serverRel, _ := filepath.Rel(l.root, l.server)
	for i := range outputs {
		outputs[i].Path = filepath.ToSlash(filepath.Join(serverRel, outputs[i].Path))
	}
	for _, o := range goFiles {
		o.Path = filepath.ToSlash(filepath.Join(serverRel, o.Path))
		outputs = append(outputs, o)
	}
	if esPlugin != "" {
		esFiles, e := collectGenerated(filepath.Join(tmp, "ts"), "", "_pb.ts")
		if e != nil {
			return e
		}
		commands, e := clientCommands(modules)
		if e != nil {
			return e
		}
		esFiles = append(esFiles, Output{Path: "commands.ts", Data: commands})
		clientRel, _ := filepath.Rel(l.root, l.client)
		for _, o := range esFiles {
			o.Path = filepath.ToSlash(filepath.Join(clientRel, o.Path))
			outputs = append(outputs, o)
		}
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	return PublishWithManifest(l.root, outputs, check, l.manifest)
}

func collectGenerated(dir, prefix, suffix string) ([]Output, error) {
	var files []Output
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, e := filepath.Rel(dir, p)
		if e != nil {
			return e
		}
		rel = filepath.ToSlash(rel)
		if !strings.HasPrefix(rel, prefix) || !strings.HasSuffix(rel, suffix) {
			return fmt.Errorf("生成工具返回意外文件: %s", rel)
		}
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		files = append(files, Output{Path: rel, Data: b})
		return nil
	})
	return files, err
}
func clientCommands(modules []Module) ([]byte, error) {
	var b strings.Builder
	b.WriteString(generatedHeader)
	seen := map[string]bool{}
	for _, m := range sortedModules(modules) {
		for _, p := range m.Protocols {
			if seen[p.Name] {
				return nil, fmt.Errorf("客户端命令名重复: %s", p.Name)
			}
			seen[p.Name] = true
			fmt.Fprintf(&b, "export const Command%s = %d;\n", p.Name, p.ID)
		}
	}
	return []byte(b.String()), nil
}
