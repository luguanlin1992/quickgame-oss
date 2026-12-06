package gamedata

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
)

const ManifestName = "_manifest.json"

// 逐表文件允许换行和缩进。规范化包仍受 MaxPackageBytes 限制。
const maxSplitBytes = 2 * MaxPackageBytes

type manifest struct {
	Format  int      `json:"format"`
	Schema  string   `json:"schema"`
	Version string   `json:"version"`
	Tables  []string `json:"tables"`
}

// SplitPackage 将 Build 的规范化数据包拆成发布清单和按表名索引的 JSON。
func SplitPackage(data []byte) ([]byte, map[string][]byte, error) {
	var pkg Package
	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil, nil, err
	}
	names := slices.Sorted(maps.Keys(pkg.Tables))
	index, err := json.MarshalIndent(manifest{Format: 2, Schema: pkg.Schema, Version: pkg.Version, Tables: names}, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	index = append(index, '\n')
	size := len(index)
	files := make(map[string][]byte, len(names))
	for _, name := range names {
		var table bytes.Buffer
		table.WriteByte('[')
		for i, row := range pkg.Tables[name] {
			raw, err := json.Marshal(row)
			if err != nil {
				return nil, nil, err
			}
			if i != 0 {
				table.WriteByte(',')
			}
			table.WriteString("\n  ")
			table.Write(raw)
		}
		if len(pkg.Tables[name]) != 0 {
			table.WriteByte('\n')
		}
		table.WriteString("]\n")
		files[name] = table.Bytes()
		size += table.Len()
	}
	if len(index) > MaxPackageBytes || size > maxSplitBytes {
		return nil, nil, errors.New("split configuration exceeds size limit")
	}
	return index, files, nil
}

// ReadPackage 读取旧版单文件包，或根据清单读取同目录下的各表。
// 返回值交给 Parse 或生成的 Load 校验 schema、跨表引用及整套内容摘要。
func ReadPackage(fsys fs.FS, name string) ([]byte, error) {
	raw, err := readPackageFile(fsys, name, MaxPackageBytes)
	if err != nil {
		return nil, err
	}
	var header struct{ Format int }
	if err := json.Unmarshal(raw, &header); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if header.Format != 2 {
		return raw, nil
	}

	var index manifest
	if err := strictJSON(raw, &index); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(index.Tables) == 0 {
		return nil, fmt.Errorf("%s: no configuration tables", name)
	}
	tables := make(map[string]json.RawMessage, len(index.Tables))
	remaining := maxSplitBytes - len(raw)
	for _, table := range index.Tables {
		if _, duplicate := tables[table]; duplicate || !exportedName.MatchString(table) {
			return nil, fmt.Errorf("%s: invalid or duplicate table %q", name, table)
		}
		file := path.Join(path.Dir(name), table+".json")
		data, err := readPackageFile(fsys, file, remaining)
		if err != nil {
			return nil, err
		}
		if !json.Valid(data) {
			return nil, fmt.Errorf("%s: invalid JSON", file)
		}
		tables[table] = data
		remaining -= len(data)
	}
	data, err := json.Marshal(struct {
		Format  int                        `json:"format"`
		Schema  string                     `json:"schema"`
		Version string                     `json:"version"`
		Tables  map[string]json.RawMessage `json:"tables"`
	}{1, index.Schema, index.Version, tables})
	if len(data) > MaxPackageBytes {
		return nil, errors.New("configuration exceeds 32 MiB")
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return data, nil
}

func readPackageFile(fsys fs.FS, name string, limit int) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%s: configuration exceeds size limit", name)
	}
	return data, nil
}
