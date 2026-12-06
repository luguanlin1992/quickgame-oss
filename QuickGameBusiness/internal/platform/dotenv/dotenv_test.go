package dotenv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSetsMissingVariablesWithoutOverwritingExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte("GAME_DOTENV_TEST_NEW=from-file\nGAME_DOTENV_TEST_EXISTING=from-file\n# comment\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GAME_DOTENV_TEST_EXISTING", "from-environment")
	if err := Load(path); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("GAME_DOTENV_TEST_NEW"); got != "from-file" {
		t.Fatalf("new variable: %q", got)
	}
	if got := os.Getenv("GAME_DOTENV_TEST_EXISTING"); got != "from-environment" {
		t.Fatalf("existing variable overwritten: %q", got)
	}
}

func TestLoadSceneGivesInstanceValuesPrecedenceOverCommonButNotEnvironment(t *testing.T) {
	dir := t.TempDir()
	common, instance := filepath.Join(dir, "common.env"), filepath.Join(dir, "room.env")
	if err := os.WriteFile(common, []byte("GAME_LAYERED_TEST=common\nGAME_LAYERED_ENV_TEST=common\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(instance, []byte("GAME_LAYERED_TEST=instance\nGAME_LAYERED_ENV_TEST=instance\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GAME_LAYERED_ENV_TEST", "shell")
	if err := LoadScene(common, instance); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("GAME_LAYERED_TEST"); got != "instance" {
		t.Fatalf("instance precedence = %q", got)
	}
	if got := os.Getenv("GAME_LAYERED_ENV_TEST"); got != "shell" {
		t.Fatalf("shell environment precedence = %q", got)
	}
}

func TestLoadSceneRequiresExplicitInstanceFile(t *testing.T) {
	if err := LoadScene(filepath.Join(t.TempDir(), "optional.env"), filepath.Join(t.TempDir(), "missing-instance.env")); err == nil {
		t.Fatal("missing explicit scene instance config was accepted")
	}
}
