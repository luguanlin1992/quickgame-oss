// Package configgen 将 schema 和 CSV/XLSX 转为强类型读取代码及已校验数据包。
package configgen

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"io"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/internal/excelgen"
)

// Generate 校验 schema 和 CSV，并返回 Go 查询代码与规范化数据包。
func Generate(s gamedata.Schema, source fs.FS) ([]byte, []byte, error) {
	return generate(s, ".csv", func(t gamedata.Table) ([]gamedata.Row, []map[string]position, error) { return readCSV(source, t) })
}

// GenerateExcel 使用五行表头工作簿生成与 CSV 入口相同的强类型代码和数据包。
func GenerateExcel(s gamedata.Schema, sourceDir string) ([]byte, []byte, error) {
	return generate(s, ".xlsx", func(t gamedata.Table) ([]gamedata.Row, []map[string]position, error) {
		return readExcel(filepath.Join(sourceDir, t.Name+".xlsx"), t)
	})
}

func generate(s gamedata.Schema, extension string, read func(gamedata.Table) ([]gamedata.Row, []map[string]position, error)) ([]byte, []byte, error) {
	if err := s.Validate(); err != nil {
		return nil, nil, err
	}
	tables := make(map[string][]gamedata.Row, len(s.Tables))
	locations := make(map[string][]map[string]position, len(s.Tables))
	for _, t := range s.Tables {
		rows, positions, err := read(t)
		if err != nil {
			return nil, nil, err
		}
		tables[t.Name] = rows
		locations[t.Name] = positions
	}
	data, err := gamedata.Build(s, tables)
	if err != nil {
		var invalid *gamedata.ValidationError
		if errors.As(err, &invalid) {
			pos := locations[invalid.Table][invalid.Row][invalid.Field]
			return nil, nil, fmt.Errorf("%s%s line %d column %d field %s: %w", invalid.Table, extension, pos.line, pos.column, invalid.Field, err)
		}
		return nil, nil, err
	}
	code, err := generateGo(s)
	return code, data, err
}

func readExcel(path string, t gamedata.Table) ([]gamedata.Row, []map[string]position, error) {
	name := filepath.Base(path)
	// 只共享工作簿原始读表；严格生成器自行拒绝小数，避免 Excelize 的兼容截断掩盖坏配置。
	rows, err := excelgen.ReadWorkbookStrict(path)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(rows) < 5 {
		return nil, nil, fmt.Errorf("%s: 至少需要五行表头", name)
	}
	if len(rows[0]) != len(t.Fields) || len(rows[1]) != len(t.Fields) {
		return nil, nil, fmt.Errorf("%s: header does not match schema", name)
	}
	for i, field := range t.Fields {
		workbookType := map[string]string{"int64": "long", "string": "str", "bool": "bool"}[field.Type]
		if strings.TrimSpace(rows[0][i]) != field.Name || strings.TrimSpace(rows[1][i]) != workbookType {
			return nil, nil, fmt.Errorf("%s: column %d does not match schema field %s (%s)", name, i+1, field.Name, field.Type)
		}
	}
	result := make([]gamedata.Row, 0, len(rows)-5)
	positions := make([]map[string]position, 0, len(rows)-5)
	for i := 5; i < len(rows); i++ {
		blank := true
		for _, value := range rows[i] {
			if strings.TrimSpace(value) != "" {
				blank = false
				break
			}
		}
		if blank {
			continue
		}
		for column := len(t.Fields); column < len(rows[i]); column++ {
			if strings.TrimSpace(rows[i][column]) != "" {
				return nil, nil, fmt.Errorf("%s line %d column %d: value outside schema columns", name, i+1, column+1)
			}
		}
		row := make(gamedata.Row, len(t.Fields))
		pos := make(map[string]position, len(t.Fields))
		for column, field := range t.Fields {
			text := ""
			if column < len(rows[i]) {
				text = rows[i][column]
			}
			var value any
			switch field.Type {
			case "int64":
				value, err = strconv.ParseInt(strings.TrimSpace(text), 10, 64)
			case "bool":
				value, err = strconv.ParseBool(strings.TrimSpace(text))
			case "string":
				value = text
			}
			if err != nil {
				return nil, nil, fmt.Errorf("%s line %d column %d field %s: %w", name, i+1, column+1, field.Name, err)
			}
			row[field.Name], err = json.Marshal(value)
			if err != nil {
				return nil, nil, err
			}
			pos[field.Name] = position{i + 1, column + 1}
		}
		result = append(result, row)
		positions = append(positions, pos)
	}
	return result, positions, nil
}

type position struct{ line, column int }

