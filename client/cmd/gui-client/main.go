// gui-client 启动 demo 的 Fyne 原生协议调试客户端。
package main

import (
	"fmt"
	"os"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	client := newApp()
	client.buildWindow().ShowAndRun()
	return nil
}
