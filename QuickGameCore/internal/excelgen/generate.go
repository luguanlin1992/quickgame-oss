// Package excelgen 将配置工作簿转换为游戏 JSON 和 Go 数据类型。
package excelgen

import (
	"encoding/json"
	"fmt"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type config struct {
	ExcelDir  string `json:"excel_dir"`
	JSONDir   string `json:"json_dir"`
	GoDir     string `json:"go_dir"`
	GoPackage string `json:"go_package"`
}

type output struct {
	path string
	data []byte
}

// Generate 从 configPath 读取目录并按 mode 生成 json、go 或 both。
// 未指定 workbookNames 时扫描全目录并更新快照；指定工作簿时只更新对应逐表产物。
func Generate(configPath, mode string, workbookNames ...string) error {
	if mode != "both" && mode != "json" && mode != "go" {
		return fmt.Errorf("生成模式须为 both、json 或 go，实际为 %q", mode)
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	paths, err := workbookPaths(cfg.ExcelDir, workbookNames)
	if err != nil {
		return err
	}
	writeJSON, writeGo := mode != "go", mode != "json"
	var templates map[string][]field
	var outputs []output
	var snapshotTables []snapshotTable
	symbols := make(map[string]string)
	if writeGo {
		decoder, err := renderDecoder(cfg.GoPackage)
		if err != nil {
			return err
		}
		outputs = append(outputs, output{filepath.Join(cfg.GoDir, "excel_decode_gen.go"), decoder})
		templateDir := filepath.Join(cfg.ExcelDir, "template")
		templatePaths, err := discoverWorkbooks(templateDir)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		templates, err = readTemplates(templatePaths)
		if err != nil {
			return err
		}
		for name := range templates {
			if err := claimSymbol(symbols, exported(name), "模板 "+name); err != nil {
				return err
			}
		}
		if err := claimSymbol(symbols, "Snapshot", "整目录快照"); err != nil {
			return err
		}
		if err := claimSymbol(symbols, "LoadSnapshot", "整目录快照"); err != nil {
			return err
		}
		if len(templates) != 0 {
			content, err := renderTemplates(cfg.GoPackage, templates)
			if err != nil {
				return err
			}
			outputs = append(outputs, output{filepath.Join(cfg.GoDir, "templates_gen.go"), content})
		}
	}
	tables := make(map[string]string)
	for _, path := range paths {
		name := tableName(filepath.Base(path))
		folded := strings.ToLower(name)
		if prev, exists := tables[folded]; exists {
			return fmt.Errorf("工作簿 %s 与 %s 的输出名相同", prev, path)
		}
		tables[folded] = path
		decoderName := tableDecoderName(name)
		files, err := generateTable(cfg, path, name, decoderName, writeJSON, writeGo, templates, symbols)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		outputs = append(outputs, files...)
		if writeGo {
			rows, readErr := readSheet(path, false)
			if readErr != nil {
				return fmt.Errorf("%s: %w", path, readErr)
			}
			fields, fieldErr := tableFields(rows)
			if fieldErr != nil {
				return fmt.Errorf("%s: %w", path, fieldErr)
			}
			root, groupErr := groupFields(exported(name), fields)
			if groupErr != nil {
				return fmt.Errorf("%s: %w", path, groupErr)
			}
			root = serverGroup(root)
			if root != nil {
				snapshotTables = append(snapshotTables, snapshotFromGroup(name, root))
			}
		}
	}
	if writeGo && len(workbookNames) == 0 {
		content, err := renderSnapshot(cfg.GoPackage, snapshotTables)
		if err != nil {
			return err
		}
		outputs = append(outputs, output{filepath.Join(cfg.GoDir, "snapshot_gen.go"), content})
	}

	// 所有输入通过解析和代码格式化后才发布，单个文件以 rename 原子替换。
	for _, file := range outputs {
		if err := publish(file); err != nil {
			return fmt.Errorf("写入 %s: %w", file.path, err)
		}
	}
	return nil
}

func generateTable(cfg config, path, name, decoderName string, writeJSON, writeGo bool, templates map[string][]field, symbols map[string]string) ([]output, error) {
	if name == "" || name == "." || name == ".." {
		return nil, fmt.Errorf("无效配置表名称 %q", name)
	}
	rows, err := readSheet(path, writeJSON)
	if err != nil {
		return nil, err
	}
	fields, err := tableFields(rows)
	if err != nil {
		return nil, err
	}
	typ := exported(name)
	root, err := groupFields(typ, fields)
	if err != nil {
		return nil, err
	}
	var files []output
	if writeJSON {
		data, err := makeJSON(rows, root)
		if err != nil {
			return nil, err
		}
		files = append(files, output{filepath.Join(cfg.JSONDir, name+".json"), append(data, '\n')})
	}
	if writeGo {
		root := serverGroup(root)
		if root == nil {
			return files, nil
		}
		if !validExport(typ) || strings.EqualFold(name, "templates") {
			return nil, fmt.Errorf("无效或保留的 Go 配置表名称 %q", name)
		}
		for g := root; g != nil; g = g.child {
			if err := claimSymbol(symbols, g.typeName, path); err != nil {
				return nil, err
			}
		}
		if err := claimSymbol(symbols, "Load"+typ, path); err != nil {
			return nil, err
		}
		code, err := renderTable(cfg.GoPackage, name, decoderName, root, templates)
		if err != nil {
			return nil, err
		}
		files = append(files, output{filepath.Join(cfg.GoDir, strings.ToLower(name)+"_gen.go"), code})
	}
	return files, nil
}

func claimSymbol(symbols map[string]string, symbol, owner string) error {
	if previous, exists := symbols[symbol]; exists {
		return fmt.Errorf("Go 标识 %s 同时用于 %s 与 %s", symbol, previous, owner)
	}
	symbols[symbol] = owner
	return nil
}

func loadConfig(path string) (config, error) {
	file, err := os.Open(path)
	if err != nil {
		return config{}, err
	}
	defer file.Close()
	var cfg config
	dec := json.NewDecoder(file)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return cfg, fmt.Errorf("%s: 配置文件须只包含一个 JSON 对象", path)
	}
	if cfg.ExcelDir == "" || cfg.JSONDir == "" || cfg.GoDir == "" || !token.IsIdentifier(cfg.GoPackage) || cfg.GoPackage == "_" || cfg.GoPackage == "main" {
		return cfg, fmt.Errorf("%s: 需要 excel_dir、json_dir、go_dir 和有效的 go_package", path)
	}
	for _, dir := range []*string{&cfg.ExcelDir, &cfg.JSONDir, &cfg.GoDir} {
		if !filepath.IsAbs(*dir) {
			*dir = filepath.Join(filepath.Dir(path), *dir)
		}
	}
	return cfg, nil
}

func workbookPaths(dir string, names []string) ([]string, error) {
	if len(names) == 0 {
		paths, err := discoverWorkbooks(dir)
		if err != nil {
			return nil, err
		}
		if len(paths) == 0 {
			return nil, fmt.Errorf("%s 中没有 .xlsx 工作簿", dir)
		}
		return paths, nil
	}
	paths := make([]string, 0, len(names))
	for _, name := range names {
		if filepath.Base(name) != name || !isWorkbook(name) {
			return nil, fmt.Errorf("请选择 Excel 目录中的 .xlsx 文件名，实际为 %q", name)
		}
		paths = append(paths, filepath.Join(dir, name))
	}
	slices.Sort(paths)
	return paths, nil
}

func discoverWorkbooks(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if !entry.IsDir() && isWorkbook(entry.Name()) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths, nil
}

func isWorkbook(name string) bool {
	return !strings.HasPrefix(name, "~$") && strings.EqualFold(filepath.Ext(name), ".xlsx")
}

func tableName(name string) string {
	stem, _, _ := strings.Cut(name, ".")
	parts := strings.SplitN(stem, "_", 3)
	if len(parts) > 1 {
		return parts[1]
	}
	return stem
}

func publish(file output) error {
	dir := filepath.Dir(file.path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".excelgen-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(file.data)
	modeErr := tmp.Chmod(0644)
	closeErr := tmp.Close()
	for _, err := range []error{writeErr, modeErr, closeErr} {
		if err != nil {
			return err
		}
	}
	return os.Rename(tmp.Name(), file.path)
}
