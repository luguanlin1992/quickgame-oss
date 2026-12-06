// Package modeldata 为生成的玩家组件提供严格 JSON 边界。
package modeldata

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unicode/utf8"
)

// MaxBytes 限制单个玩家模型 JSON 文档的最大编码大小。
const MaxBytes = 64 << 10

// Decode 拒绝未知字段、大小写别名、重复键、null 和尾随内容。
func Decode(data []byte, out any) error {
	if len(data) > MaxBytes || !utf8.Valid(data) {
		return fmt.Errorf("invalid model JSON size or encoding")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := value(d, 0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("trailing JSON content")
	}
	if err := fields(data, reflect.TypeOf(out).Elem()); err != nil {
		return err
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(out)
}
func value(d *json.Decoder, depth int) error {
	if depth > 16 {
		return fmt.Errorf("model JSON too deep")
	}
	tok, err := d.Token()
	if err != nil {
		return err
	}
	if tok == nil {
		return fmt.Errorf("null model value")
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
				return fmt.Errorf("duplicate JSON key")
			}
			seen[name] = true
			if err := value(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	case json.Delim('['):
		for d.More() {
			if err := value(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
		return err
	}
	return nil
}
func fields(data []byte, t reflect.Type) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(data, &obj); err != nil {
			return err
		}
		allowed := map[string]reflect.Type{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if name == "" {
				name = f.Name
			}
			if f.IsExported() && name != "-" {
				allowed[name] = f.Type
			}
		}
		for name, raw := range obj {
			ft, ok := allowed[name]
			if !ok {
				return fmt.Errorf("unknown model field %q", name)
			}
			if err := fields(raw, ft); err != nil {
				return err
			}
		}
	case reflect.Slice:
		var values []json.RawMessage
		if err := json.Unmarshal(data, &values); err != nil {
			return err
		}
		for _, raw := range values {
			if err := fields(raw, t.Elem()); err != nil {
				return err
			}
		}
	}
	return nil
}
