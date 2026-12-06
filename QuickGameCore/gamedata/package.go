package gamedata

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ValidationError 将语义错误映射到源表位置；Row 为零起始的原始记录序号。
type ValidationError struct {
	Table string // 发生错误的配置表名。
	Row   int    // 原始数据记录序号，从零开始。
	Field string // 发生错误的字段名。
	Err   error  // 字段值或引用校验失败的原因。
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("%s row %d field %s: %v", e.Table, e.Row+1, e.Field, e.Err)
}
func (e *ValidationError) Unwrap() error { return e.Err }

type Row map[string]json.RawMessage

// Package 是经过 schema 校验并规范化的策划数据快照。
type Package struct {
	Format  int              `json:"format"`  // 数据包格式版本。
	Schema  string           `json:"schema"`  // 生成该包的 schema 摘要。
	Version string           `json:"version"` // 规范化数据内容的摘要版本。
	Tables  map[string][]Row `json:"tables"`  // 按表名保存经过校验的行。
}

// Build 验证全部表并规范化值及行顺序。返回内容摘要版本，不包含构建时间。
func Build(s Schema, tables map[string][]Row) ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if len(tables) != len(s.Tables) {
		return nil, errors.New("table set does not match schema")
	}
	normalized := make(map[string][]Row, len(tables))
	keys := make(map[string]map[int64]bool, len(tables))
	for _, t := range s.Tables {
		rows, ok := tables[t.Name]
		if !ok || rows == nil {
			return nil, fmt.Errorf("missing table %s (use [] for an empty table)", t.Name)
		}
		normalized[t.Name] = make([]Row, 0, len(rows))
		keys[t.Name] = map[int64]bool{}
		for i, row := range rows {
			if len(row) != len(t.Fields) {
				return nil, &ValidationError{t.Name, i, t.Key, errors.New("field set does not match schema")}
			}
			clean := make(Row, len(row))
			for _, f := range t.Fields {
				raw, ok := row[f.Name]
				if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
					return nil, &ValidationError{t.Name, i, f.Name, errors.New("value is required")}
				}
				value, err := validateField(f, raw)
				if err != nil {
					return nil, &ValidationError{t.Name, i, f.Name, err}
				}
				clean[f.Name], err = json.Marshal(value)
				if err != nil {
					return nil, err
				}
			}
			var key int64
			_ = json.Unmarshal(clean[t.Key], &key)
			if keys[t.Name][key] {
				return nil, &ValidationError{t.Name, i, t.Key, fmt.Errorf("duplicate key %d", key)}
			}
			keys[t.Name][key] = true
			normalized[t.Name] = append(normalized[t.Name], clean)
		}

	}
	for _, t := range s.Tables {
		for i, row := range normalized[t.Name] {
			for _, f := range t.Fields {
				if f.Ref != "" {
					var key int64
					_ = json.Unmarshal(row[f.Name], &key)
					if !keys[f.Ref][key] {
						return nil, &ValidationError{t.Name, i, f.Name, fmt.Errorf("missing reference %s/%d", f.Ref, key)}
					}
				}
			}
		}
	}
	for _, t := range s.Tables {
		sort.Slice(normalized[t.Name], func(i, j int) bool {
			var a, b int64
			_ = json.Unmarshal(normalized[t.Name][i][t.Key], &a)
			_ = json.Unmarshal(normalized[t.Name][j][t.Key], &b)
			return a < b
		})
	}
	p := Package{Format: 1, Schema: s.Digest(), Tables: normalized}
	payload, _ := json.Marshal(p)
	p.Version = digest(payload)
	result, err := json.Marshal(p)
	if len(result) > MaxPackageBytes {
		return nil, errors.New("configuration exceeds 32 MiB")
	}
	return result, err
}
func validateField(f Field, raw []byte) (any, error) {
	switch f.Type {
	case "int64":
		var v int64
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		if f.Min != nil && v < *f.Min || f.Max != nil && v > *f.Max {
			return nil, errors.New("integer outside allowed range")
		}
		return v, nil
	case "string":
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		if f.Required && strings.TrimSpace(v) == "" {
			return nil, errors.New("nonempty string required")
		}
		return v, nil
	case "bool":
		var v bool
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, err
		}
		return v, nil
	}
	return nil, errors.New("unsupported field")
}

// Parse 校验并读取数据包，拒绝超限、结构不符或摘要无效的内容。
func Parse(s Schema, data []byte) (*Package, error) {
	var p Package
	if err := strictJSON(data, &p); err != nil {
		return nil, err
	}
	if p.Format != 1 || p.Schema != s.Digest() {
		return nil, errors.New("configuration format or schema mismatch")
	}
	canonical, err := Build(s, p.Tables)
	if err != nil {
		return nil, err
	}
	var checked Package
	if err := json.Unmarshal(canonical, &checked); err != nil {
		return nil, err
	}
	if p.Version != checked.Version {
		return nil, errors.New("configuration content digest mismatch")
	}
	return &checked, nil
}
