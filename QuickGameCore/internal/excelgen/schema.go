package excelgen

import (
	"fmt"
	"go/token"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/xuri/excelize/v2"
)

type field struct {
	name, goName, typeName, desc, belong, scope string
	column                                      int
}

type group struct {
	typeName string
	key      field
	fields   []field
	child    *group
}

func readSheet(path string, includeData bool) ([][]string, error) {
	file, sheet, rows, err := readWorkbookRows(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if !includeData {
		return rows, err
	}
	for i := 5; i < len(rows); i++ {
		if at(rows[i], 0) == "" {
			return rows[:i], nil
		}
		for j := range rows[i] {
			value := at(rows[i], j)
			if value == "" {
				continue
			}
			cell, _ := excelize.CoordinatesToCellName(j+1, i+1)
			typ, err := file.GetCellType(sheet, cell)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", cell, err)
			}
			rows[i][j], err = normalizeCell(typ, value)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", cell, err)
			}
		}
	}
	return rows, nil
}

func readWorkbookRows(path string) (*excelize.File, string, [][]string, error) {
	file, err := excelize.OpenFile(path)
	if err != nil {
		return nil, "", nil, err
	}
	sheets := file.GetSheetList()
	if len(sheets) == 0 {
		_ = file.Close()
		return nil, "", nil, fmt.Errorf("工作簿没有工作表")
	}
	rows, err := file.GetRows(sheets[0], excelize.Options{RawCellValue: true})
	if err != nil {
		_ = file.Close()
		return nil, "", nil, err
	}
	return file, sheets[0], rows, nil
}

// ReadWorkbookStrict 读取未规范化的工作簿数据，并拒绝 Excel 错误单元格。
// 它保留原始整数文本，供需要严格解析而不能截断小数的调用方使用。
func ReadWorkbookStrict(path string) ([][]string, error) {
	file, sheet, rows, err := readWorkbookRows(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	for r := 5; r < len(rows); r++ {
		for c := range rows[r] {
			cell, _ := excelize.CoordinatesToCellName(c+1, r+1)
			typ, err := file.GetCellType(sheet, cell)
			if err != nil {
				return nil, err
			}
			if typ == excelize.CellTypeError {
				return nil, fmt.Errorf("%s: Excel 错误值 %s", cell, rows[r][c])
			}
		}
	}
	return rows, nil
}

func normalizeCell(typ excelize.CellType, value string) (string, error) {
	switch typ {
	case excelize.CellTypeNumber, excelize.CellTypeUnset:
		// Excel 数值和数字公式缓存为双精度，按参考工具截掉小数部分。
		n, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return "", err
		}
		switch {
		case math.IsNaN(n):
			return "", fmt.Errorf("无效数值 %q", value)
		case n >= math.MaxInt64:
			return strconv.FormatInt(math.MaxInt64, 10), nil
		case n <= math.MinInt64:
			return strconv.FormatInt(math.MinInt64, 10), nil
		default:
			return strconv.FormatInt(int64(n), 10), nil
		}
	case excelize.CellTypeBool:
		if value == "1" {
			return "true", nil
		}
		return "false", nil
	case excelize.CellTypeError:
		return "", fmt.Errorf("Excel 错误值 %s", value)
	default:
		return value, nil
	}
}

func at(row []string, column int) string {
	if column >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[column])
}

func exported(s string) string {
	if s == "id" {
		return "ID"
	}
	for _, first := range s {
		return string(unicode.ToUpper(first)) + s[len(string(first)):]
	}
	return ""
}

func validExport(name string) bool {
	return token.IsIdentifier(name) && token.IsExported(name)
}

func tableFields(rows [][]string) ([]field, error) {
	if len(rows) < 4 {
		return nil, fmt.Errorf("至少需要字段名、类型、归属和端四行表头")
	}
	fields := make([]field, 0, len(rows[0]))
	for column := range rows[0] {
		name := at(rows[0], column)
		if name == "" {
			continue
		}
		f := field{
			name: name, goName: exported(name), column: column,
			typeName: at(rows[1], column), belong: at(rows[2], column), scope: at(rows[3], column),
		}
		if len(rows) >= 5 {
			f.desc = at(rows[4], column)
		}
		fields = append(fields, f)
	}
	return fields, nil
}

