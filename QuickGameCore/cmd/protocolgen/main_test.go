package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCLIArguments(t *testing.T) {
	for _, tc := range []struct {
		args []string
		fail bool
	}{
		{[]string{"-help"}, false}, {[]string{"-unknown"}, true}, {[]string{"extra"}, true}, {[]string{"-config", "missing.json"}, true},
	} {
		var b bytes.Buffer
		e := run(tc.args, &b)
		if (e != nil) != tc.fail {
			t.Fatalf("%v: %v", tc.args, e)
		}
		if !tc.fail && !strings.Contains(b.String(), "config") {
			t.Fatal("help missing")
		}
	}
}
