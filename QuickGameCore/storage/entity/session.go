package entity

import (
	"bytes"
	"context"
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
)

// MaxBytes 限制单个实体的 JSON 传输大小，避免无界业务集合占用事务资源。
const MaxBytes = 64 << 10

// Backend 由存储层绑定玩家身份与工作单元；Save 不得自行发布业务状态，失败必须丢弃整个工作单元。
// Load 的 found=false 表示缺失实体，不能把读取错误转换为缺失。
type Backend interface {
	Load(context.Context, Schema) (data []byte, found bool, err error)
	Save(context.Context, Schema, []byte) error
}

type entry struct {
	descriptor
	value    any
	original []byte
	exists   bool
}

// Session 持有单次请求的实体工作副本。只能在所属玩家串行执行范围使用；
// 不能跨 goroutine 访问、复用到下一请求或在 Close 后继续使用取得的实体指针。
type Session struct {
	ctx      context.Context
	registry *Registry
	backend  Backend
	readOnly bool // 只读请求即使修改工作副本也不会保存。
	closed   bool
	failure  error // 锁存加载/保存失败，调用方忽略错误也不能继续提交。
	entries  map[reflect.Type]*entry
}

// NewSession 由框架在请求工作单元开始后创建；对象缓存仅活到本次请求结束。
func NewSession(ctx context.Context, r *Registry, b Backend, readOnly bool) *Session {
	return &Session{ctx: ctx, registry: r, backend: b, readOnly: readOnly, entries: map[reflect.Type]*entry{}}
}

func (s *Session) ready() error {
	if s == nil || s.closed {
		return fmt.Errorf("entity session is unavailable or closed")
	}
	if s.failure != nil {
		return s.failure
	}
	if s.ctx == nil || s.registry == nil || s.backend == nil {
		return fmt.Errorf("entity session is not configured")
	}
	return s.ctx.Err()
}

// Get 按需加载当前玩家的 T；同一 Session 内返回同一工作副本。
// 缺失时调用可选 Init()；读请求不创建数据库行，写请求成功时统一保存。
func Get[T any](s *Session) (*T, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	t := reflect.TypeFor[T]()
	if e, ok := s.entries[t]; ok {
		return e.value.(*T), nil
	}
	s.registry.mu.RLock()
	d, ok := s.registry.types[t]
	s.registry.mu.RUnlock()
	if !ok {
		s.failure = fmt.Errorf("unregistered entity %s", t)
		return nil, s.failure
	}
	raw, found, err := s.backend.Load(s.ctx, d.schema)
	if err != nil {
		s.failure = err
		return nil, err
	}
	value := d.create()
	if found {
		if len(raw) > MaxBytes || len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '{' {
			err = fmt.Errorf("invalid entity document")
		} else {
			err = json.Unmarshal(raw, value)
		}
	} else if init, ok := value.(interface{ Init() }); ok {
		init.Init()
	}
	if err == nil {
		err = validate(value)
	}
	var original []byte
	if err == nil {
		original, err = encode(value)
	}
	if err != nil {
		s.failure = err
		return nil, err
	}
	s.entries[t] = &entry{descriptor: d, value: value, original: original, exists: found}
	return value.(*T), nil
}

// Flush 先验证全部实体，再写入后端工作副本；调用者仍须提交外层工作单元。
// 任何失败锁存到 Session；即使部分 Save 成功，也必须丢弃整个工作单元，不能重用此会话。
func (s *Session) Flush() error {
	if err := s.ready(); err != nil {
		return err
	}
	if s.readOnly {
		return nil
	}
	type change struct {
		e    *entry
		data []byte
	}
	var changes []change
	for _, e := range s.entries {
		if err := validate(e.value); err != nil {
			s.failure = err
			return err
		}
		b, err := encode(e.value)
		if err != nil {
			s.failure = err
			return err
		}
		if !e.exists || !bytes.Equal(b, e.original) {
			changes = append(changes, change{e, b})
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].e.schema.Table < changes[j].e.schema.Table })
	for _, c := range changes {
		if err := s.backend.Save(s.ctx, c.e.schema, c.data); err != nil {
			s.failure = err
			return err
		}
		c.e.original = c.data
		c.e.exists = true
	}
	return nil
}

// Close 结束实体访问并释放缓存引用；不会写入数据库。
func (s *Session) Close() {
	if s != nil {
		s.closed = true
		s.entries = nil
	}
}

func validate(v any) error {
	if v, ok := v.(interface{ Validate() error }); ok {
		return v.Validate()
	}
	return nil
}
func encode(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err == nil && len(b) > MaxBytes {
		err = fmt.Errorf("entity exceeds %d bytes", MaxBytes)
	}
	return b, err
}

func noCustomJSON(t reflect.Type) error {
	if t == reflect.TypeFor[time.Time]() {
		return nil
	}
	for _, iface := range []reflect.Type{reflect.TypeFor[json.Marshaler](), reflect.TypeFor[json.Unmarshaler](), reflect.TypeFor[encoding.TextMarshaler](), reflect.TypeFor[encoding.TextUnmarshaler]()} {
		if t.Implements(iface) || reflect.PointerTo(t).Implements(iface) {
			return fmt.Errorf("custom JSON codecs are not supported")
		}
	}
	return nil
}
func jsonType(t reflect.Type, seen map[reflect.Type]bool) error {
	if seen[t] {
		return nil
	}
	seen[t] = true
	if t == reflect.TypeFor[time.Time]() {
		return nil
	}
	if err := noCustomJSON(t); err != nil {
		return err
	}
	switch t.Kind() {
	case reflect.String, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return nil
	case reflect.Pointer, reflect.Slice, reflect.Array:
		return jsonType(t.Elem(), seen)
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return fmt.Errorf("JSONB map keys must be strings")
		}
		return jsonType(t.Elem(), seen)
	case reflect.Struct:
		names := map[string]bool{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.Tag.Get("json") == "-" {
				continue
			}
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if name == "" {
				name = f.Name
			}
			if names[name] {
				return fmt.Errorf("duplicate JSONB field %q", name)
			}
			names[name] = true
			if !f.IsExported() || f.Anonymous {
				return fmt.Errorf("JSONB fields must be exported, non-embedded")
			}
			if err := jsonType(f.Type, seen); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported JSONB type %s", t)
	}
}
