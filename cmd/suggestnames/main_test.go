package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTestConfig(t *testing.T, dir, key string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0755); err != nil {
		t.Fatal(err)
	}
	content := `{"places-api-key": "` + key + `"}`
	if err := os.WriteFile(filepath.Join(dir, "config", "config.json"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveAPIKeyFromConfig(t *testing.T) {
	dir := t.TempDir()
	writeTestConfig(t, dir, "config-key")
	t.Chdir(dir)
	if got := resolveAPIKey(); got != "config-key" {
		t.Errorf("config key should be used, got %q", got)
	}
}

func TestResolveAPIKeyNoConfig(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if got := resolveAPIKey(); got != "" {
		t.Errorf("expected empty key with no config file, got %q", got)
	}
}

func TestResolveAPIKeyInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config", "config.json"), []byte(`{"places-api-key": `), 0644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	if got := resolveAPIKey(); got != "" {
		t.Errorf("expected empty key with invalid config JSON, got %q", got)
	}
}
