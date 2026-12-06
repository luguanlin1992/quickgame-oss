package protocolgen

import (
	"fmt"
	"go/token"
	"path"
	"sort"
	"strconv"
	"strings"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"
)

// Protocol 是已校验的请求响应对；Go 名称来自 protogen，不能用协议字符串猜测。
type Protocol struct {
	ID                                     uint32
	Mode, Description, ResponseDescription string
	Name, RequestGo, ResponseGo            string
	Stateless                              bool // 仅 N 请求的显式承诺，不根据业务函数体推断。
}

// Module 是一个业务 proto 与其 Go 处理包的对应关系。
type Module struct {
	Source, RelativeDir, Package, MessageImport, MessagePackage string
	Protocols                                                   []Protocol
}

type declaration struct {
	id                uint32
	mode, description string
	stateless         bool
}

func parseDeclaration(text string, required bool) (declaration, error) {
	var d declaration
	count := 0
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "@") {
			if line != "@stateless" || d.stateless {
				return d, fmt.Errorf("重复或未知指令 %q", line)
			}
			d.stateless = true
			continue
		}
		// 协议行由十进制数字开头；其余普通注释保留给业务文档。
		if line[0] < '0' || line[0] > '9' {
			continue
		}
		fields := strings.SplitN(line, "_", 3)
		if len(fields) != 3 {
			return d, fmt.Errorf("协议声明应为 协议号_N/R/W_说明")
		}
		id, err := strconv.ParseUint(fields[0], 10, 32)
		if err != nil || id < 1000000 || id > 9999999 || id/1000 < 1000 || id%1000 == 0 {
			return d, fmt.Errorf("协议号必须为 7 位数字：前 4 位为 1000..9999 的模块号，后 3 位为 001..999 的模块内编号")
		}
		if fields[1] != "N" && fields[1] != "R" && fields[1] != "W" {
			return d, fmt.Errorf("非法模式 %q", fields[1])
		}
		if strings.TrimSpace(fields[2]) == "" {
			return d, fmt.Errorf("协议说明不能为空")
		}
		count++
		d.id = uint32(id)
		d.mode = fields[1]
		d.description = fields[2]
	}
	if count > 1 || required && count != 1 {
		return d, fmt.Errorf("每个请求/响应必须恰有一条协议声明")
	}
	if !required && (count != 0 || d.stateless) {
		return d, fmt.Errorf("协议声明只能用于顶层 Request/Response")
	}
	return d, nil
}

func protocolModuleID(id uint32) uint32 { return id / 1000 }
func routeName(n string) bool {
	return strings.HasSuffix(n, "Request") || strings.HasSuffix(n, "Response")
}
func sourceError(m *protogen.Message, err error) error {
	loc := m.Desc.ParentFile().SourceLocations().ByDescriptor(m.Desc)
	return fmt.Errorf("%s:%d %s: %w", m.Desc.ParentFile().Path(), loc.StartLine+1, m.Desc.Name(), err)
}
func rejectNested(m *protogen.Message) error {
	for _, n := range m.Messages {
		if routeName(string(n.Desc.Name())) {
			return sourceError(n, fmt.Errorf("不支持嵌套路由消息"))
		}
		if _, err := parseDeclaration(string(n.Comments.Leading), false); err != nil {
			return sourceError(n, err)
		}
		if err := rejectNested(n); err != nil {
			return err
		}
	}
	return nil
}

