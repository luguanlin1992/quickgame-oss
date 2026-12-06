package excelgen

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"go/format"
	"sort"
)

type snapshotTable struct {
	name, typeName, fieldName, keyType, decoderName string
	keys                                            []snapshotKey
	leafType                                        string
}

type snapshotKey struct{ goName, keyType string }

func snapshotFromGroup(name string, root *group) snapshotTable {
	table := snapshotTable{name: name, typeName: root.typeName, fieldName: privateName(root.typeName), decoderName: tableDecoderName(name)}
	for current := root; current != nil; current = current.child {
		table.keys = append(table.keys, snapshotKey{goName: current.key.goName, keyType: mapKey(current.key.typeName)})
		table.leafType = current.typeName
	}
	table.keyType = table.keys[0].keyType
	return table
}

func privateName(name string) string {
	return "table" + name
}

func tableDecoderName(name string) string {
	return "decodeTable_" + hex.EncodeToString([]byte(name))
}

// renderSnapshot 生成只读目录快照及按主键查询方法。
func renderSnapshot(pkg string, tables []snapshotTable) ([]byte, error) {
	tables = append([]snapshotTable(nil), tables...)
	sort.Slice(tables, func(i, j int) bool { return tables[i].name < tables[j].name })
	var out bytes.Buffer
	writeHeader(&out, pkg)
	fmt.Fprintln(&out, "import (")
	fmt.Fprintln(&out, `"io/fs"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"`)
	if len(tables) > 0 {
		fmt.Fprintln(&out, `"fmt"
	"reflect"`)
	}
	fmt.Fprintln(&out, ")")
	fmt.Fprintln(&out, `// Snapshot 表示一组已解码的配置表及其内容版本。
type Snapshot struct { version string`)
	for _, table := range tables {
		fmt.Fprintf(&out, "\t%s map[%s]%s\n", table.fieldName, table.keyType, table.typeName)
	}
	fmt.Fprintln(&out, "}")
	fmt.Fprintln(&out, `// LoadSnapshot 从给定文件系统读取全部配置表，并构建不可变快照。
func LoadSnapshot(fsys fs.FS) (*Snapshot, error) {
 names := []string{`)
	for _, table := range tables {
		fmt.Fprintf(&out, "%q,\n", table.name+".json")
	}
	out.WriteString("}\n")
	if len(tables) > 0 {
		out.WriteString("files, version, err := gamedata.ReadDirectory(fsys, names)\n")
	} else {
		out.WriteString("_, version, err := gamedata.ReadDirectory(fsys, names)\n")
	}
	out.WriteString("if err != nil { return nil, err }\ns := &Snapshot{version: version}\n")
	for _, table := range tables {
		fmt.Fprintf(&out, "\ts.%s, err = %s(files[%q]); if err != nil { return nil, fmt.Errorf(\"%%s: %%w\", %q, err) }\n", table.fieldName, table.decoderName, table.name+".json", table.name+".json")
	}
	out.WriteString(`	return s, nil
}

// Version 返回构成该快照的配置内容摘要。
func (s *Snapshot) Version() string { return s.version }

	`)
	if len(tables) > 0 {
		fmt.Fprintln(&out, `func cloneSnapshotValue[T any](value T) T {
	return cloneSnapshotReflect(reflect.ValueOf(value)).Interface().(T)
}

func cloneSnapshotReflect(value reflect.Value) reflect.Value {
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() { return reflect.Zero(value.Type()) }
		copy := reflect.New(value.Type()).Elem()
		copy.Set(cloneSnapshotReflect(value.Elem()))
		return copy
	case reflect.Pointer:
		if value.IsNil() { return reflect.Zero(value.Type()) }
		copy := reflect.New(value.Type().Elem())
		copy.Elem().Set(cloneSnapshotReflect(value.Elem()))
		return copy
	case reflect.Slice:
		if value.IsNil() { return reflect.Zero(value.Type()) }
		copy := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := 0; i < value.Len(); i++ { copy.Index(i).Set(cloneSnapshotReflect(value.Index(i))) }
		return copy
	case reflect.Array:
		copy := reflect.New(value.Type()).Elem()
		for i := 0; i < value.Len(); i++ { copy.Index(i).Set(cloneSnapshotReflect(value.Index(i))) }
		return copy
	case reflect.Map:
		if value.IsNil() { return reflect.Zero(value.Type()) }
		copy := reflect.MakeMapWithSize(value.Type(), value.Len())
		iter := value.MapRange()
		for iter.Next() { copy.SetMapIndex(iter.Key(), cloneSnapshotReflect(iter.Value())) }
		return copy
	case reflect.Struct:
		copy := reflect.New(value.Type()).Elem()
		for i := 0; i < value.NumField(); i++ { copy.Field(i).Set(cloneSnapshotReflect(value.Field(i))) }
		return copy
	default:
		return value
	}
}`)
	}
	// 深拷贝避免查询结果中的 slice/map 泄漏快照内部状态。
	for _, table := range tables {
		fmt.Fprintf(&out, "\n// Lookup%s 按完整索引路径查询并复制一条配置。\nfunc (s *Snapshot) Lookup%s(", table.name, table.name)
		for i, key := range table.keys {
			if i > 0 {
				out.WriteString(", ")
			}
			fmt.Fprintf(&out, "key%d %s", i+1, key.keyType)
		}
		fmt.Fprintf(&out, ") (%s, bool) {\n", table.leafType)
		fmt.Fprintf(&out, "item1, ok := s.%s[key1]\nif !ok { return %s{}, false }\n", table.fieldName, table.leafType)
		for i, key := range table.keys[1:] {
			fmt.Fprintf(&out, "item%d, ok := item%d.%ss[key%d]\nif !ok { return %s{}, false }\n", i+2, i+1, key.goName, i+2, table.leafType)
		}
		fmt.Fprintf(&out, "return cloneSnapshotValue(item%d), true\n}\n", len(table.keys))
	}
	return format.Source(out.Bytes())
}
