package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")

	content := `
# comment line
DISCORD_TOKEN=abc.def== # inline comment
export DISCORD_GUILD_ID="123456789"
SINGLE='literal # not comment \n'
DOUBLE="line1\nline2\"quoted\""
HASH_VALUE=foo#bar
EXISTING=from_file
`
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp .env: %v", err)
	}

	t.Setenv("EXISTING", "from_env")
	for _, key := range []string{"DISCORD_TOKEN", "DISCORD_GUILD_ID", "SINGLE", "DOUBLE", "HASH_VALUE"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
	}

	if err := loadDotEnv(envPath); err != nil {
		t.Fatalf("loadDotEnv returned error: %v", err)
	}

	want := map[string]string{
		"DISCORD_TOKEN":    "abc.def==",
		"DISCORD_GUILD_ID": "123456789",
		"SINGLE":           `literal # not comment \n`,
		"DOUBLE":           "line1\nline2\"quoted\"",
		"HASH_VALUE":       "foo#bar",
		"EXISTING":         "from_env",
	}

	for key, expected := range want {
		if got := os.Getenv(key); got != expected {
			t.Errorf("%s = %q, want %q", key, got, expected)
		}
	}
}

func TestLoadDotEnvMissingFile(t *testing.T) {
	if err := loadDotEnv(filepath.Join(t.TempDir(), ".env")); err != nil {
		t.Fatalf("expected missing file to be ignored, got: %v", err)
	}
}

func TestLoadDotEnvInvalidLine(t *testing.T) {
	envPath := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envPath, []byte("BROKEN_LINE\n"), 0o600); err != nil {
		t.Fatalf("write temp .env: %v", err)
	}

	if err := loadDotEnv(envPath); err == nil {
		t.Fatal("expected error for invalid line, got nil")
	}
}
