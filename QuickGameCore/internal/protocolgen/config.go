// Package protocolgen 从 protobuf 描述符生成业务协议注册代码，不参与运行时分发。
package protocolgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Config 定义单个游戏项目的生成边界；路径均相对配置文件所在的 module 根目录。
type Config struct {
	ProtoRoot          string   `json:"proto_root"`
	Module             string   `json:"module"`
	StateImport        string   `json:"state_import"`
	StateType          string   `json:"state_type"`
	BusinessDir        string   `json:"business_dir"`
	RoutesDir          string   `json:"routes_dir"`
	RoutesPackage      string   `json:"routes_package"`
	Exclude            []string `json:"exclude"` // 仅排除业务路由扫描，仍生成这些文件的消息代码。
	ProjectRoot        string   `json:"project_root,omitempty"`
	ServerDir          string   `json:"server_dir,omitempty"`
	ClientDir          string   `json:"client_dir,omitempty"`
	Protoc             string   `json:"protoc,omitempty"`
	ProtocGenGo        string   `json:"protoc_gen_go,omitempty"`
	ProtocGenES        string   `json:"protoc_gen_es,omitempty"`
	ProtocVersion      string   `json:"protoc_version,omitempty"`
	ProtocGenGoVersion string   `json:"protoc_gen_go_version,omitempty"`
	Manifest           string   `json:"manifest,omitempty"`
}

// LoadConfig 严格读取配置；拒绝越界路径和符号链接，避免生成时接管其他项目的文件。
func LoadConfig(name string) (Config, string, error) {
	var c Config
	abs, err := filepath.Abs(name)
	if err != nil {
		return c, "", err
	}
	root, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return c, "", err
	}
	if _, err = checkedPath(root, filepath.Base(abs)); err != nil {
		return c, "", err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return c, "", err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&c); err != nil {
		return c, "", err
	}
	if err = dec.Decode(new(any)); err != io.EOF {
		return c, "", fmt.Errorf("配置只能包含一个 JSON 对象")
	}
	for _, p := range []string{c.ProtoRoot, c.BusinessDir, c.RoutesDir} {
		if _, err = checkedPath(root, p); err != nil {
			return c, "", err
		}
	}
	if !validImport(c.Module) || !validImport(c.StateImport) || !token.IsIdentifier(c.StateType) || !token.IsExported(c.StateType) || !validPackage(c.RoutesPackage) {
		return c, "", fmt.Errorf("非法 module、状态类型或包名")
	}
	if c.StateImport == path.Join(c.Module, c.RoutesDir) {
		return c, "", fmt.Errorf("状态包不能是总路由包")
	}
	modPath, err := checkedPath(root, "go.mod")
	if err != nil {
		return c, "", err
	}
	mod, err := os.ReadFile(modPath)
	if err != nil {
		return c, "", err
	}
	found := ""
	for _, line := range strings.Split(string(mod), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "module" {
			found = f[1]
			if strings.HasPrefix(found, "\"") {
				found, _ = strconv.Unquote(found)
			}
			break
		}
	}
	if found != c.Module {
		return c, "", fmt.Errorf("配置 module %q 与 go.mod %q 不一致", c.Module, found)
	}
	return c, root, nil
}
func validPackage(s string) bool { return token.IsIdentifier(s) && s != "_" && s != "main" }
func validImport(s string) bool {
	if s == "" || path.Clean(s) != s || strings.HasPrefix(s, "/") || strings.ContainsAny(s, "\\\"` \t\r\n") {
		return false
	}
	for _, p := range strings.Split(s, "/") {
		if p == "." || p == ".." || p == "" {
			return false
		}
	}
	return true
}

// checkedPath 拒绝所有符号链接（包括项目内链接），不存在的末级目录允许随后创建。
// 调用者不得并发运行生成器或同时替换项目目录；这里不是抵御恶意并发目录替换的沙箱。
func checkedPath(root, rel string) (string, error) {
	if rel == "" || rel == "." || filepath.IsAbs(rel) || strings.Contains(rel, "\\") || path.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("非法项目相对路径 %q", rel)
	}
	current := root
	for _, part := range strings.Split(rel, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("路径不允许符号链接: %s", current)
		}
	}
	return current, nil
}

// Discover 返回稳定排序的 proto 清单；拒绝失效排除项，防止遗漏协议注册。
func Discover(root string, c Config) ([]string, error) {
	dir, err := checkedPath(root, c.ProtoRoot)
	if err != nil {
		return nil, err
	}
	var files []string
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("proto 路径不允许符号链接: %s", p)
		}
		if !d.IsDir() && strings.HasSuffix(p, ".proto") {
			r, e := filepath.Rel(dir, p)
			if e != nil {
				return e
			}
			r = filepath.ToSlash(r)
			// protoc 将前导短横线或 @ 分别解释为选项或参数文件；源路径不能改变命令行含义。
			if strings.HasPrefix(r, "-") || strings.HasPrefix(r, "@") {
				return fmt.Errorf("proto 文件路径不能以短横线或 @ 开头: %s", r)
			}
			files = append(files, r)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("proto root 中没有 .proto 文件: %s", dir)
	}
	sort.Strings(files)
	known := map[string]bool{}
	for _, f := range files {
		known[f] = true
	}
	seen := map[string]bool{}
	for _, f := range c.Exclude {
		if !known[f] || seen[f] {
			return nil, fmt.Errorf("排除项不存在或重复: %s", f)
		}
		seen[f] = true
	}
	return files, nil
}
