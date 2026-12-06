package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadServerEnvInstanceCanClearCommonSceneAddress(t *testing.T) {
	dir := t.TempDir()
	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldDir) })

	// 清理宿主环境，确保测试仅覆盖实例文件对公共默认值的显式清空。
	for _, key := range []string{"GAME_SCENE_ADDR", "GAME_SCENE_DISCOVERY", "GAME_SCENE_RPC_KEY", "GAME_ETCD_ENDPOINTS"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("GAME_SCENE_ADDR=127.0.0.1:9020\n"), 0600); err != nil {
		t.Fatal(err)
	}
	instancePath := filepath.Join(dir, "server.env")
	if err := os.WriteFile(instancePath, []byte("GAME_SCENE_DISCOVERY=true\nGAME_SCENE_ADDR=\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := loadServerEnv(instancePath, true); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("GAME_SCENE_ADDR"); got != "" {
		t.Fatalf("instance GAME_SCENE_ADDR = %q, want it to clear the common fixed address", got)
	}
	if got := os.Getenv("GAME_SCENE_DISCOVERY"); got != "true" {
		t.Fatalf("instance GAME_SCENE_DISCOVERY = %q, want true", got)
	}
}

func TestDiscoveryInstanceTemplatesClearCommonSceneAddress(t *testing.T) {
	for _, instance := range []string{"server-1", "server-2"} {
		t.Run(instance, func(t *testing.T) {
			tempDir := t.TempDir()
			templatePath := filepath.Join("..", "..", "instances", instance+".env.example")
			data, err := os.ReadFile(templatePath)
			if err != nil {
				t.Fatal(err)
			}
			instancePath := filepath.Join(tempDir, "instance.env")
			if err := os.WriteFile(instancePath, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tempDir, ".env"), []byte("GAME_SCENE_ADDR=127.0.0.1:9020\n"), 0600); err != nil {
				t.Fatal(err)
			}

			oldDir, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chdir(tempDir); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chdir(oldDir) })
			for _, key := range []string{"GAME_SCENE_ADDR", "GAME_SCENE_DISCOVERY"} {
				t.Setenv(key, "")
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}

			if err := loadServerEnv(instancePath, true); err != nil {
				t.Fatal(err)
			}
			if got := os.Getenv("GAME_SCENE_DISCOVERY"); got != "true" {
				t.Errorf("GAME_SCENE_DISCOVERY = %q, want true", got)
			}
			if got := os.Getenv("GAME_SCENE_ADDR"); got != "" {
				t.Errorf("GAME_SCENE_ADDR = %q, want template to clear the common fixed address", got)
			}
		})
	}
}

func TestLoadServerEnvPriority(t *testing.T) {
	dir := t.TempDir()
	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldDir) })

	keys := []string{"GAME_SERVER_ENV_PRIORITY", "GAME_SERVER_ENV_INSTANCE_ONLY", "GAME_SERVER_ENV_COMMON_ONLY", "GAME_SERVER_ENV_INSTANCE_OVERRIDE"}
	for _, key := range keys {
		_ = os.Unsetenv(key)
		key := key
		t.Cleanup(func() { _ = os.Unsetenv(key) })
	}
	t.Setenv("GAME_SERVER_ENV_PRIORITY", "from-process")
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("GAME_SERVER_ENV_PRIORITY=from-common\nGAME_SERVER_ENV_COMMON_ONLY=from-common\nGAME_SERVER_ENV_INSTANCE_OVERRIDE=from-common\n"), 0600); err != nil {
		t.Fatal(err)
	}
	instancePath := filepath.Join(dir, "instance.env")
	if err := os.WriteFile(instancePath, []byte("GAME_SERVER_ENV_PRIORITY=from-instance\nGAME_SERVER_ENV_INSTANCE_ONLY=from-instance\nGAME_SERVER_ENV_INSTANCE_OVERRIDE=from-instance\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := loadServerEnv(instancePath, true); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"GAME_SERVER_ENV_PRIORITY":          "from-process",
		"GAME_SERVER_ENV_INSTANCE_ONLY":     "from-instance",
		"GAME_SERVER_ENV_COMMON_ONLY":       "from-common",
		"GAME_SERVER_ENV_INSTANCE_OVERRIDE": "from-instance",
	} {
		if got := os.Getenv(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestLoadServerEnvDefaultAllowsMissingFile(t *testing.T) {
	dir := t.TempDir()
	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldDir) })
	if err := loadServerEnv(".env", false); err != nil {
		t.Fatalf("default mode should allow a missing .env: %v", err)
	}
}

func TestLoadServerEnvRequiresExplicitFile(t *testing.T) {
	if err := loadServerEnv(filepath.Join(t.TempDir(), "missing.env"), true); err == nil {
		t.Fatal("explicitly selected environment file must exist")
	}
}
