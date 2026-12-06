package gamedata

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strings"
)

// MaxPackageBytes 限制 schema 和策划数据包的读取大小。
const MaxPackageBytes = 32 << 20

// Schema 描述数据包中的策划表及其字段规则。
type Schema struct {
	Tables []Table `json:"tables"` // 必须与数据包中的表集合完全匹配。
}

// Table 描述一个以 Key 字段索引的配置表。
type Table struct {
	Name   string  `json:"name"`
	Key    string  `json:"key"`    // 唯一 int64 主键字段名。
	Fields []Field `json:"fields"` // 字段顺序参与 schema 摘要；XLSX 按此顺序排列列。
}

// Field 描述配置字段类型、取值约束及可选跨表引用。
type Field struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required,omitempty"` // string 字段为 true 时不能为空。
	Min      *int64 `json:"min,omitempty"`      // int64 字段的包含下界。
	Max      *int64 `json:"max,omitempty"`      // int64 字段的包含上界。
	Ref      string `json:"ref,omitempty"`      // int64 外键字段引用的目标表名。
}

var exportedName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// DecodeSchema 严格解析 schema，并验证表名、字段和约束。
func DecodeSchema(data []byte) (Schema, error) {
	var s Schema
	if err := strictJSON(data, &s); err != nil {
		return s, err
	}
	return s, s.Validate()
}

// Validate 检查 schema 定义内部一致且字段类型受支持。
func (s Schema) Validate() error {
	if len(s.Tables) == 0 {
		return errors.New("schema requires tables")
	}
	names := map[string]bool{"Version": true, "Snapshot": true, "Load": true, "Default": true}
	for _, t := range s.Tables {
		if !exportedName.MatchString(t.Name) || names[t.Name] {
			return fmt.Errorf("invalid or duplicate table name %q", t.Name)
		}
		names[t.Name] = true
		// Generated row types and query methods must also be unique.
		if len(t.Fields) == 0 {
			return fmt.Errorf("%s: fields required", t.Name)
		}
		fields := map[string]bool{}
		keyFound := false
		for _, f := range t.Fields {
			if !exportedName.MatchString(f.Name) || fields[f.Name] {
				return fmt.Errorf("%s: invalid or duplicate field %q", t.Name, f.Name)
			}
			fields[f.Name] = true
			switch f.Type {
			case "int64", "string", "bool":
			default:
				return fmt.Errorf("%s.%s: unsupported type %s", t.Name, f.Name, f.Type)
			}
			if (f.Min != nil || f.Max != nil || f.Ref != "") && f.Type != "int64" {
				return fmt.Errorf("%s.%s: range/reference requires int64", t.Name, f.Name)
			}
			if f.Required && f.Type != "string" {
				return fmt.Errorf("%s.%s: required applies to nonempty strings", t.Name, f.Name)
			}
			if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
				return fmt.Errorf("%s.%s: min exceeds max", t.Name, f.Name)
			}
			if f.Name == t.Key {
				keyFound = true
				if f.Type != "int64" {
					return fmt.Errorf("%s: key must be int64", t.Name)
				}
			}
		}
		if !keyFound {
			return fmt.Errorf("%s: key field %q missing", t.Name, t.Key)
		}
	}
	tables := map[string]bool{}
	for _, t := range s.Tables {
		tables[t.Name] = true
	}
	for _, t := range s.Tables {
		for _, f := range t.Fields {
			if f.Ref != "" && !tables[f.Ref] {
				return fmt.Errorf("%s.%s: unknown referenced table %s", t.Name, f.Name, f.Ref)
			}
		}
	}
	return nil
}

// Digest 返回 schema 规范 JSON 的 SHA-256 摘要。
func (s Schema) Digest() string { b, _ := json.Marshal(s); return digest(b) }
func digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

// strictJSON 同时拒绝未知字段、重复键和尾随内容，避免工具与服务端解释不同。
func strictJSON(data []byte, out any) error {
	if len(data) > MaxPackageBytes {
		return errors.New("configuration exceeds 32 MiB")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := checkValue(d, 0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing JSON content")
	}
	if err := exactFields(data, reflect.TypeOf(out).Elem()); err != nil {
		return err
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(out)
}
func checkValue(d *json.Decoder, depth int) error {
	if depth > 64 {
		return errors.New("JSON nesting exceeds 64")
	}
	tok, err := d.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return fmt.Errorf("duplicate or invalid JSON key %v", key)
			}
			seen[name] = true
			if err := checkValue(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	case json.Delim('['):
		for d.More() {
			if err := checkValue(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	}
	return nil
}

// ReadFile 限制实际读取量，而不只信任文件 stat 大小。
func ReadFile(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxPackageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxPackageBytes {
		return nil, errors.New("configuration exceeds 32 MiB")
	}
	return b, nil
}

// encoding/json 默认允许大小写别名，此处要求结构字段精确匹配 json tag。
// map 的动态键不折叠，ID 与 Id 可以是两个不同业务字段。
func exactFields(data []byte, typ reflect.Type) error {
	if typ == reflect.TypeFor[json.RawMessage]() {
		return nil
	}
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch typ.Kind() {
	case reflect.Struct:
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(data, &obj); err != nil {
			return err
		}
		fields := make(map[string]reflect.Type, typ.NumField())
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if name == "" {
				name = f.Name
			}
			if name != "-" && f.IsExported() {
				fields[name] = f.Type
			}
		}
		for name, value := range obj {
			ft, ok := fields[name]
			if !ok {
				return fmt.Errorf("unknown or incorrectly cased JSON field %q", name)
			}
			if err := exactFields(value, ft); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		var values []json.RawMessage
		if err := json.Unmarshal(data, &values); err != nil {
			return err
		}
		for _, value := range values {
			if err := exactFields(value, typ.Elem()); err != nil {
				return err
			}
		}
	case reflect.Map:
		var values map[string]json.RawMessage
		if err := json.Unmarshal(data, &values); err != nil {
			return err
		}
		for _, value := range values {
			if err := exactFields(value, typ.Elem()); err != nil {
				return err
			}
		}
	}
	return nil
}
