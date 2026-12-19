package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrokenPaperGlobalIsKeptAsideAndTheServerStillStarts(t *testing.T) {
	dir := t.TempDir()
	const secret = "s3cret-forwarding-key"
	broken := "proxies:\n  velocity:\n    secret: " + secret + "\n\tmy-setting: [unclosed\n"
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config", "paper-global.yml"), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := writePaperGlobal(dir, secret); err != nil {
		t.Fatalf("a malformed paper-global.yml blocks the start: %v", err)
	}
	aside, err := os.ReadFile(filepath.Join(dir, "config", "paper-global.yml.invalid"))
	if err != nil {
		t.Fatalf("the owner's malformed file was not kept: %v", err)
	}
	if !strings.Contains(string(aside), "my-setting: [unclosed") || strings.Contains(string(aside), secret) {
		t.Fatalf("kept file should hold the owner's text without the forwarding secret:\n%s", aside)
	}
	fresh, err := readYAMLMap(filepath.Join(dir, "config", "paper-global.yml"))
	if err != nil {
		t.Fatal(err)
	}
	velocity, _ := fresh["proxies"].(map[string]any)["velocity"].(map[string]any)
	if velocity["secret"] != secret || velocity["enabled"] != true {
		t.Fatalf("regenerated file lacks forwarding: %v", fresh)
	}
}
