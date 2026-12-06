package protocolgen

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunToolFailure(t *testing.T) {
	root, p := configFile(t, testConfig())
	put(t, root, "api/a.proto", "syntax = \"proto3\";")
	fake := filepath.Join(t.TempDir(), "fake-protoc")
	if e := os.WriteFile(fake, []byte("#!/bin/sh\necho deliberate-error >&2\nexit 7\n"), 0755); e != nil {
		t.Fatal(e)
	}
	if e := Run(context.Background(), p, fake, false); e == nil || !strings.Contains(e.Error(), "deliberate-error") {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := Run(ctx, p, "protoc", false); e == nil {
		t.Fatal("cancel ignored")
	}
	if _, e := os.Stat(filepath.Join(root, manifestName)); !os.IsNotExist(e) {
		t.Fatal("published after error")
	}
}

func TestRunRelativeProtoc(t *testing.T) {
	tool, e := exec.LookPath("protoc")
	if e != nil {
		t.Skip("protoc unavailable")
	}
	for _, required := range []struct{ name, version string }{{"protoc", "libprotoc 35.0"}, {"protoc-gen-go", "protoc-gen-go v1.36.6"}} {
		b, err := exec.Command(required.name, "--version").CombinedOutput()
		if err != nil || strings.TrimSpace(string(b)) != required.version {
			t.Skipf("需要 %s: %s %v", required.version, b, err)
		}
	}
	root, config := configFile(t, testConfig())
	put(t, root, "api/common.proto", `syntax = "proto3"; package api; option go_package = "test.local/game/gen/api;api"; message Item {}`)
	link := filepath.Join(root, "local protoc")
	if e = os.Symlink(tool, link); e != nil {
		t.Fatal(e)
	}
	cwd, e := os.Getwd()
	if e != nil {
		t.Fatal(e)
	}
	relative, e := filepath.Rel(cwd, link)
	if e != nil {
		t.Fatal(e)
	}
	if e = Run(context.Background(), config, relative, false); e != nil {
		t.Fatalf("相对可执行文件路径随工作目录改变: %v", e)
	}
}
