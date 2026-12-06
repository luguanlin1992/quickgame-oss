package gamedata

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

const testSchema = `{"tables":[{"name":"Records","key":"ID","fields":[{"name":"ID","type":"int64","min":1},{"name":"Name","type":"string","required":true}]},{"name":"Links","key":"ID","fields":[{"name":"ID","type":"int64","min":1},{"name":"RecordID","type":"int64","ref":"Records"},{"name":"Weight","type":"int64","min":0}]}]}`

func testRows() map[string][]Row {
	return map[string][]Row{"Records": {{"ID": json.RawMessage(`9007199254740993`), "Name": json.RawMessage(`"样例记录"`)}}, "Links": {{"ID": json.RawMessage(`1`), "RecordID": json.RawMessage(`9007199254740993`), "Weight": json.RawMessage(`10`)}}}
}
func TestPackageValidation(t *testing.T) {
	schema, err := DecodeSchema([]byte(testSchema))
	if err != nil {
		t.Fatal(err)
	}
	data, err := Build(schema, testRows())
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := Parse(schema, data)
	if err != nil {
		t.Fatal(err)
	}
	if string(pkg.Tables["Records"][0]["ID"]) != "9007199254740993" {
		t.Fatal("integer precision lost")
	}
	again, err := Build(schema, testRows())
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("unstable build", err)
	}
	for _, tt := range []struct {
		name   string
		mutate func(map[string][]Row)
	}{
		{"reference", func(r map[string][]Row) { r["Links"][0]["RecordID"] = json.RawMessage(`8`) }},
		{"duplicate", func(r map[string][]Row) { r["Records"] = append(r["Records"], r["Records"][0]) }},
		{"range", func(r map[string][]Row) { r["Links"][0]["Weight"] = json.RawMessage(`-1`) }},
		{"missing table", func(r map[string][]Row) { delete(r, "Links") }},
		{"missing field", func(r map[string][]Row) { delete(r["Links"][0], "Weight") }},
		{"unknown field", func(r map[string][]Row) { r["Records"][0]["Extra"] = json.RawMessage(`1`) }},
		{"null", func(r map[string][]Row) { r["Records"][0]["Name"] = json.RawMessage(`null`) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rows := testRows()
			tt.mutate(rows)
			if _, err := Build(schema, rows); err == nil {
				t.Fatal("invalid data accepted")
			}
		})
	}
	if _, err := Parse(schema, bytes.Replace(data, []byte(`"Weight":10`), []byte(`"Weight":11`), 1)); err == nil {
		t.Fatal("tampered package accepted")
	}
	if _, err := DecodeSchema([]byte(strings.Replace(testSchema, `"name":"Records"`, `"name":"../Records"`, 1))); err == nil {
		t.Fatal("invalid name accepted")
	}
	if _, err := DecodeSchema([]byte(`{"tables":[],"tables":[]}`)); err == nil {
		t.Fatal("duplicate JSON key accepted")
	}
}

func TestRejectJSONFieldCaseAliases(t *testing.T) {
	aliased := strings.Replace(testSchema, `"min":1`, `"min":999,"Min":1`, 1)
	if _, err := DecodeSchema([]byte(aliased)); err == nil {
		t.Fatal("case alias silently replaced constraint")
	}
	schema, err := DecodeSchema([]byte(testSchema))
	if err != nil {
		t.Fatal(err)
	}
	data, err := Build(schema, testRows())
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte(`"format":1`), []byte(`"format":2,"Format":1`), 1)
	if _, err := Parse(schema, data); err == nil {
		t.Fatal("case alias silently replaced package field")
	}
}
