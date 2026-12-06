package scene

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMapAcceptsRectanglesAndBoundaryDimensions(t *testing.T) {
	row := "[" + strings.TrimSuffix(strings.Repeat("0,", 512), ",") + "]"
	maxDoc := `{"version":1,"width":512,"height":512,"tile_size":64,"tiles":[` + strings.TrimSuffix(strings.Repeat(row+",", 511), ",") + "," + row + "]}"
	for _, tc := range []struct {
		name string
		data string
		w, h int
		want []Tile
	}{
		{"rectangle", `{"version":1,"width":3,"height":2,"tile_size":64,"tiles":[[0,1,2],[2,1,0]]}`, 3, 2, []Tile{0, 1, 2, 2, 1, 0}},
		{"maximum", maxDoc, 512, 512, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "map.json")
			if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := LoadMap(path)
			if err != nil {
				t.Fatal(err)
			}
			if got.Width != tc.w || got.Height != tc.h {
				t.Fatalf("size = %dx%d", got.Width, got.Height)
			}
			wantLen := tc.w * tc.h
			if len(got.Tiles) != wantLen {
				t.Fatalf("tile count = %d, want %d", len(got.Tiles), wantLen)
			}
			if tc.name == "maximum" && len(got.Tiles) != 512*512 {
				t.Fatalf("maximum tile count = %d, want %d", len(got.Tiles), 512*512)
			}
			if tc.want != nil {
				if len(got.Tiles) != len(tc.want) {
					t.Fatalf("tile count = %d, want %d", len(got.Tiles), len(tc.want))
				}
				for i := range tc.want {
					if got.Tiles[i] != tc.want[i] {
						t.Fatalf("tile[%d]=%d, want %d", i, got.Tiles[i], tc.want[i])
					}
				}
			}
		})
	}
}

func TestLoadMapRejectsInvalidFiles(t *testing.T) {
	base := `{"version":1,"width":2,"height":2,"tile_size":64,"tiles":[[0,0],[0,0]]}`
	for _, tc := range []struct{ name, data string }{
		{"damaged JSON", `{`},
		{"unknown version", strings.Replace(base, `"version":1`, `"version":2`, 1)},
		{"missing field", strings.Replace(base, `,"tile_size":64`, ``, 1)},
		{"uppercase width", strings.Replace(base, `"width":2`, `"WIDTH":2`, 1)},
		{"too wide", strings.Replace(base, `"width":2`, `"width":513`, 1)},
		{"float tile", strings.Replace(base, `[0,0]`, `[0.5,0]`, 1)},
		{"unknown tile", strings.Replace(base, `[0,0]`, `[3,0]`, 1)},
		{"negative tile", strings.Replace(base, `[0,0]`, `[-1,0]`, 1)},
		{"duplicate field", strings.Replace(base, `"width":2`, `"width":2,"width":2`, 1)},
		{"unknown field", strings.Replace(base, `"tile_size":64`, `"tile_size":64,"extra":true`, 1)},
		{"trailing value", base + ` {}`},
		{"wrong rows", strings.Replace(base, `,[0,0]`, ``, 1)},
		{"wrong row width", strings.Replace(base, `[0,0]`, `[0]`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bad.json")
			if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadMap(path); err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("LoadMap error = %v, want path-specific rejection", err)
			}
		})
	}
	missing := filepath.Join(t.TempDir(), "missing.json")
	if _, err := LoadMap(missing); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("missing file error = %v", err)
	}
}

func TestMapValidateRequiresEnoughOpenTiles(t *testing.T) {
	m := Map{Width: 2, Height: 2, Tiles: []Tile{0, 1, 2, 0}}
	if err := m.Validate(2); err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(3); err == nil {
		t.Fatal("accepted fewer open tiles than player capacity")
	}
}

func TestLoadMapReturnsIndependentTileSlices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "map.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"width":1,"height":1,"tile_size":64,"tiles":[[0]]}`), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := LoadMap(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadMap(path)
	if err != nil {
		t.Fatal(err)
	}
	a.Tiles[0] = 2
	if b.Tiles[0] != 0 {
		t.Fatal("map loads share writable tile storage")
	}
}

func TestLoadMapRejectsOversizedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.json")
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", maxMapFileBytes+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadMap(path); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized map error = %v", err)
	}
}

func TestDefaultMapPreservesLegacyRoomSize(t *testing.T) {
	m := DefaultMap()
	if m.Width != 16 || m.Height != 12 || len(m.Tiles) != 192 {
		t.Fatalf("default map = %dx%d with %d tiles", m.Width, m.Height, len(m.Tiles))
	}
	if err := m.Validate(192); err != nil {
		t.Fatalf("default map cannot host legacy capacity: %v", err)
	}
}

func TestLoadMapNamesMissingRequiredField(t *testing.T) {
	base := map[string]string{
		"version": `"version":1,`, "width": `"width":1,`, "height": `"height":1,`,
		"tile_size": `"tile_size":64,`, "tiles": `"tiles":[[0]]`,
	}
	for field, fragment := range base {
		t.Run(field, func(t *testing.T) {
			data := `{"version":1,"width":1,"height":1,"tile_size":64,"tiles":[[0]]}`
			if field == "tiles" {
				data = `{"version":1,"width":1,"height":1,"tile_size":64}`
			} else {
				data = strings.Replace(data, fragment, "", 1)
			}
			path := filepath.Join(t.TempDir(), "missing-field.json")
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadMap(path)
			if err == nil || !strings.Contains(err.Error(), `missing required field "`+field+`"`) {
				t.Fatalf("error = %v, want missing field %q", err, field)
			}
		})
	}
}

func TestLoadMapDifferentFilesRemainIndependent(t *testing.T) {
	writeMap := func(name, data string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	aPath := writeMap("a.json", `{"version":1,"width":2,"height":1,"tile_size":64,"tiles":[[0,1]]}`)
	bPath := writeMap("b.json", `{"version":1,"width":1,"height":2,"tile_size":64,"tiles":[[2],[0]]}`)
	a, err := LoadMap(aPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadMap(bPath)
	if err != nil {
		t.Fatal(err)
	}
	if a.Width != 2 || a.Height != 1 || len(a.Tiles) != 2 || a.Tiles[0] != 0 || a.Tiles[1] != 1 {
		t.Fatalf("unexpected first map: %+v", a)
	}
	if b.Width != 1 || b.Height != 2 || len(b.Tiles) != 2 || b.Tiles[0] != 2 || b.Tiles[1] != 0 {
		t.Fatalf("unexpected second map: %+v", b)
	}
	a.Tiles[0] = 1
	if b.Tiles[0] != 2 || b.Tiles[1] != 0 {
		t.Fatalf("mutating first map changed second: %+v", b)
	}
}
