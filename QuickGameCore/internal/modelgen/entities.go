package modelgen

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
)

// EntityModel 是 Go 源码解析结果；快照只记录持久列契约，不替代业务源码。
type EntityModel struct {
	Name   string        `json:"name"`
	Schema entity.Schema `json:"schema"`
}

// ParseEntities 读取同一目录的非生成 Go 文件。实体声明采用
// //entity:player table=稳定表名；顶层字段必须提供无选项的 json 标签。
func ParseEntities(dir string) (string, []EntityModel, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, err
	}
	var pkg string
	var models []EntityModel
	tables := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "_gen.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.ParseComments)
		if err != nil {
			return "", nil, err
		}
		if pkg != "" && pkg != f.Name.Name {
			return "", nil, fmt.Errorf("multiple packages in entity directory")
		}
		pkg = f.Name.Name
		for _, decl := range f.Decls {
			g, ok := decl.(*ast.GenDecl)
			if !ok || g.Tok != token.TYPE {
				continue
			}
			for _, spec := range g.Specs {
				ts := spec.(*ast.TypeSpec)
				doc := ts.Doc
				if doc == nil {
					doc = g.Doc
				}
				table := ""
				if doc != nil {
					for _, c := range doc.List {
						if !strings.HasPrefix(c.Text, "//entity:") {
							continue
						}
						parts := strings.Fields(strings.TrimPrefix(c.Text, "//"))
						if len(parts) != 2 || parts[0] != "entity:player" || !strings.HasPrefix(parts[1], "table=") || table != "" {
							return "", nil, fmt.Errorf("invalid entity annotation on %s", ts.Name.Name)
						}
						table = strings.TrimPrefix(parts[1], "table=")
					}
				}
				if table == "" {
					continue
				}
				if tables[table] || !ast.IsExported(ts.Name.Name) || ts.Assign.IsValid() || ts.TypeParams != nil {
					return "", nil, fmt.Errorf("invalid or duplicate entity %s", ts.Name.Name)
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok {
					return "", nil, fmt.Errorf("entity must be a struct")
				}
				m := EntityModel{Name: ts.Name.Name, Schema: entity.Schema{Table: table}}
				for _, field := range st.Fields.List {
					if len(field.Names) != 1 || field.Tag == nil {
						return "", nil, fmt.Errorf("%s: fields must be named separately and have json tags", m.Name)
					}
					tagText, err := strconv.Unquote(field.Tag.Value)
					if err != nil {
						return "", nil, err
					}
					tag := reflect.StructTag(tagText)
					if tag.Get("json") == "-" && tag.Get("db") == "-" {
						continue
					}
					if !ast.IsExported(field.Names[0].Name) {
						return "", nil, fmt.Errorf("entity fields must be exported")
					}
					kind, err := sqlType(field.Type, tag.Get("db"), f)
					if err != nil {
						return "", nil, fmt.Errorf("%s.%s: %w", m.Name, field.Names[0].Name, err)
					}
					goType := ""
					if kind == "timestamptz" {
						goType = "time.Time"
					} else if kind != "jsonb" {
						goType = field.Type.(*ast.Ident).Name
					}
					m.Schema.Fields = append(m.Schema.Fields, entity.Field{GoName: field.Names[0].Name, Column: tag.Get("json"), Type: kind, GoType: goType})
				}
				if err := m.Schema.Validate(); err != nil {
					return "", nil, err
				}
				// 排序消除源码字段顺序对迁移快照和生成 SQL 的影响。
				sort.Slice(m.Schema.Fields, func(i, j int) bool { return m.Schema.Fields[i].Column < m.Schema.Fields[j].Column })
				models = append(models, m)
				tables[table] = true
			}
		}
	}
	if pkg == "" || len(models) == 0 {
		return "", nil, fmt.Errorf("no //entity:player structs in %s", dir)
	}
	sort.Slice(models, func(i, j int) bool { return models[i].Schema.Table < models[j].Schema.Table })
	return pkg, models, nil
}

