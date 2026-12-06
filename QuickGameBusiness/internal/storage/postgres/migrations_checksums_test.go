package postgres

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

// 历史迁移属于已部署数据库契约，移动 module 不得改变内容。
func TestMigrationContentsPreserved(t *testing.T) {
	want := map[string]string{"003_ownership.sql": "d1f8b14f85fc5381c43f1fac110b7035a599cb8227ee729101f3e7fd9491a265", "002_components.sql": "058cb5c0c9a989c1c920b27c3618891725a473007e6aa4db7e3d8a7892ab2e0f", "001_initial.sql": "2656a72744d9cd57e50b2e29524e06615e13c17ea1c262a7341a08acbb84022a"}
	for name, digest := range want {
		raw, err := migrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != digest {
			t.Fatalf("migration %s changed", name)
		}
	}
}
