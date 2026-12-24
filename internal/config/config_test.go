package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func decodeText(t *testing.T, text string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "felis.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return decodeConfig(path)
}

func TestDecodeKeepsConfigOfEarlierReleases(t *testing.T) {
	cfg, err := decodeText(t, "[registry]\nurl = \"registry.felis.svc:5000\"\nkaniko_image = \"registry.felis.svc:5000/mirror/kaniko-executor:v1.24.0\"\n")
	if err != nil {
		t.Fatalf("a file written by an earlier release is refused: %v", err)
	}
	if cfg.Registry.URL != "registry.felis.svc:5000" {
		t.Fatalf("registry.url = %q", cfg.Registry.URL)
	}

	_, err = decodeText(t, "[registry]\nkaniko_image = \"\"\nbuildkit_imgae = \"typo\"\n")
	if err == nil || !strings.Contains(err.Error(), "registry.buildkit_imgae") || strings.Contains(err.Error(), "kaniko_image") {
		t.Fatalf("a misspelt key must be the only one refused, got %v", err)
	}
}
