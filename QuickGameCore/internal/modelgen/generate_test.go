package modelgen

import (
	"bytes"
	"go/parser"
	"go/token"
	"testing"
)

func TestGenerateDeterministicAndValidated(t *testing.T) {
	schema := []byte(`{"models":[{"name":"Record","version":1,"fields":[{"name":"Label","type":"string","max_length":48},{"name":"Count","type":"int64","min":0,"max":1000}]}]}`)
	a, err := Generate(schema)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Generate(schema)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("unstable", err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "models_gen.go", a, parser.AllErrors); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"models":[]}`, `{"models":[{"name":"bad","version":1,"fields":[]}]}`,
		`{"models":[{"name":"Record","version":1,"fields":[{"name":"Value","type":"float64"}]}]}`,
		`{"models":[{"name":"Components","version":1,"fields":[{"name":"Value","type":"bool"}]}]}`,
		`{"models":[{"name":"Record","version":1,"fields":[{"name":"Value","type":"int64","min":5,"max":2}]}]}`,
		`{"models":[{"name":"Record","version":1,"fields":[{"name":"Value","type":"string"}]}]}`,
		`{"models":[],"models":[]}`, `{"models":[],"typo":true}`,
		`{"models":[{"name":"Decode","version":1,"fields":[{"name":"Value","type":"bool"}]}]}`,
		`{"models":[{"name":"Encode","version":1,"fields":[{"name":"Value","type":"bool"}]}]}`,
	} {
		if _, err := Generate([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
