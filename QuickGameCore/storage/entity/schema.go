// Package entity 管理请求事务内的强类型实体；不持有跨请求可变缓存，也不自行提交数据库事务。
package entity

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Field 描述 Go 字段与独立数据库列的映射；json 标签必须与 Column 一致。
type Field struct {
	GoName string `json:"go_name"`
	Column string `json:"column"`
	GoType string `json:"go_type,omitempty"` // 标量 Go 类型，防止同 SQL 类型下缩窄范围；JSONB 内部结构另行演进。
	Type   string `json:"type"`              // PostgreSQL 白名单类型；复杂值必须显式使用 jsonb。
}

// Schema 是生成器产出的玩家单例实体结构；区服、玩家主键由框架注入。
type Schema struct {
	Table  string  `json:"table"`
	Fields []Field `json:"fields"`
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// DefaultSQL 返回受支持列类型的零值 SQL，供生成迁移使用；不接受任意 SQL。
func DefaultSQL(kind string) (string, error) {
	switch kind {
	case "text":
		return "''", nil
	case "bigint", "double precision":
		return "0", nil
	case "boolean":
		return "false", nil
	case "timestamptz":
		return "'0001-01-01T00:00:00Z'", nil
	case "jsonb":
		return "'null'::jsonb", nil
	default:
		return "", fmt.Errorf("unsupported column type %q", kind)
	}
}

// Validate 拒绝不安全标识、框架主键冲突、重复字段及不支持的列类型。
func (s Schema) Validate() error {
	switch s.Table {
	case "game_players", "game_items", "game_operations", "game_components", "game_schema_version":
		return fmt.Errorf("table %s is owned by the framework", s.Table)
	}
	if !identifier.MatchString(s.Table) || len(s.Fields) == 0 || len(s.Fields) > 64 {
		return fmt.Errorf("invalid entity table %q", s.Table)
	}
	names := map[string]bool{"realm_id": true, "player_id": true, "xmin": true, "xmax": true, "cmin": true, "cmax": true, "ctid": true, "tableoid": true}
	goNames := map[string]bool{}
	for _, f := range s.Fields {
		if !identifier.MatchString(f.Column) || names[f.Column] || f.GoName == "" || goNames[f.GoName] {
			return fmt.Errorf("invalid entity field %q", f.Column)
		}
		if _, err := DefaultSQL(f.Type); err != nil {
			return err
		}
		names[f.Column] = true
		goNames[f.GoName] = true
	}
	return nil
}

// SelectSQL 仅读取本版本已知列；额外数据库列不会进入实体或被覆盖。
func (s Schema) SelectSQL() string {
	cols := make([]string, 0, len(s.Fields))
	for _, f := range s.Fields {
		cols = append(cols, `"`+f.Column+`"`)
	}
	// 子查询保留列名，避免 jsonb_build_object 的参数个数上限。
	return `SELECT to_jsonb(e) FROM (SELECT ` + strings.Join(cols, ",") + ` FROM "` + s.Table + `" WHERE realm_id=$1 AND player_id=$2) AS e`
}

// UpsertSQL 使用参数化 JSON 传输值并写入独立类型列；SQL 标识来自已校验 Schema。
// jsonb_to_record 仅作为传输解码器，不把标量实体整体保存成 JSONB。
func (s Schema) UpsertSQL() string {
	var cols, vals, declarations, updates []string
	for _, f := range s.Fields {
		q := `"` + f.Column + `"`
		cols = append(cols, q)
		vals = append(vals, "x."+q)
		declarations = append(declarations, q+" "+f.Type)
		// SQL NULL 与 JSON null 不同，JSONB 字段允许保存 JSON null，列本身仍 NOT NULL。
		if f.Type == "jsonb" {
			vals[len(vals)-1] = "COALESCE(x." + q + ",'null'::jsonb)"
		}
		updates = append(updates, q+"=EXCLUDED."+q)
	}
	return `INSERT INTO "` + s.Table + `" (realm_id,player_id,` + strings.Join(cols, ",") + `) SELECT $1,$2,` + strings.Join(vals, ",") + ` FROM jsonb_to_record($3::jsonb) AS x(` + strings.Join(declarations, ",") + `) ON CONFLICT (realm_id,player_id) DO UPDATE SET ` + strings.Join(updates, ",")
}

type descriptor struct {
	schema Schema
	create func() any
}

// Registry 保存类型映射；可并发读取/注册，注册成功后映射不可替换。
type Registry struct {
	mu     sync.RWMutex // 保护 types、tables，Session 不共享工作副本。
	types  map[reflect.Type]descriptor
	tables map[string]bool
}

// Register 注册生成的实体映射，并核对实际 Go 类型，防止过期生成文件静默漏存字段。
func Register[T any](r *Registry, s Schema) error {
	if r == nil {
		return fmt.Errorf("nil entity registry")
	}
	if err := s.Validate(); err != nil {
		return err
	}
	t := reflect.TypeFor[T]()
	if t.Kind() != reflect.Struct {
		return fmt.Errorf("entity must be a struct")
	}
	if err := noCustomJSON(t); err != nil {
		return err
	}
	fields := map[string]Field{}
	for _, f := range s.Fields {
		fields[f.GoName] = f
	}
	count := 0
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.Tag.Get("json") == "-" && f.Tag.Get("db") == "-" {
			continue
		}
		m, ok := fields[f.Name]
		if !ok || !f.IsExported() || f.Anonymous || f.Tag.Get("json") != m.Column {
			return fmt.Errorf("stale or invalid mapping for %s.%s", t.Name(), f.Name)
		}
		if m.GoType != "" && m.GoType != f.Type.String() {
			return fmt.Errorf("stale Go type for %s.%s", t.Name(), f.Name)
		}
		kind, err := columnType(f.Type, f.Tag.Get("db"))
		if err != nil || kind != m.Type {
			return fmt.Errorf("invalid column type for %s.%s", t.Name(), f.Name)
		}
		count++
	}
	if count != len(s.Fields) {
		return fmt.Errorf("stale entity fields")
	}
	s.Fields = append([]Field(nil), s.Fields...)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.types == nil {
		r.types = map[reflect.Type]descriptor{}
		r.tables = map[string]bool{}
	}
	if _, ok := r.types[t]; ok || r.tables[s.Table] {
		return fmt.Errorf("duplicate entity %s", s.Table)
	}
	r.types[t] = descriptor{schema: s, create: func() any { return new(T) }}
	r.tables[s.Table] = true
	return nil
}

func columnType(t reflect.Type, tag string) (string, error) {
	if tag == "jsonb" {
		if err := jsonType(t, map[reflect.Type]bool{}); err != nil {
			return "", err
		}
		return "jsonb", nil
	}
	if tag != "" {
		return "", fmt.Errorf("unsupported db tag")
	}
	if t == reflect.TypeFor[time.Time]() {
		return "timestamptz", nil
	}
	// 命名标量类型不接受自定义 JSON 编解码，保持 SQL 类型与编码契约一致。
	if err := noCustomJSON(t); err != nil {
		return "", err
	}
	switch t.Kind() {
	case reflect.String:
		return "text", nil
	case reflect.Bool:
		return "boolean", nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "bigint", nil
	case reflect.Float32, reflect.Float64:
		return "double precision", nil
	default:
		return "", fmt.Errorf("complex field requires db:\"jsonb\"")
	}
}
