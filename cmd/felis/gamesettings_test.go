package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"felis.lolicon.best/internal/fileedit"
)

func TestAFormerOperatorStaysRemovedAfterTheListWasClearedOrDeleted(t *testing.T) {
	const operators = `[{"uuid":"069a79f4-44e9-4726-a5be-fca90e38aaf5","name":"Notch","level":4}]`
	sum := sha256.Sum256(nil)
	empty := &fileedit.Upload{
		SHA256: hex.EncodeToString(sum[:]),
		Open:   func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("")), nil },
	}
	for how, req := range map[string]fileedit.Request{
		"saved without content":  {Op: fileedit.OpWrite, Path: "ops.json", Content: []byte("\n")},
		"replaced by empty file": {Op: fileedit.OpUpload, Path: "ops.json", Overwrite: true, Upload: empty},
		"deleted":                {Op: fileedit.OpDelete, Path: "ops.json"},
	} {
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			list := filepath.Join(dir, "ops.json")
			start := func() {
				t.Helper()
				if rc := cmdInitForwarding([]string{"-data", dir}, io.Discard, os.Stderr); rc != 0 {
					t.Fatalf("the start step ended with %d", rc)
				}
			}
			if err := os.WriteFile(list, []byte(operators), 0o644); err != nil {
				t.Fatal(err)
			}
			start()
			if res, err := fileedit.Execute(dir, req); err != nil || res.Code != "" {
				t.Fatalf("%s: %+v, %v", how, res, err)
			}
			start()
			// The game writes the list anew, and the host goes down during that.
			if err := os.WriteFile(list, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			start()
			if got, err := os.ReadFile(list); err != nil || strings.Contains(string(got), "Notch") {
				t.Fatalf("a list %s names its former operator again: %s (%v)", how, got, err)
			}
		})
	}
}

func TestSettingsEmptiedByAPowerFailureComeBackAtTheNextStart(t *testing.T) {
	const secret, rcon = "s3cret-forwarding-key", "rcon-password-of-this-server"
	t.Setenv(forwardingSecretEnv, secret)
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		t.Helper()
		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(content)
	}
	start := func() {
		t.Helper()
		if rc := cmdInitForwarding([]string{"-data", dir}, io.Discard, os.Stderr); rc != 0 {
			t.Fatalf("the start step ended with %d", rc)
		}
	}
	const bans = `[{"uuid":"069a79f4-44e9-4726-a5be-fca90e38aaf5","name":"Notch"}]`
	write("server.properties", "motd=Our server\nlevel-name=survival\nrcon.password="+rcon+"\n")
	write("config/paper-global.yml", "misc:\n  max-joins-per-tick: 3\n")
	write("banned-players.json", bans+"\n")
	write("spigot.yml", "settings:\n  restart-on-crash: false\n")
	write("whitelist.json", "[]")
	start()

	err := filepath.WalkDir(filepath.Join(dir, keptSettingsDir), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if content, _ := os.ReadFile(path); strings.Contains(string(content), secret) || strings.Contains(string(content), rcon) {
			t.Errorf("the copy %s holds a credential", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	write("server.properties", "")
	write("config/paper-global.yml", "\x00\x00\x00\x00")
	write("banned-players.json", bans[:40])
	write("whitelist.json", `[{"uuid":"853c80ef-3c37-49fd-aa49-938b674adae6","name":"jeb_"}]`)
	if err := os.Remove(filepath.Join(dir, "spigot.yml")); err != nil {
		t.Fatal(err)
	}
	start()

	if got := read("server.properties"); !strings.Contains(got, "motd=Our server\n") || !strings.Contains(got, "level-name=survival\n") {
		t.Errorf("server.properties lost the owner's settings:\n%s", got)
	}
	if got := read("config/paper-global.yml"); !strings.Contains(got, "max-joins-per-tick: 3") || !strings.Contains(got, secret) {
		t.Errorf("paper-global.yml lost the owner's settings or the forwarding secret:\n%s", got)
	}
	if got := strings.TrimSpace(read("banned-players.json")); got != bans {
		t.Errorf("the ban list is %s", got)
	}
	if got := read("banned-players.json.invalid"); got != bans[:40] {
		t.Errorf("the cut-off ban list was not kept aside: %s", got)
	}
	if got := read("whitelist.json"); !strings.Contains(got, "jeb_") {
		t.Errorf("an intact allowlist was replaced by an older one: %s", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "spigot.yml")); !os.IsNotExist(err) {
		t.Errorf("a file the owner deleted came back: %v", err)
	}
}
