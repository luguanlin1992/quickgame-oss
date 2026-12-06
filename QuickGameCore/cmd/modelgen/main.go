// modelgen 从 Go 实体生成注册代码与关系表迁移；显式 -schema 保留旧 JSON 工具兼容。
package main

import (
	"bytes"
	"flag"
	"fmt"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/internal/modelgen"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/modeldata"
	"io"
	"os"
	"path/filepath"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run 默认读取 Go 实体；-check 只检查产物，不修改工作区。
func run(args []string) error {
	f := flag.NewFlagSet("modelgen", flag.ContinueOnError)
	schema := f.String("schema", "", "旧版 JSON 模型声明（兼容模式）")
	source := f.String("source", "models", "Go 实体源码目录")
	migrations := f.String("migrations", "internal/storage/postgres/migrations", "SQL 迁移目录")
	out := f.String("out", "", "生成 Go 文件，默认源码目录/entities_gen.go")
	check := f.Bool("check", false, "检查产物是否过期")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	if *schema == "" {
		return runEntities(*source, *out, *migrations, *check)
	}
	if *out == "" {
		*out = "gen/models/models_gen.go"
	}
	input, err := os.Open(*schema)
	if err != nil {
		return err
	}
	defer input.Close()
	raw, err := io.ReadAll(io.LimitReader(input, modeldata.MaxBytes+1))
	if err != nil {
		return err
	}
	code, err := modelgen.Generate(raw)
	if err != nil {
		return err
	}
	if *check {
		old, err := os.ReadFile(*out)
		if err != nil {
			return err
		}
		if !bytes.Equal(old, code) {
			return fmt.Errorf("stale generated model: run make generate-models")
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(*out), ".modelgen-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(code); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), *out)
}
