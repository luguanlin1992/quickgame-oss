package tables

import (
	"embed"
	"io/fs"
)

//go:embed data/*.json
var bundledData embed.FS

// EmbeddedFS 返回最小项目随包发布的 Excel 生成数据。
func EmbeddedFS() fs.FS {
	sub, err := fs.Sub(bundledData, "data")
	if err != nil {
		panic(err)
	}
	return sub
}