func readCSV(source fs.FS, t gamedata.Table) ([]gamedata.Row, []map[string]position, error) {
	name := t.Name + ".csv"
	f, err := source.Open(name)
	if err != nil {
		return nil, nil, err
	}
	data, err := gamedata.ReadFile(f)
	closeErr := f.Close()
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	if closeErr != nil {
		return nil, nil, closeErr
	}
	if !utf8.Valid(data) {
		return nil, nil, fmt.Errorf("%s: UTF-8 encoding required", name)
	}
	data = bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	r := csv.NewReader(bytes.NewReader(data))
	header, err := r.Read()
	if err != nil {
		return nil, nil, fmt.Errorf("%s header: %w", name, err)
	}
	if len(header) != len(t.Fields) {
		return nil, nil, fmt.Errorf("%s: header does not match schema", name)
	}
	columns := map[string]int{}
	for i, h := range header {
		if _, exists := columns[h]; exists {
			return nil, nil, fmt.Errorf("%s: duplicate column %s", name, h)
		}
		columns[h] = i
	}
	for _, field := range t.Fields {
		if _, ok := columns[field.Name]; !ok {
			return nil, nil, fmt.Errorf("%s: missing column %s", name, field.Name)
		}
	}
	rows := make([]gamedata.Row, 0)
	positions := make([]map[string]position, 0)
	for {
		record, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		row := make(gamedata.Row, len(record))
		recordPositions := make(map[string]position, len(record))
		for _, field := range t.Fields {
			index := columns[field.Name]
			line, column := r.FieldPos(index)
			recordPositions[field.Name] = position{line, column}
			text := record[index]
			var value any
			switch field.Type {
			case "int64":
				value, err = strconv.ParseInt(strings.TrimSpace(text), 10, 64)
			case "bool":
				value, err = strconv.ParseBool(strings.TrimSpace(text))
			case "string":
				value = text
			}
			if err != nil {
				return nil, nil, fmt.Errorf("%s line %d column %d field %s: %w", name, line, column, field.Name, err)
			}
			row[field.Name], err = json.Marshal(value)
			if err != nil {
				return nil, nil, err
			}
		}
		rows = append(rows, row)
		positions = append(positions, recordPositions)
	}
	return rows, positions, nil
}
func generateGo(s gamedata.Schema) ([]byte, error) {
	schemaJSON, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString("// Code generated by gamegen; DO NOT EDIT.\n// Package tables 提供经过校验的策划表只读查询。\npackage tables\n\nimport (\n\"embed\"\n\"encoding/json\"\n\"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata\"\n)\n")
	fmt.Fprintf(&b, "const schemaDefinition = %s\n", strconv.Quote(string(schemaJSON)))
	fmt.Fprintf(&b, "//go:embed data/%s", gamedata.ManifestName)
	for _, t := range s.Tables {
		fmt.Fprintf(&b, " data/%s.json", t.Name)
	}
	b.WriteString("\nvar defaultData embed.FS\n\n")
	b.WriteString("// ReadDefault 读取内嵌的逐表配置，返回可交给 Load 的数据。\nfunc ReadDefault() ([]byte,error) {return gamedata.ReadPackage(defaultData,\"data/\"+gamedata.ManifestName)}\n\n")
	b.WriteString("// Default 返回独立的数据包字节，供现有 Load 调用方使用。\n// 需要处理读取错误时可使用 ReadDefault。\nfunc Default() []byte {data,_:=ReadDefault();return data}\n")
	for _, t := range s.Tables {
		fmt.Fprintf(&b, "// %sRow 是 %s 表中经过 schema 校验的一行数据。\n", t.Name, t.Name)
		fmt.Fprintf(&b, "type %sRow struct {\n", t.Name)
		for _, f := range t.Fields {
			fmt.Fprintf(&b, "%s %s `json:%s`\n", f.Name, f.Type, strconv.Quote(f.Name))
		}
		b.WriteString("}\n")
	}
	b.WriteString("// Snapshot 的表和版本字段不导出，查询返回仅含标量的行副本。\ntype Snapshot struct {version string\n")
	for _, t := range s.Tables {
		fmt.Fprintf(&b, "_%s map[int64]%sRow\n", t.Name, t.Name)
	}
	b.WriteString("}\n// Version 返回创建该只读快照时数据包的内容摘要。\nfunc(s Snapshot) Version()string {return s.version}\n")
	for _, t := range s.Tables {
		fmt.Fprintf(&b, "// %s 按主键查询 %s 表；返回值是行副本。\n", t.Name, t.Name)
		fmt.Fprintf(&b, "func(s Snapshot) %s(id int64)(%sRow,bool){v,ok:=s._%s[id];return v,ok}\n", t.Name, t.Name, t.Name)
	}
	b.WriteString("// Load 校验数据包并构造表索引；返回快照只暴露行值副本。\n")
	b.WriteString("func Load(data []byte)(*Snapshot,error){\nschema,err:=gamedata.DecodeSchema([]byte(schemaDefinition));if err!=nil{return nil,err}\npkg,err:=gamedata.Parse(schema,data);if err!=nil{return nil,err}\ns:=&Snapshot{version:pkg.Version}\n")
	for _, t := range s.Tables {
		fmt.Fprintf(&b, "s._%s=make(map[int64]%sRow,len(pkg.Tables[%q]))\n", t.Name, t.Name, t.Name)
		fmt.Fprintf(&b, "for _,raw:=range pkg.Tables[%q] {data,err:=json.Marshal(raw);if err!=nil{return nil,err};var row %sRow;if err:=json.Unmarshal(data,&row);err!=nil{return nil,err};s._%s[row.%s]=row}\n", t.Name, t.Name, t.Name, t.Key)
	}
	b.WriteString("return s,nil\n}\n")
	return format.Source(b.Bytes())
}
