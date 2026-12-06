// protocolgen 从协议注释生成消息、注册与业务骨架，供独立游戏 module 使用。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/internal/protocolgen"
)

func main() {
	if e := run(os.Args[1:], os.Stderr); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func run(args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("protocolgen", flag.ContinueOnError)
	flags.SetOutput(stderr)
	defaultConfig := "protocolgen.json"
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "protocolgen.json")
		if _, err := os.Stat(sibling); err == nil {
			defaultConfig = sibling
		}
	}
	config := flags.String("config", defaultConfig, "游戏项目生成配置")
	protoc := flags.String("protoc", os.Getenv("PROTOC"), "protoc 可执行文件路径")
	check := flags.Bool("check", false, "只读检查生成结果是否过期")
	if e := flags.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return nil
		}
		return e
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("不接受位置参数: %v", flags.Args())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return protocolgen.Run(ctx, *config, *protoc, *check)
}