// Parse 校验全项目协议后返回稳定排序的模块；导入依赖不自动成为业务路由。
func Parse(set *descriptorpb.FileDescriptorSet, sources []string, c Config) ([]Module, error) {
	plugin, err := (protogen.Options{}).New(&pluginpb.CodeGeneratorRequest{ProtoFile: set.File, FileToGenerate: sources})
	if err != nil {
		return nil, err
	}
	excluded := map[string]bool{}
	for _, s := range c.Exclude {
		excluded[s] = true
	}
	selected := append([]string(nil), sources...)
	sort.Strings(selected)
	ids := map[uint32]string{}
	moduleIDs := map[uint32]string{}
	symbols := map[string]bool{}
	dirs := map[string]bool{}
	var result []Module
	for _, source := range selected {
		if excluded[source] {
			continue
		}
		f := plugin.FilesByPath[source]
		if f == nil {
			return nil, fmt.Errorf("描述符缺少 %s", source)
		}
		rel := strings.TrimSuffix(source, ".proto")
		pkg := path.Base(rel)
		if !validPackage(pkg) || rel == source || dirs[strings.ToLower(rel)] {
			return nil, fmt.Errorf("%s: 非法或重复业务目录", source)
		}
		dirs[strings.ToLower(rel)] = true
		if path.Join(c.Module, c.BusinessDir, rel) == c.StateImport || path.Join(c.BusinessDir, rel) == c.RoutesDir {
			return nil, fmt.Errorf("%s: 业务包与状态/路由包产生循环依赖", source)
		}
		imp := string(f.GoImportPath)
		if !strings.HasPrefix(imp, c.Module+"/gen/") || !validImport(imp) {
			return nil, fmt.Errorf("%s: go_package 必须在 %s/gen/ 下", source, c.Module)
		}
		mod := Module{Source: source, RelativeDir: rel, Package: pkg, MessageImport: imp, MessagePackage: string(f.GoPackageName)}
		var moduleID uint32
		decls := map[string]declaration{}
		messages := map[string]*protogen.Message{}
		for _, m := range f.Messages {
			n := string(m.Desc.Name())
			if err := rejectNested(m); err != nil {
				return nil, err
			}
			d, e := parseDeclaration(string(m.Comments.Leading), routeName(n))
			if e != nil {
				return nil, sourceError(m, e)
			}
			if !routeName(n) {
				continue
			}
			if d.stateless && (!strings.HasSuffix(n, "Request") || d.mode != "N") {
				return nil, sourceError(m, fmt.Errorf("@stateless 仅允许用于 N 请求"))
			}
			decls[n] = d
			messages[n] = m
		}
		for _, m := range f.Messages {
			n := string(m.Desc.Name())
			if !routeName(n) {
				continue
			}
			base := strings.TrimSuffix(n, "Request")
			if strings.HasSuffix(n, "Response") {
				base = strings.TrimSuffix(n, "Response")
			}
			req, resp := messages[base+"Request"], messages[base+"Response"]
			if req == nil || resp == nil {
				return nil, sourceError(m, fmt.Errorf("缺少同文件配对请求或响应"))
			}
			if !strings.HasSuffix(n, "Request") {
				continue
			}
			a, b := decls[n], decls[base+"Response"]
			if a.id != b.id || a.mode != b.mode {
				return nil, sourceError(m, fmt.Errorf("请求响应协议号或模式不一致"))
			}
			if owner, exists := ids[a.id]; exists {
				return nil, sourceError(m, fmt.Errorf("协议号 %d 已属于 %s", a.id, owner))
			}
			if moduleID == 0 {
				moduleID = protocolModuleID(a.id)
			} else if moduleID != protocolModuleID(a.id) {
				return nil, sourceError(m, fmt.Errorf("同一模块内协议号前 4 位必须一致：期望 %04d，实际 %04d", moduleID, protocolModuleID(a.id)))
			}
			if owner, exists := moduleIDs[moduleID]; exists && owner != source {
				return nil, sourceError(m, fmt.Errorf("模块号 %04d 已属于 %s", moduleID, owner))
			}
			moduleIDs[moduleID] = source
			ids[a.id] = source + ":" + n
			goName := strings.TrimSuffix(req.GoIdent.GoName, "Request")
			if !token.IsIdentifier(goName) || !token.IsExported(goName) || goName == "Register" || goName == "Routes" {
				return nil, sourceError(m, fmt.Errorf("非法或保留 handler 名 %q", goName))
			}
			key := imp + ".Command" + goName
			if symbols[key] {
				return nil, sourceError(m, fmt.Errorf("生成常量冲突 %s", key))
			}
			symbols[key] = true
			if a.mode == "W" {
				field := m.Desc.Fields().ByName("operation_id")
				if field == nil || field.Kind() != protoreflect.StringKind || field.Cardinality() == protoreflect.Repeated || field.ContainingOneof() != nil || field.HasOptionalKeyword() {
					return nil, sourceError(m, fmt.Errorf("W 请求必须包含普通单值 string operation_id"))
				}
			}
			mod.Protocols = append(mod.Protocols, Protocol{ID: a.id, Mode: a.mode, Description: a.description, ResponseDescription: b.description, Name: goName, RequestGo: req.GoIdent.GoName, ResponseGo: resp.GoIdent.GoName, Stateless: a.stateless})
		}
		if len(mod.Protocols) == 0 {
			continue
		}
		// 防止常量与已有 protobuf 消息/枚举的 Go 标识冲突。
		for _, p := range mod.Protocols {
			for _, other := range plugin.Files {
				if string(other.GoImportPath) != imp {
					continue
				}
				for _, m := range other.Messages {
					if m.GoIdent.GoName == "Command"+p.Name {
						return nil, fmt.Errorf("%s: 协议常量与消息名冲突", source)
					}
				}
				for _, e := range other.Enums {
					if e.GoIdent.GoName == "Command"+p.Name {
						return nil, fmt.Errorf("%s: 协议常量与枚举名冲突", source)
					}
				}
			}
		}
		sort.Slice(mod.Protocols, func(i, j int) bool { return mod.Protocols[i].ID < mod.Protocols[j].ID })
		result = append(result, mod)
	}
	return result, nil
}
