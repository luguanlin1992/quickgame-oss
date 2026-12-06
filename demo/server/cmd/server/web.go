package main

import (
	"errors"
	"io/fs"
	"net/http"
)

func webHandler(files fs.FS) (http.Handler, error) {
	entry, err := fs.Stat(files, "index.html")
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() || entry.Size() == 0 {
		return nil, errors.New("index.html 必须是非空的普通文件")
	}
	assets := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		assets.ServeHTTP(w, r)
	}), nil
}
