package gamedata

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestReadDirectoryVersion(t *testing.T) {
	first := fstest.MapFS{"b.json": {Data: []byte("two")}, "a.json": {Data: []byte("one")}}
	second := fstest.MapFS{"a.json": {Data: []byte("one")}, "b.json": {Data: []byte("two")}}
	got, version, err := ReadDirectory(first, []string{"b.json", "a.json"})
	if err != nil {
		t.Fatal(err)
	}
	other, otherVersion, err := ReadDirectory(second, []string{"a.json", "b.json"})
	if err != nil {
		t.Fatal(err)
	}
	if version != otherVersion || string(got["a.json"]) != "one" || string(other["b.json"]) != "two" {
		t.Fatalf("unstable read/version: %q %q", version, otherVersion)
	}
	changed := fstest.MapFS{"a.json": {Data: []byte("changed")}, "b.json": {Data: []byte("two")}}
	_, changedVersion, err := ReadDirectory(changed, []string{"a.json", "b.json"})
	if err != nil {
		t.Fatal(err)
	}
	if version == changedVersion {
		t.Fatal("content change did not change version")
	}
	_, _, err = ReadDirectory(first, []string{"missing.json"})
	if err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Fatalf("missing filename not reported: %v", err)
	}
}