func readTemplates(paths []string) (map[string][]field, error) {
	templates := make(map[string][]field)
	for _, path := range paths {
		rows, err := readSheet(path, false)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		for i, row := range rows {
			name := at(row, 0)
			if name == "" {
				continue
			}
			if !validExport(exported(name)) || scalarTypes[name] != "" {
				return nil, fmt.Errorf("%s 第 %d 行: 非法模板名 %q", path, i+1, name)
			}
			if _, exists := templates[name]; exists {
				return nil, fmt.Errorf("%s 第 %d 行: 重复模板 %s", path, i+1, name)
			}
			var fields []field
			for j := 1; j < len(row); j++ {
				value := at(row, j)
				if value == "" {
					continue
				}
				parts := strings.Split(value, ":")
				if len(parts) < 3 {
					return nil, fmt.Errorf("%s 第 %d 行: 模板字段 %q 应为 类型:字段名:说明", path, i+1, value)
				}
				fieldName := strings.TrimSpace(parts[len(parts)-2])
				fields = append(fields, field{
					name: fieldName, goName: exported(fieldName),
					typeName: strings.TrimSpace(strings.Join(parts[:len(parts)-2], ":")),
					desc:     strings.TrimSpace(parts[len(parts)-1]),
				})
			}
			templates[name] = fields
		}
	}
	return templates, nil
}

var scalarTypes = map[string]string{
	"str": "string", "int": "int32", "long": "int64", "bool": "bool",
}

func mapKey(expr string) string {
	if expr == "bool" {
		return ""
	}
	return scalarTypes[expr]
}

func goType(expr string, templates map[string][]field) (string, error) {
	if typ := scalarTypes[expr]; typ != "" {
		return typ, nil
	}
	parts := strings.Split(expr, ":")
	switch parts[0] {
	case "arr":
		if len(parts) == 2 {
			elem, err := goType(parts[1], templates)
			return "[]" + elem, err
		}
	case "data/map", "map":
		if len(parts) == 3 {
			key := mapKey(parts[1])
			if key == "" {
				return "", fmt.Errorf("map 键须为 int、long 或 str")
			}
			elem, err := goType(parts[2], templates)
			return "map[" + key + "]" + elem, err
		}
	default:
		if _, exists := templates[expr]; exists {
			return exported(expr), nil
		}
	}
	return "", fmt.Errorf("未知或非法类型 %q", expr)
}

// groupFields 按归属列构造索引链。每层选择拥有下级字段的列作键，末层取首列。
func groupFields(typeName string, fields []field) (*group, error) {
	groups := make(map[string][]field)
	names := make(map[string]bool)
	for _, f := range fields {
		if names[f.name] {
			return nil, fmt.Errorf("重复字段 %q", f.name)
		}
		names[f.name] = true
		groups[f.belong] = append(groups[f.belong], f)
	}
	var root *group
	next := &root
	belong := ""
	for len(groups[belong]) != 0 {
		fields := groups[belong]
		delete(groups, belong)
		key := fields[0]
		found := false
		for _, f := range fields {
			if len(groups[f.name]) == 0 {
				continue
			}
			if found {
				return nil, fmt.Errorf("同一级存在多个分组键 %s、%s", key.name, f.name)
			}
			key, found = f, true
		}
		name := typeName
		if root != nil {
			name += key.goName
		}
		*next = &group{typeName: name, key: key, fields: fields}
		next = &(*next).child
		belong = key.name
	}
	if root == nil || len(groups) != 0 {
		return nil, fmt.Errorf("归属必须形成以空归属开头的连续分组，请检查缺失字段或循环")
	}
	return root, nil
}

// serverGroup 保留 JSON 原有的索引路径，只移除不导出的字段和空分支。
func serverGroup(full *group) *group {
	if full == nil {
		return nil
	}
	server := &group{typeName: full.typeName, key: full.key, child: serverGroup(full.child)}
	for _, f := range full.fields {
		if f.scope == "all" || f.scope == "server" {
			server.fields = append(server.fields, f)
		}
	}
	if len(server.fields) == 0 && server.child == nil {
		return nil
	}
	return server
}
