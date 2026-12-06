package excelgen

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/xuri/excelize/v2"
)

type jsonRows map[string]map[string]any

func makeJSON(rows [][]string, root *group) ([]byte, error) {
	data := make(jsonRows)
	for i := 5; i < len(rows); i++ {
		if err := addRow(data, root, rows[i], i+1); err != nil {
			return nil, err
		}
	}
	return json.MarshalIndent(data, "", "  ")
}

func addRow(data jsonRows, g *group, row []string, number int) error {
	key := at(row, g.key.column)
	if key == "" {
		cell, _ := excelize.CoordinatesToCellName(g.key.column+1, number)
		return fmt.Errorf("%s: 缺少索引字段 %s", cell, g.key.name)
	}
	entry := data[key]
	if entry == nil {
		entry = make(map[string]any)
		data[key] = entry
	}
	for _, f := range g.fields {
		value := at(row, f.column)
		if _, exists := entry[f.name]; exists || value == "" {
			continue
		}
		raw, err := jsonValue(value)
		if err != nil {
			cell, _ := excelize.CoordinatesToCellName(f.column+1, number)
			return fmt.Errorf("%s: %w", cell, err)
		}
		entry[f.name] = raw
	}
	if g.child == nil {
		return nil
	}
	childName := g.child.key.name
	child, _ := entry[childName].(jsonRows)
	if child == nil {
		child = make(jsonRows)
		entry[childName] = child
	}
	return addRow(child, g.child, row, number)
}

func jsonValue(text string) (json.RawMessage, error) {
	if json.Valid([]byte(text)) {
		return json.RawMessage(text), nil
	}
	switch strings.ToLower(text) {
	case "true", "false", "null":
		return json.RawMessage(strings.ToLower(text)), nil
	}
	// Gson 的宽松模式可读取裸文本。以结构符或引号开头的值须为合法 JSON。
	if strings.ContainsRune("{[\"'", rune(text[0])) {
		return nil, fmt.Errorf("无效的 JSON 值 %q", text)
	}
	b, err := json.Marshal(text)
	return json.RawMessage(b), err
}
