package scene

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	maxMapDimension = 512
	mapTileSize     = 64
	maxMapFileBytes = 4 << 20
)

// Tile 表示地图格子的服务端编码：0 为空地，1 为不可破坏障碍，2 为可破坏障碍。
type Tile uint8

// Map 保存按 y 从上到下、每行按 x 从左到右展开的地图格子。
type Map struct {
	Width, Height int
	Tiles         []Tile
}

// LoadMap 严格读取版本 1 的 UTF-8 JSON 地图，并为每次调用分配独立格子切片。
func LoadMap(path string) (Map, error) {
	file, err := os.Open(path)
	if err != nil {
		return Map{}, fmt.Errorf("load map %q: %w", path, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxMapFileBytes+1))
	if err != nil {
		return Map{}, fmt.Errorf("load map %q: read: %w", path, err)
	}
	if len(data) > maxMapFileBytes {
		return Map{}, fmt.Errorf("load map %q: file exceeds %d bytes", path, maxMapFileBytes)
	}
	if err := rejectDuplicateJSONKeys(data); err != nil {
		return Map{}, fmt.Errorf("load map %q: invalid JSON: %w", path, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return Map{}, fmt.Errorf("load map %q: invalid JSON: %w", path, err)
	}
	if fields == nil {
		return Map{}, fmt.Errorf("load map %q: top-level value must be an object", path)
	}
	allowed := map[string]struct{}{"version": {}, "width": {}, "height": {}, "tile_size": {}, "tiles": {}}
	for name := range fields {
		if _, ok := allowed[name]; !ok {
			return Map{}, fmt.Errorf("load map %q: unknown top-level field %q", path, name)
		}
	}
	for _, name := range []string{"version", "width", "height", "tile_size", "tiles"} {
		raw, ok := fields[name]
		if !ok {
			return Map{}, fmt.Errorf("load map %q: missing required field %q", path, name)
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return Map{}, fmt.Errorf("load map %q: field %q cannot be null", path, name)
		}
	}
	var doc struct {
		Version  *int    `json:"version"`
		Width    *int    `json:"width"`
		Height   *int    `json:"height"`
		TileSize *int    `json:"tile_size"`
		Tiles    [][]int `json:"tiles"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return Map{}, fmt.Errorf("load map %q: invalid JSON: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("multiple JSON values")
		}
		return Map{}, fmt.Errorf("load map %q: trailing JSON: %w", path, err)
	}
	if *doc.Version != 1 {
		return Map{}, fmt.Errorf("load map %q: version must be 1", path)
	}
	if *doc.TileSize != mapTileSize {
		return Map{}, fmt.Errorf("load map %q: tile_size must be %d", path, mapTileSize)
	}
	m := Map{Width: *doc.Width, Height: *doc.Height}
	if err := m.validateDimensions(); err != nil {
		return Map{}, fmt.Errorf("load map %q: %w", path, err)
	}
	if len(doc.Tiles) != m.Height {
		return Map{}, fmt.Errorf("load map %q: tiles row count must equal height %d", path, m.Height)
	}
	m.Tiles = make([]Tile, 0, m.Width*m.Height)
	for y, row := range doc.Tiles {
		if len(row) != m.Width {
			return Map{}, fmt.Errorf("load map %q: tiles row %d width must equal %d", path, y, m.Width)
		}
		for x, value := range row {
			if value < 0 || value > 2 {
				return Map{}, fmt.Errorf("load map %q: tile (%d,%d) has unknown code %d", path, x, y, value)
			}
			m.Tiles = append(m.Tiles, Tile(value))
		}
	}
	return m, nil
}

// DefaultMap 返回旧版启动兼容使用的 16×12 全空地图。
func DefaultMap() Map { return Map{Width: 16, Height: 12, Tiles: make([]Tile, 16*12)} }

// Validate 检查地图尺寸、格子数量与本房间要求的最少空地数。
func (m Map) Validate(minOpen int) error {
	if err := m.validateDimensions(); err != nil {
		return err
	}
	if minOpen < 0 {
		return errors.New("minimum open tile count cannot be negative")
	}
	if len(m.Tiles) != m.Width*m.Height {
		return fmt.Errorf("tile count must equal width × height (%d)", m.Width*m.Height)
	}
	open := 0
	for i, tile := range m.Tiles {
		if tile > 2 {
			return fmt.Errorf("tile %d has unknown code %d", i, tile)
		}
		if tile == 0 {
			open++
		}
	}
	if open < minOpen {
		return fmt.Errorf("open tiles %d are fewer than required %d", open, minOpen)
	}
	return nil
}

func (m Map) validateDimensions() error {
	if m.Width < 1 || m.Width > maxMapDimension || m.Height < 1 || m.Height > maxMapDimension {
		return fmt.Errorf("width and height must each be between 1 and %d", maxMapDimension)
	}
	return nil
}

// rejectDuplicateJSONKeys 拒绝重复对象键，避免同一文件在不同解析器中产生歧义。
func rejectDuplicateJSONKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	var readValue func() error
	readValue = func() error {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := make(map[string]struct{})
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return err
				}
				key, ok := keyToken.(string)
				if !ok {
					return errors.New("object key is not a string")
				}
				if _, exists := seen[key]; exists {
					return fmt.Errorf("duplicate field %q", key)
				}
				seen[key] = struct{}{}
				if err := readValue(); err != nil {
					return err
				}
			}
			_, err = decoder.Token()
			return err
		case '[':
			for decoder.More() {
				if err := readValue(); err != nil {
					return err
				}
			}
			_, err = decoder.Token()
			return err
		default:
			return fmt.Errorf("unexpected delimiter %q", delim)
		}
	}
	if err := readValue(); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}
