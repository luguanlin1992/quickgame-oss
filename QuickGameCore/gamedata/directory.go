package gamedata

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sort"
)

// ReadDirectory 按文件名顺序读取目录内容，并返回稳定的 SHA-256 版本摘要。
func ReadDirectory(fsys fs.FS, names []string) (map[string][]byte, string, error) {
	ordered := append([]string(nil), names...)
	sort.Strings(ordered)
	files := make(map[string][]byte, len(ordered))
	h := sha256.New()
	for _, name := range ordered {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %w", name, err)
		}
		files[name] = data
		fmt.Fprintf(h, "%d:%s%d:", len(name), name, len(data))
		_, _ = h.Write(data)
	}
	return files, hex.EncodeToString(h.Sum(nil)), nil
}
