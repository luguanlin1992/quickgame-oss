// gamegen 离线生成策划表类型和版本化数据包。
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/gamedata"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/internal/configgen"
)

type output struct {
	path string
	data []byte
}

func main() {
	if err := run(os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run 读取表结构与 CSV 或 XLSX，完成校验后写入代码和版本化数据包。
func run(args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("gamegen", flag.ContinueOnError)
	flags.SetOutput(stderr)
	schemaPath := flags.String("schema", "configs/schema/game.json", "表结构 JSON")
	sourcePath := flags.String("source", "configs/source", "源表目录")
	formatName := flags.String("format", "csv", "源格式：csv 或 xlsx")
	outPath := flags.String("out", "gen/tables", "生成 Go 包目录")
	distPath := flags.String("dist", filepath.Join("configs", "dist", gamedata.ManifestName), "发布清单路径，各表 JSON 写入同目录")
	check := flags.Bool("check", false, "仅校验生成产物是否与源文件一致")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	f, err := os.Open(*schemaPath)
	if err != nil {
		return err
	}
	raw, err := gamedata.ReadFile(f)
	_ = f.Close()
	if err != nil {
		return err
	}
	schema, err := gamedata.DecodeSchema(raw)
	if err != nil {
		return err
	}
	var code, data []byte
	switch *formatName {
	case "csv":
		code, data, err = configgen.Generate(schema, os.DirFS(*sourcePath))
	case "xlsx":
		code, data, err = configgen.GenerateExcel(schema, *sourcePath)
	default:
		return fmt.Errorf("unsupported source format %q (want csv or xlsx)", *formatName)
	}
	if err != nil {
		return err
	}
	index, tables, err := gamedata.SplitPackage(data)
	if err != nil {
		return err
	}
	embeddedDir, distDir := filepath.Join(*outPath, "data"), filepath.Dir(*distPath)
	outputs := []output{{filepath.Join(*outPath, "tables_gen.go"), code}}
	for _, table := range schema.Tables {
		name := table.Name + ".json"
		outputs = append(outputs, output{filepath.Join(embeddedDir, name), tables[table.Name]}, output{filepath.Join(distDir, name), tables[table.Name]})
	}
	outputs = append(outputs, output{filepath.Join(embeddedDir, gamedata.ManifestName), index}, output{*distPath, index})
	if *check {
		for _, out := range outputs {
			got, err := os.ReadFile(out.path)
			if err != nil {
				return err
			}
			if !bytes.Equal(got, out.data) {
				return fmt.Errorf("%s is stale; run make generate-config", out.path)
			}
		}
		return nil
	}
	return publishOutputs(outputs)
}

// publishOutputs 先写完临时文件，再按顺序替换目标。清单在逐表文件之后更新。
func publishOutputs(outputs []output) error {
	stagingDirs := make(map[string]string)
	scheduled := make(map[string][]byte, len(outputs))
	type rename struct{ from, to string }
	pending := make([]rename, 0, len(outputs))
	for _, out := range outputs {
		parent, err := filepath.Abs(filepath.Dir(out.path))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(parent, 0755); err != nil {
			return err
		}
		dir, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return err
		}
		name := filepath.Base(out.path)
		target := filepath.Join(dir, name)
		if data, exists := scheduled[target]; exists {
			if bytes.Equal(data, out.data) {
				continue
			}
			return fmt.Errorf("overlapping output path: %s", target)
		}
		info, err := os.Lstat(target)
		if err == nil && info.IsDir() {
			return fmt.Errorf("output path is a directory: %s", target)
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		stage, exists := stagingDirs[dir]
		if !exists {
			stage, err = os.MkdirTemp(dir, ".gamegen-*")
			if err != nil {
				return err
			}
			defer os.RemoveAll(stage)
			stagingDirs[dir] = stage
		}
		source := filepath.Join(stage, name)
		// 使用实际文件名暂存，目标文件系统会拒绝同名或大小写别名。
		f, err := os.OpenFile(source, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return fmt.Errorf("stage %s: %w", target, err)
		}
		_, writeErr := f.Write(out.data)
		if writeErr == nil {
			writeErr = f.Chmod(0644)
		}
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
		scheduled[target] = out.data
		pending = append(pending, rename{source, target})
	}
	for _, move := range pending {
		if err := os.Rename(move.from, move.to); err != nil {
			return err
		}
	}
	return nil
}
