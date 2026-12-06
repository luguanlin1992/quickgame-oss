package architecture

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// 包含命令、internal 包、生成包和测试，检查 Core 独立构建时的完整依赖图。
func TestCoreDependencyBoundary(t *testing.T) {
	cmd := exec.Command("go", "list", "-mod=readonly", "-deps", "-test", "-json=ImportPath", "./...")
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("list Core dependencies: %v\n%s", err, stderr.Bytes())
	}

	const core = "github.com/luguanlin1992/quickgame-oss/QuickGameCore/"
	decoder := json.NewDecoder(bytes.NewReader(out))
	for {
		var pkg struct{ ImportPath string }
		err := decoder.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		importPath, _, _ := strings.Cut(pkg.ImportPath, " ")
		prefix := importPath + "/"
		switch {
		case strings.HasPrefix(prefix, "example.local/"),
			strings.HasPrefix(prefix, core+"internal/game/"),
			strings.HasPrefix(prefix, core+"gen/") && !strings.HasPrefix(prefix, core+"gen/framework/"):
			t.Errorf("Core contains or imports a business package: %s", pkg.ImportPath)
		}
	}
}
