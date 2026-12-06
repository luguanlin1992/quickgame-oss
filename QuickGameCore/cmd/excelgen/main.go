// excelgen 读取独立路径配置，将 Excel 工作簿生成 JSON 或 Go 代码。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/internal/excelgen"
)

func main() {
	config := flag.String("config", "", "路径配置文件，默认读取可执行文件旁的 excelgen.json")
	mode := flag.String("mode", "both", "生成模式，可选 both、json、go")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "用法 %s [选项] [工作簿名.xlsx ...]\n", filepath.Base(os.Args[0]))
		flag.PrintDefaults()
	}
	flag.Parse()

	if *config == "" {
		executable, err := os.Executable()
		if err != nil {
			fail(err)
		}
		*config = filepath.Join(filepath.Dir(executable), "excelgen.json")
	}
	if err := excelgen.Generate(*config, *mode, flag.Args()...); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