func sqlType(expr ast.Expr, tag string, file *ast.File) (string, error) {
	if tag == "jsonb" {
		switch expr.(type) {
		case *ast.MapType, *ast.ArrayType, *ast.StructType, *ast.Ident, *ast.SelectorExpr, *ast.StarExpr:
			return "jsonb", nil
		}
		return "", fmt.Errorf("unsupported JSONB type")
	}
	if tag != "" {
		return "", fmt.Errorf("unsupported db tag %q", tag)
	}
	if id, ok := expr.(*ast.Ident); ok {
		switch id.Name {
		case "string":
			return "text", nil
		case "bool":
			return "boolean", nil
		case "int", "int8", "int16", "int32", "int64":
			return "bigint", nil
		case "float32", "float64":
			return "double precision", nil
		}
	}
	if sel, ok := expr.(*ast.SelectorExpr); ok && sel.Sel.Name == "Time" {
		if id, ok := sel.X.(*ast.Ident); ok {
			for _, imp := range file.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				alias := "time"
				if imp.Name != nil {
					alias = imp.Name.Name
				}
				if path == "time" && id.Name == alias {
					return "timestamptz", nil
				}
			}
		}
	}
	return "", fmt.Errorf("unsupported scalar type; complex fields require db:\"jsonb\"")
}

// GenerateEntities 生成同包注册函数，业务类型本身始终由开发者维护。
func GenerateEntities(pkg string, models []EntityModel) ([]byte, error) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by modelgen. DO NOT EDIT.\npackage %s\nimport \"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity\"\n", pkg)
	b.WriteString("// RegisterEntities 注册本包所有玩家实体；类型或映射不一致时返回错误。\nfunc RegisterEntities(r *entity.Registry) error {\n")
	for _, m := range models {
		fmt.Fprintf(&b, "if err:=entity.Register[%s](r,entity.Schema{Table:%q,Fields:[]entity.Field{\n", m.Name, m.Schema.Table)
		for _, f := range m.Schema.Fields {
			fmt.Fprintf(&b, "{GoName:%q,Column:%q,Type:%q,GoType:%q},\n", f.GoName, f.Column, f.Type, f.GoType)
		}
		b.WriteString("}});err!=nil{return err}\n")
	}
	b.WriteString("return nil\n}\n")
	return format.Source(b.Bytes())
}

// EntityMigration 只生成新增表/列；删除、列类型变化必须走显式的数据迁移设计。
// Go 类型或字段改名但保留持久列名不改变数据库契约。
func EntityMigration(old, next []EntityModel) (string, error) {
	previous := map[string]entity.Schema{}
	current := map[string]entity.Schema{}
	for _, m := range old {
		if err := m.Schema.Validate(); err != nil {
			return "", err
		}
		previous[m.Schema.Table] = m.Schema
	}
	for _, m := range next {
		if err := m.Schema.Validate(); err != nil {
			return "", err
		}
		current[m.Schema.Table] = m.Schema
	}
	for table, before := range previous {
		after, ok := current[table]
		if !ok {
			return "", fmt.Errorf("entity table %s removed/renamed: explicit migration required", table)
		}
		fields := map[string]entity.Field{}
		for _, f := range after.Fields {
			fields[f.Column] = f
		}
		for _, f := range before.Fields {
			if fields[f.Column].Type != f.Type || (f.GoType != "" && fields[f.Column].GoType != f.GoType) {
				return "", fmt.Errorf("column %s.%s removed/renamed/type changed: explicit migration required", table, f.Column)
			}
		}
	}
	var b strings.Builder
	for _, m := range next {
		s := m.Schema
		before, exists := previous[s.Table]
		if !exists {
			fmt.Fprintf(&b, "CREATE TABLE \"%s\" (\n realm_id bigint NOT NULL,\n player_id bigint NOT NULL,\n", s.Table)
			for _, f := range s.Fields {
				d, _ := entity.DefaultSQL(f.Type)
				fmt.Fprintf(&b, " \"%s\" %s NOT NULL DEFAULT %s,\n", f.Column, f.Type, d)
			}
			b.WriteString(" PRIMARY KEY (realm_id,player_id),\n FOREIGN KEY (realm_id,player_id) REFERENCES game_players(realm_id,player_id)\n);\n")
		} else {
			columns := map[string]bool{}
			for _, f := range before.Fields {
				columns[f.Column] = true
			}
			for _, f := range s.Fields {
				if !columns[f.Column] {
					d, _ := entity.DefaultSQL(f.Type)
					fmt.Fprintf(&b, "ALTER TABLE \"%s\" ADD COLUMN \"%s\" %s NOT NULL DEFAULT %s;\n", s.Table, f.Column, f.Type, d)
				}
			}
		}
	}
	return b.String(), nil
}
