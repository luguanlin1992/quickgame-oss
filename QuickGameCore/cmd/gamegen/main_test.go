package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestGenerateSeparateTables(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("schema.json", `{"tables":[{"name":"Records","key":"ID","fields":[{"name":"ID","type":"int64"}]},{"name":"Links","key":"ID","fields":[{"name":"ID","type":"int64"},{"name":"RecordID","type":"int64","ref":"Records"}]}]}`)
	write("Records.csv", "ID\n9223372036854775807\n")
	write("Links.csv", "ID,RecordID\n1001,9223372036854775807\n")
	out := filepath.Join(dir, "out")
	dist := filepath.Join(dir, "dist")
	args := []string{"-schema", filepath.Join(dir, "schema.json"), "-source", dir, "-out", out, "-dist", filepath.Join(dist, "_manifest.json")}
	if err := run(args, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{filepath.Join(out, "data"), dist} {
		records, err := os.ReadFile(filepath.Join(output, "Records.json"))
		if err != nil {
			t.Fatal(err)
		}
		links, err := os.ReadFile(filepath.Join(output, "Links.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range []struct {
			got  []byte
			want string
		}{
			{records, `[{"ID":9223372036854775807}]`},
			{links, `[{"ID":1001,"RecordID":9223372036854775807}]`},
		} {
			var compact bytes.Buffer
			if err := json.Compact(&compact, table.got); err != nil || compact.String() != table.want {
				t.Fatalf("table = %s, want %s (error: %v)", table.got, table.want, err)
			}
		}
		b, err := os.ReadFile(filepath.Join(output, "_manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		var manifest struct {
			Version string
			Tables  []string
		}
		if err := json.Unmarshal(b, &manifest); err != nil || manifest.Version == "" || len(manifest.Tables) != 2 ||
			manifest.Tables[0] != "Links" || manifest.Tables[1] != "Records" {
			t.Fatalf("manifest = %s (error: %v)", b, err)
		}
	}
	if err := run(append(args, "-check"), io.Discard); err != nil {
		t.Fatal(err)
	}
	// 阻塞内嵌表的替换时，外部发布文件仍是原版本。
	embeddedLink := filepath.Join(out, "data", "Links.json")
	if err := os.Remove(embeddedLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(embeddedLink, 0755); err != nil {
		t.Fatal(err)
	}
	write("Records.csv", "ID\n2\n")
	write("Links.csv", "ID,RecordID\n1001,2\n")
	if err := run(args, io.Discard); err == nil {
		t.Fatal("expected an error writing the embedded table")
	}
	records, err := os.ReadFile(filepath.Join(dist, "Records.json"))
	if err != nil || !bytes.Contains(records, []byte("9223372036854775807")) {
		t.Fatalf("failed output staging changed the release: %s (%v)", records, err)
	}
	write("Records.csv", "ID\n9223372036854775807\n")
	write("Links.csv", "ID,RecordID\n1001,9223372036854775807\n")
	if err := os.Remove(embeddedLink); err != nil {
		t.Fatal(err)
	}
	if err := run(args, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dist, "Links.json")); err != nil {
		t.Fatal(err)
	}
	if err := run(append(args, "-check"), io.Discard); err == nil {
		t.Fatal("check accepted a missing table file")
	}
}

func TestGenerateCheckAndRejectWithoutOverwrite(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source")
	if err := os.Mkdir(source, 0755); err != nil {
		t.Fatal(err)
	}
	schema := filepath.Join(dir, "schema.json")
	if err := os.WriteFile(schema, []byte(`{"tables":[{"name":"Things","key":"ID","fields":[{"name":"ID","type":"int64"}]}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	csv := filepath.Join(source, "Things.csv")
	if err := os.WriteFile(csv, []byte("ID\n1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	dist := filepath.Join(dir, "package.json")
	args := []string{"-schema", schema, "-source", source, "-out", out, "-dist", dist}
	if err := run(args, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := run(append(args, "-check"), io.Discard); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(dist)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(csv, []byte("ID\n2\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run(append(args, "-check"), io.Discard); err == nil {
		t.Fatal("stale output accepted")
	}
	if err := os.WriteFile(csv, []byte("ID\nwrong\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := run(args, io.Discard); err == nil {
		t.Fatal("invalid CSV accepted")
	}
	after, _ := os.ReadFile(dist)
	if !bytes.Equal(before, after) {
		t.Fatal("failed generation overwrote published package")
	}
}
