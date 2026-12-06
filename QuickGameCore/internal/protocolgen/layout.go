package protocolgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/token"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

type executionLayout struct {
	config                             Config
	root, server, client, proto        string
	protoc, goPlugin, esPlugin         string
	protocVersion, goVersion, manifest string
}

// loadExecutionLayout 支持框架单目录配置和游戏项目分目录配置；所有项目内输出仍受路径检查保护。
func loadExecutionLayout(name string) (executionLayout, error) {
	var l executionLayout
	abs, err := filepath.Abs(name)
	if err != nil {
		return l, err
	}
	base, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return l, err
	}
	if _, err = checkedPath(base, filepath.Base(abs)); err != nil {
		return l, err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return l, err
	}
	var c Config
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&c); err != nil {
		return l, err
	}
	if err = dec.Decode(new(any)); err != io.EOF {
		return l, fmt.Errorf("配置只能包含一个 JSON 对象")
	}
	if c.ProjectRoot == "" {
		c, root, e := LoadConfig(name)
		if e != nil {
			return l, e
		}
		l.config, l.root, l.server, l.client = c, root, root, root
		l.proto, _ = checkedPath(root, c.ProtoRoot)
		l.protoc, l.goPlugin = "protoc", "protoc-gen-go"
		l.protocVersion, l.goVersion, l.manifest = "libprotoc 35.0", "protoc-gen-go v1.36.6", manifestName
		return l, nil
	}

	resolve := func(p string) string {
		if filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		return filepath.Join(base, p)
	}
	l.root = resolve(c.ProjectRoot)
	if l.root, err = filepath.EvalSymlinks(l.root); err != nil {
		return l, err
	}
	l.server, err = checkedPath(l.root, c.ServerDir)
	if err != nil {
		return l, err
	}
	if c.ClientDir != "" {
		l.client, err = checkedPath(l.root, c.ClientDir)
		if err != nil {
			return l, err
		}
	}
	if (c.ClientDir == "") != (c.ProtocGenES == "") {
		return l, fmt.Errorf("client_dir 与 protoc_gen_es 必须同时配置")
	}
	protoPath := resolve(c.ProtoRoot)
	rel, err := filepath.Rel(l.root, protoPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return l, fmt.Errorf("proto_root 必须位于项目根目录内")
	}
	l.proto, err = checkedPath(l.root, filepath.ToSlash(rel))
	if err != nil {
		return l, err
	}
	modPath, err := checkedPath(l.root, filepath.ToSlash(filepath.Join(c.ServerDir, "go.mod")))
	if err != nil {
		return l, err
	}
	mod, err := os.ReadFile(modPath)
	if err != nil {
		return l, err
	}
	module := ""
	for _, line := range strings.Split(string(mod), "\n") {
		f := strings.Fields(line)
		if len(f) > 1 && f[0] == "module" {
			module = f[1]
			if strings.HasPrefix(module, "\"") {
				module, _ = strconv.Unquote(module)
			}
			break
		}
	}
	if c.Module != "" && module != c.Module {
		return l, fmt.Errorf("配置 module %q 与 go.mod %q 不一致", c.Module, module)
	}
	c.Module = module
	if c.StateImport == "" {
		c.StateImport = module + "/internal/game/state"
	}
	if c.StateType == "" {
		c.StateType = "Player"
	}
	if c.BusinessDir == "" {
		c.BusinessDir = "internal/game"
	}
	if c.RoutesDir == "" {
		c.RoutesDir = "internal/game"
	}
	if c.RoutesPackage == "" {
		c.RoutesPackage = "game"
	}
	for _, p := range []string{c.BusinessDir, c.RoutesDir} {
		if _, err = checkedPath(l.server, p); err != nil {
			return l, err
		}
	}
	c.ProtoRoot = filepath.ToSlash(rel)
	if !validImport(c.Module) || !validImport(c.StateImport) || !token.IsIdentifier(c.StateType) || !token.IsExported(c.StateType) || !validPackage(c.RoutesPackage) {
		return l, fmt.Errorf("非法 module、状态类型或包名")
	}
	if c.StateImport == path.Join(c.Module, c.RoutesDir) {
		return l, fmt.Errorf("状态包不能是总路由包")
	}
	l.config = c
	l.protoc = toolPath(base, c.Protoc, "protoc")
	l.goPlugin = toolPath(base, c.ProtocGenGo, "protoc-gen-go")
	l.esPlugin = toolPath(base, c.ProtocGenES, "")
	l.protocVersion = c.ProtocVersion
	l.goVersion = c.ProtocGenGoVersion
	l.manifest = c.Manifest
	if l.manifest == "" {
		l.manifest = ".protocolgen-manifest.json"
	}
	if _, err = checkedPath(l.root, l.manifest); err != nil {
		return l, err
	}
	return l, nil
}
func toolPath(base, value, fallback string) string {
	if value == "" {
		return fallback
	}
	if strings.ContainsAny(value, `/\\`) && !filepath.IsAbs(value) {
		return filepath.Join(base, value)
	}
	return value
}
