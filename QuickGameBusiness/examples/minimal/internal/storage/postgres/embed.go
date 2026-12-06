package postgres

import (
	"embed"
	"io/fs"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations 返回随项目源码发布的 modelgen 迁移。
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, ".")
	if err != nil {
		panic(err)
	}
	return sub
}
