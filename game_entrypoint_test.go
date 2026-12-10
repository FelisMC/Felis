package felis

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func readGameStackFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

// Login rewrites its player cap every boot; lobby seeds it only when absent.

func runEntrypoint(t *testing.T, name, runtimeVar string, files []string, props string, env ...string) string {
	t.Helper()
	root := t.TempDir()
	runtime, data, bin := filepath.Join(root, "image"), filepath.Join(root, "data"), filepath.Join(root, "bin")
	for _, f := range files {
		p := filepath.Join(runtime, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("jar"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{data, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if props != "" {
		if err := os.WriteFile(filepath.Join(data, "server.properties"), []byte(props), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	java := "#!/bin/sh\nprintf '%s\\n' \"$$\" > \"$FELIS_TEST_JAVA_PID\"\ncat > \"$FELIS_TEST_JAVA_INPUT\"\n"
	if err := os.WriteFile(filepath.Join(bin, "java"), []byte(java), 0o755); err != nil {
		t.Fatal(err)
	}

	script := readGameStackFile(t, name)
	for old, repl := range map[string]string{
		runtimeVar:         `RUNTIME_DIR="` + runtime + `"`,
		`DATA_DIR="/data"`: `DATA_DIR="` + data + `"`,
	} {
		if !strings.Contains(script, old) {
			t.Fatalf("%s no longer sets %s", name, old)
		}
		script = strings.Replace(script, old, repl, 1)
	}
	path := filepath.Join(root, "entrypoint.sh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", path)
	const input = "say console input 世界\nlist\n"
	cmd.Stdin = strings.NewReader(input)
	pidPath, inputPath := filepath.Join(root, "java.pid"), filepath.Join(root, "java.stdin")
	cmd.Env = append([]string{"PATH=" + bin + ":" + os.Getenv("PATH"), "FELIS_FORWARDING_SECRET=fwd-test",
		"FELIS_TEST_JAVA_PID=" + pidPath, "FELIS_TEST_JAVA_INPUT=" + inputPath}, env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s failed: %v\n%s", name, err, out)
	}
	pid, err := os.ReadFile(pidPath)
	if err != nil || strings.TrimSpace(string(pid)) != strconv.Itoa(cmd.Process.Pid) {
		t.Fatalf("%s did not exec Java in the entrypoint process: pid=%q err=%v", name, pid, err)
	}
	stdin, err := os.ReadFile(inputPath)
	if err != nil || string(stdin) != input {
		t.Fatalf("%s Java stdin = %q, err=%v", name, stdin, err)
	}
	got, err := os.ReadFile(filepath.Join(data, "server.properties"))
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

// propLines lists the key's lines, so a key written twice shows up as two.
func propLines(props, key string) []string {
	var out []string
	for _, line := range strings.Split(props, "\n") {
		if strings.HasPrefix(line, key+"=") {
			out = append(out, line)
		}
	}
	return out
}

func assertProp(t *testing.T, props, key, want string) {
	t.Helper()
	got := propLines(props, key)
	if len(got) != 1 || got[0] != key+"="+want {
		t.Errorf("%s: got %q, want exactly [%s=%s]\nserver.properties:\n%s", key, got, key, want, props)
	}
}

var lobbyImage = []string{"paper.jar", "plugins/felis-paper.jar", "plugins/LuckPerms.jar"}

func TestLobbyEntrypointSeedsAndPreservesThePlayerCap(t *testing.T) {
	t.Run("preserves an administrator capacity", func(t *testing.T) {
		props := runEntrypoint(t, "deploy/lobby/entrypoint.sh", `RUNTIME_DIR="/paper"`, lobbyImage,
			"#Minecraft server properties\nmax-players=20\nmotd=Kept as it was\n", "EULA=TRUE")
		assertProp(t, props, "max-players", "20")
		assertProp(t, props, "motd", "Kept as it was")
	})
	t.Run("on a first boot", func(t *testing.T) {
		props := runEntrypoint(t, "deploy/lobby/entrypoint.sh", `RUNTIME_DIR="/paper"`, lobbyImage, "", "EULA=TRUE")
		assertProp(t, props, "max-players", "200")
		assertProp(t, props, "online-mode", "false")
	})
}

func TestLobbyEntrypointWritesTheRconPasswordVerbatim(t *testing.T) {
	const password = `a|b\c&d/e`
	props := runEntrypoint(t, "deploy/lobby/entrypoint.sh", `RUNTIME_DIR="/paper"`, lobbyImage,
		"enable-rcon=false\nrcon.password=stale\n", "EULA=TRUE", "RCON_PASSWORD="+password)
	assertProp(t, props, "enable-rcon", "true")
	assertProp(t, props, "rcon.password", password)
}

var limboImage = []string{"Limbo.jar", "plugins/felis-limbo.jar"}

func TestGameEntrypointsPassStdinToJava(t *testing.T) {
	for _, tc := range []struct {
		name, runtime string
		files         []string
		env           []string
	}{
		{"paper", `RUNTIME_DIR="/paper"`, []string{"paper.jar"}, []string{"EULA=TRUE"}},
		{"lobby", `RUNTIME_DIR="/paper"`, lobbyImage, []string{"EULA=TRUE"}},
		{"limbo", `RUNTIME_DIR="/limbo"`, limboImage, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runEntrypoint(t, "deploy/"+tc.name+"/entrypoint.sh", tc.runtime, tc.files, "", tc.env...)
		})
	}
}

func TestPaperEntrypointsRequireEULA(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
	}{
		{"paper", []string{"paper.jar"}},
		{"lobby", lobbyImage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scriptPath := "deploy/" + tc.name + "/entrypoint.sh"
			setup := func(t *testing.T, existingEULA string) (string, string, string, string) {
				t.Helper()
				root := t.TempDir()
				runtime, data, bin := filepath.Join(root, "image"), filepath.Join(root, "data"), filepath.Join(root, "bin")
				for _, f := range tc.files {
					p := filepath.Join(runtime, f)
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte("jar"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				for _, d := range []string{data, bin} {
					if err := os.MkdirAll(d, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				if existingEULA != "" {
					if err := os.WriteFile(filepath.Join(data, "eula.txt"), []byte(existingEULA), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				marker := filepath.Join(root, "java.ran")
				java := "#!/bin/sh\n: > \"$FELIS_TEST_JAVA_RAN\"\n"
				if err := os.WriteFile(filepath.Join(bin, "java"), []byte(java), 0o755); err != nil {
					t.Fatal(err)
				}
				script := readGameStackFile(t, scriptPath)
				script = strings.Replace(script, `RUNTIME_DIR="/paper"`, `RUNTIME_DIR="`+runtime+`"`, 1)
				script = strings.Replace(script, `DATA_DIR="/data"`, `DATA_DIR="`+data+`"`, 1)
				p := filepath.Join(root, "entrypoint.sh")
				if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
				return p, bin, data, marker
			}

			for _, val := range []string{"", "false"} {
				p, bin, _, marker := setup(t, "")
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				cmd := exec.CommandContext(ctx, "sh", p)
				env := []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "FELIS_FORWARDING_SECRET=fwd-test", "FELIS_TEST_JAVA_RAN=" + marker}
				if val != "" {
					env = append(env, "EULA="+val)
				}
				cmd.Env = env
				out, err := cmd.CombinedOutput()
				cancel()
				if err == nil {
					t.Fatalf("%s with EULA=%q unexpectedly succeeded", tc.name, val)
				}
				if !strings.Contains(string(out), "https://aka.ms/MinecraftEULA") {
					t.Fatalf("%s error output missing EULA URL: %s", tc.name, out)
				}
				if _, statErr := os.Stat(marker); statErr == nil {
					t.Fatalf("%s executed java without EULA acceptance", tc.name)
				}
			}

			p, bin, data, marker := setup(t, "")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			cmd := exec.CommandContext(ctx, "sh", p)
			cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "FELIS_FORWARDING_SECRET=fwd-test", "FELIS_TEST_JAVA_RAN=" + marker, "EULA=TRUE"}
			out, err := cmd.CombinedOutput()
			cancel()
			if err != nil {
				t.Fatalf("%s with EULA=TRUE failed: %v\n%s", tc.name, err, out)
			}
			if b, err := os.ReadFile(filepath.Join(data, "eula.txt")); err != nil || string(b) != "eula=true\n" {
				t.Fatalf("%s eula.txt = %q, err=%v", tc.name, b, err)
			}

			p2, bin2, _, marker2 := setup(t, "eula=true\n")
			ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
			cmd2 := exec.CommandContext(ctx2, "sh", p2)
			cmd2.Env = []string{"PATH=" + bin2 + ":" + os.Getenv("PATH"), "FELIS_FORWARDING_SECRET=fwd-test", "FELIS_TEST_JAVA_RAN=" + marker2}
			out2, err2 := cmd2.CombinedOutput()
			cancel2()
			if err2 != nil {
				t.Fatalf("%s with existing eula.txt failed: %v\n%s", tc.name, err2, out2)
			}
			if _, statErr := os.Stat(marker2); statErr != nil {
				t.Fatalf("%s did not execute java with existing eula.txt", tc.name)
			}
		})
	}
}

func TestLimboEntrypointNeverCapsTheGate(t *testing.T) {
	t.Run("over a cap left on the volume", func(t *testing.T) {
		props := runEntrypoint(t, "deploy/limbo/entrypoint.sh", `RUNTIME_DIR="/limbo"`, limboImage,
			"max-players=10\nlevel-name=world;spawn.schem\n")
		assertProp(t, props, "max-players", "-1")
		assertProp(t, props, "level-name", "world;spawn.schem")
		assertProp(t, props, "velocity-modern", "true")
	})
	t.Run("on a first boot", func(t *testing.T) {
		props := runEntrypoint(t, "deploy/limbo/entrypoint.sh", `RUNTIME_DIR="/limbo"`, limboImage, "")
		assertProp(t, props, "max-players", "-1")
		assertProp(t, props, "forwarding-secrets", "fwd-test")
	})
}
