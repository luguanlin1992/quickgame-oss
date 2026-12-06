package entity

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

type record struct {
	Name   string             `json:"name"`
	Count  int64              `json:"count"`
	Values map[string][]int64 `json:"values" db:"jsonb"`
}

func (p *record) Init() { p.Count = 1; p.Values = map[string][]int64{} }
func (p *record) Validate() error {
	if p.Count < 0 {
		return errors.New("negative count")
	}
	return nil
}
func registry(t *testing.T) *Registry {
	t.Helper()
	r := new(Registry)
	err := Register[record](r, Schema{Table: "player_records", Fields: []Field{{GoName: "Name", Column: "name", Type: "text"}, {GoName: "Count", Column: "count", Type: "bigint"}, {GoName: "Values", Column: "values", Type: "jsonb"}}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

type memory struct {
	raw          []byte
	loads, saves int
	fail         error
}

func (m *memory) Load(context.Context, Schema) ([]byte, bool, error) {
	m.loads++
	return m.raw, m.raw != nil, m.fail
}
func (m *memory) Save(_ context.Context, _ Schema, b []byte) error {
	m.saves++
	m.raw = append([]byte(nil), b...)
	return m.fail
}
func TestSessionIdentityDirtyAndIsolation(t *testing.T) {
	r := registry(t)
	db := &memory{raw: []byte(`{"name":"a","count":2,"values":{"x":[1]}}`)}
	s := NewSession(context.Background(), r, db, false)
	a, err := Get[record](s)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Get[record](s)
	if err != nil || a != b || db.loads != 1 {
		t.Fatal("identity cache", err)
	}
	if err := s.Flush(); err != nil || db.saves != 0 {
		t.Fatal("unchanged entity written", err)
	}
	a.Values["x"][0] = 5
	if err := s.Flush(); err != nil || db.saves != 1 {
		t.Fatal("nested change lost", err)
	}
	s.Close()
	if _, err := Get[record](s); err == nil {
		t.Fatal("closed session readable")
	}
	fresh := NewSession(context.Background(), r, db, false)
	c, err := Get[record](fresh)
	if err != nil {
		t.Fatal(err)
	}
	a.Values["x"][0] = 9
	if c.Values["x"][0] != 5 {
		t.Fatal("shared map/slice")
	}
}
func TestSessionDefaultsReadonlyAndValidation(t *testing.T) {
	r := registry(t)
	db := new(memory)
	s := NewSession(context.Background(), r, db, true)
	p, err := Get[record](s)
	if err != nil || p.Count != 1 {
		t.Fatal("initialization", err)
	}
	p.Name = "read discarded"
	if err := s.Flush(); err != nil || db.saves != 0 {
		t.Fatal("read wrote", err)
	}
	s = NewSession(context.Background(), r, db, false)
	p, err = Get[record](s)
	if err != nil {
		t.Fatal(err)
	}
	p.Count = -1
	if err := s.Flush(); err == nil || db.saves != 0 {
		t.Fatal("invalid state saved")
	}
	s = NewSession(context.Background(), r, db, false)
	_, _ = Get[record](s)
	if err := s.Flush(); err != nil || db.saves != 1 {
		t.Fatal("new entity missing", err)
	}
	var got record
	if err := json.Unmarshal(db.raw, &got); err != nil || got.Count != 1 || got.Name != "" {
		t.Fatal(got, err)
	}
}
func TestSessionLoadFailureCannotBeIgnored(t *testing.T) {
	db := &memory{fail: errors.New("unavailable")}
	s := NewSession(context.Background(), registry(t), db, false)
	if _, err := Get[record](s); err == nil {
		t.Fatal("load error lost")
	}
	db.fail = nil
	if err := s.Flush(); err == nil || db.saves != 0 {
		t.Fatal("ignored load error committed")
	}
}
func TestRegistrationRejectsUnsafeOrMismatchedSchema(t *testing.T) {
	for _, schema := range []Schema{
		{Table: "x;DROP TABLE x", Fields: []Field{{GoName: "Count", Column: "count", Type: "bigint"}}},
		{Table: "records", Fields: []Field{{GoName: "Count", Column: "player_id", Type: "bigint"}}},
		{Table: "records", Fields: []Field{{GoName: "Count", Column: "count", Type: "text"}}},
	} {
		if err := Register[record](new(Registry), schema); err == nil {
			t.Fatal("accepted invalid schema", schema)
		}
	}
	r := registry(t)
	if err := Register[record](r, Schema{Table: "records"}); err == nil {
		t.Fatal("duplicate type")
	}
	if _, err := Get[record](nil); err == nil {
		t.Fatal("nil session")
	}
}

type customEntity struct {
	Name string `json:"name"`
}

func (*customEntity) MarshalJSON() ([]byte, error) { return []byte(`{"other":"lost"}`), nil }
func TestRejectCustomEntityCodecAndFrameworkTable(t *testing.T) {
	s := Schema{Table: "records", Fields: []Field{{GoName: "Name", Column: "name", Type: "text"}}}
	if err := Register[customEntity](new(Registry), s); err == nil {
		t.Fatal("custom entity codec can bypass column mapping")
	}
	s.Table = "game_players"
	if err := s.Validate(); err == nil {
		t.Fatal("framework-owned table accepted")
	}
}

type textEntity struct {
	Name string `json:"name"`
}

func (*textEntity) MarshalText() ([]byte, error) { return []byte("wrong shape"), nil }
func TestRejectTextCodecsAndDuplicateNestedJSONNames(t *testing.T) {
	schema := Schema{Table: "records", Fields: []Field{{GoName: "Name", Column: "name", Type: "text"}}}
	if err := Register[textEntity](new(Registry), schema); err == nil {
		t.Fatal("text codec bypasses entity object encoding")
	}
}

func TestRejectDuplicateNestedJSONNames(t *testing.T) {
	// 动态构造冲突标签，避免 go vet 在测试编译时拦截，实际验证运行时注册检查。
	nested := reflect.StructOf([]reflect.StructField{
		{Name: "A", Type: reflect.TypeFor[int64](), Tag: reflect.StructTag(`json:"value"`)},
		{Name: "B", Type: reflect.TypeFor[int64](), Tag: reflect.StructTag(`json:"value"`)},
	})
	if err := jsonType(nested, map[reflect.Type]bool{}); err == nil {
		t.Fatal("duplicate nested keys would silently lose both fields")
	}
}
func TestRejectPostgresSystemColumns(t *testing.T) {
	for _, name := range []string{"xmin", "xmax", "cmin", "cmax", "ctid", "tableoid"} {
		s := Schema{Table: "records", Fields: []Field{{GoName: "Value", Column: name, Type: "bigint"}}}
		if err := s.Validate(); err == nil {
			t.Fatalf("accepted system column %s", name)
		}
	}
}
