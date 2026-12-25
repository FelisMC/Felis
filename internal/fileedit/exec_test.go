package fileedit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

// worldRoot builds a world with a file and a sibling directory outside it holding a secret; an escape shows up as the secret's contents.
func worldRoot(t *testing.T) (root, outside string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "world")
	outside = filepath.Join(base, "outside")
	for _, d := range []string{root, outside, filepath.Join(root, "config")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	write := func(p, content string) {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	write(filepath.Join(root, "server.properties"), "motd=hello\n")
	write(filepath.Join(root, "config", "paper.yml"), "verbose: false\n")
	write(filepath.Join(outside, "secret.txt"), "TOP-SECRET")
	return root, outside
}

// run executes one list, read or write the way the Job does.
func run(root, op, path string, content []byte, expect string) (Result, error) {
	return Execute(root, Request{Op: op, Path: path, Content: content, Expect: expect})
}

func TestExperienceConfigCannotWriteThroughSymlink(t *testing.T) {
	root, _ := worldRoot(t)
	if err := os.Symlink("server.properties", filepath.Join(root, "felis-experience.json")); err != nil {
		t.Fatal(err)
	}
	res, err := run(root, OpWrite, "felis-experience.json", []byte("{}"), "")
	if err != nil || res.Code != CodeBadPath {
		t.Fatalf("symlink write: result=%+v err=%v", res, err)
	}
	content, err := os.ReadFile(filepath.Join(root, "server.properties"))
	if err != nil || string(content) != "motd=hello\n" {
		t.Fatalf("live world file was changed: content=%q err=%v", content, err)
	}
}

func TestExecuteContainment(t *testing.T) {
	root, outside := worldRoot(t)

	// A symlink inside the world pointing outside it: a string-prefix check would allow it, os.Root does not.
	if err := os.Symlink(outside, filepath.Join(root, "escape-link")); err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}
	// The name a caller reads is itself a symlink to an absolute path outside the root.
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "planted.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	vectors := []struct {
		name string
		path string
	}{
		{"parent traversal", "../outside/secret.txt"},
		{"nested parent traversal", "config/../../outside/secret.txt"},
		{"absolute path", filepath.Join(outside, "secret.txt")},
		{"absolute path to etc", "/etc/passwd"},
		{"symlinked directory", "escape-link/secret.txt"},
		{"symlinked file", "planted.txt"},
		{"traversal past the filesystem root", "../../../../../../etc/passwd"},
	}

	for _, v := range vectors {
		t.Run("read "+v.name, func(t *testing.T) {
			res, err := run(root, OpRead, v.path, nil, "")
			if err != nil {
				t.Fatalf("Execute returned an infrastructure error, want a contained refusal: %v", err)
			}
			if res.Code == "" {
				t.Fatalf("path %q was ALLOWED (content=%q) — containment breached", v.path, res.Content)
			}
			if bytes.Contains(res.Content, []byte("TOP-SECRET")) {
				t.Fatalf("path %q leaked out-of-root content despite code %q", v.path, res.Code)
			}
		})
	}

	// A planted symlink must not turn a write into one to the file it points at.
	t.Run("write through a planted symlink is refused", func(t *testing.T) {
		res, err := run(root, OpWrite, "planted.txt", []byte("pwned"), "")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Code == "" {
			t.Fatal("write through a symlink leaving the root was ALLOWED")
		}
		b, err := os.ReadFile(filepath.Join(outside, "secret.txt"))
		if err != nil {
			t.Fatalf("read secret: %v", err)
		}
		if string(b) != "TOP-SECRET" {
			t.Fatalf("out-of-root file was MODIFIED through the symlink: %q", b)
		}
	})

	t.Run("write escaping by traversal is refused", func(t *testing.T) {
		res, err := run(root, OpWrite, "../outside/new.txt", []byte("pwned"), "")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Code == "" {
			t.Fatal("write via ../ was ALLOWED")
		}
		if _, err := os.Stat(filepath.Join(outside, "new.txt")); err == nil {
			t.Fatal("a file was created outside the world root")
		}
	})

	t.Run("list escaping by traversal is refused", func(t *testing.T) {
		res, err := run(root, OpList, "../outside", nil, "")
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Code == "" {
			t.Fatalf("listing outside the root was ALLOWED: %+v", res.Entries)
		}
	})
}

func TestReadRefusesTheForwardingSecret(t *testing.T) {
	root, _ := worldRoot(t)
	const secret = "secret: aVeryRealForwardingKey"
	if err := os.WriteFile(filepath.Join(root, "config", "paper-global.yml"),
		[]byte(secret), 0o644); err != nil {
		t.Fatalf("seed paper-global.yml: %v", err)
	}

	for _, spelling := range []string{
		"config/paper-global.yml",
		"./config/paper-global.yml",
		"config//paper-global.yml",
		"config/../config/paper-global.yml",
		"config/./paper-global.yml",
	} {
		res, err := run(root, OpRead, spelling, nil, "")
		if err != nil {
			t.Fatalf("%s: Execute: %v", spelling, err)
		}
		if res.Code != CodeBadPath {
			t.Errorf("%s: code = %q, want %q — an equivalent spelling must not bypass the denial",
				spelling, res.Code, CodeBadPath)
		}
		if strings.Contains(string(res.Content), "aVeryRealForwardingKey") {
			t.Errorf("%s: the forwarding secret leaked into the result", spelling)
		}
	}

	// The denial is exact: a neighbouring file stays readable.
	res, err := run(root, OpRead, "config/paper.yml", nil, "")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Code != "" {
		t.Errorf("config/paper.yml: code = %q, want success — the denial must not widen", res.Code)
	}

	// Writing it leaks nothing, so it stays allowed.
	res, err = run(root, OpWrite, "config/paper-global.yml", []byte("proxies: {}\n"), "")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Code != "" {
		t.Errorf("write code = %q, want success — only the read is denied", res.Code)
	}
}

func TestReadRedactsRconPassword(t *testing.T) {
	root := t.TempDir()
	props := "motd=hello\nrcon.password=hunter2\nrcon.port=25575\nenable-rcon=true\n"
	if err := os.WriteFile(filepath.Join(root, "server.properties"), []byte(props), 0o644); err != nil {
		t.Fatalf("write server.properties: %v", err)
	}
	// A same-named file in a subdirectory is not the real one: redaction keys off the cleaned path, and a plugin may keep its own server.properties anywhere in the volume.
	if err := os.MkdirAll(filepath.Join(root, "plugins"), 0o755); err != nil {
		t.Fatalf("mkdir plugins: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "plugins", "server.properties"), []byte("rcon.password=notmine\n"), 0o644); err != nil {
		t.Fatalf("write nested server.properties: %v", err)
	}

	res, err := run(root, OpRead, "server.properties", nil, "")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	// The hash is of the file on disk, which a save's expect_sha256 is checked against.
	if sum := sha256.Sum256([]byte(props)); res.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("sha256 = %s, want the hash of the file as stored", res.SHA256)
	}
	// The content digest is of the redacted copy handed out.
	if sum := sha256.Sum256(res.Content); res.ContentSHA256 != hex.EncodeToString(sum[:]) || res.ContentSHA256 == res.SHA256 {
		t.Fatalf("content_sha256 = %s, want the hash of the redacted copy (%x), apart from sha256 %s", res.ContentSHA256, sum, res.SHA256)
	}
	got := string(res.Content)
	if strings.Contains(got, "hunter2") {
		t.Fatalf("read returned the RCON password:\n%s", got)
	}
	if !strings.Contains(got, redactedValue) {
		t.Fatalf("read did not mark the password as withheld:\n%s", got)
	}
	// Redaction must leave the rest of the file readable.
	for _, keep := range []string{"motd=hello", "rcon.port=25575", "enable-rcon=true"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("redaction dropped %q from the file:\n%s", keep, got)
		}
	}

	nested, err := run(root, OpRead, "plugins/server.properties", nil, "")
	if err != nil {
		t.Fatalf("Execute nested: %v", err)
	}
	if !strings.Contains(string(nested.Content), "notmine") {
		t.Fatalf("a nested server.properties was redacted; only the world root's is the real one:\n%s", nested.Content)
	}
}

func TestReadGuardsLinksToGuardedFiles(t *testing.T) {
	root, _ := worldRoot(t)
	const secret = "secret: aVeryRealForwardingKey"
	if err := os.WriteFile(filepath.Join(root, "config", "paper-global.yml"), []byte(secret), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "server.properties"), []byte("motd=hi\nrcon.password=hunter2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlink(t, "config/paper-global.yml", filepath.Join(root, "sym.yml"))
	symlink(t, "config", filepath.Join(root, "cfg-link"))
	symlink(t, "server.properties", filepath.Join(root, "sym.properties"))
	for _, l := range [][2]string{
		{"config/paper-global.yml", "hard.yml"},
		{"server.properties", "hard.properties"},
	} {
		if err := os.Link(filepath.Join(root, l[0]), filepath.Join(root, l[1])); err != nil {
			t.Fatal(err)
		}
	}

	for _, name := range []string{"sym.yml", "cfg-link/paper-global.yml", "hard.yml"} {
		res, err := run(root, OpRead, name, nil, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.Code != CodeBadPath || strings.Contains(string(res.Content), "aVeryReal") {
			t.Errorf("%s: result = %+v, want bad_path and no secret", name, res)
		}
	}
	for _, name := range []string{"sym.properties", "hard.properties"} {
		res, err := run(root, OpRead, name, nil, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want := "motd=hi\nrcon.password=" + redactedValue + "\n"; res.Code != "" || string(res.Content) != want {
			t.Errorf("%s: result = %+v, want content %q", name, res, want)
		}
	}
}

func TestWriteIsAtomic(t *testing.T) {
	root, _ := worldRoot(t)
	props := filepath.Join(root, "server.properties")

	t.Run("a failed flush leaves the old file and no temporary", func(t *testing.T) {
		prev := syncWritten
		syncWritten = func(*os.File) error { return syscall.ENOSPC }
		defer func() { syncWritten = prev }()
		res, err := run(root, OpWrite, "server.properties", []byte("motd=half"), "")
		if err != nil || res.Code != CodeNoSpace {
			t.Fatalf("Execute = %+v, %v; want no_space", res, err)
		}
		if b, _ := os.ReadFile(props); string(b) != "motd=hello\n" {
			t.Fatalf("original became %q after a failed write", b)
		}
		assertNoTemporaries(t, root)
	})

	t.Run("the file keeps its mode", func(t *testing.T) {
		if err := os.Chmod(props, 0o600); err != nil {
			t.Fatal(err)
		}
		if res, err := run(root, OpWrite, "server.properties", []byte("motd=x\n"), ""); err != nil || res.Code != "" {
			t.Fatalf("write: %v / %+v", err, res)
		}
		info, err := os.Stat(props)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, want 0600 kept", info.Mode().Perm())
		}
		assertNoTemporaries(t, root)
	})

	t.Run("a name as long as a folder allows is written", func(t *testing.T) {
		long := strings.Repeat("n", NameMax-4) + ".yml"
		res, err := Execute(root, Request{Op: OpWrite, Path: "config/" + long, Content: []byte("a: 1\n"), CreateOnly: true})
		if err != nil || res.Code != "" {
			t.Fatalf("write a %d-byte name: %v / %+v", len(long), err, res)
		}
		if b, _ := os.ReadFile(filepath.Join(root, "config", long)); string(b) != "a: 1\n" {
			t.Fatalf("content = %q", b)
		}
		assertNoTemporaries(t, filepath.Join(root, "config"))
	})

	t.Run("a link inside the root is written through, not replaced", func(t *testing.T) {
		if err := os.Symlink("config/paper.yml", filepath.Join(root, "paper-link.yml")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if res, err := run(root, OpWrite, "paper-link.yml", []byte("verbose: true\n"), ""); err != nil || res.Code != "" {
			t.Fatalf("write: %v / %+v", err, res)
		}
		if b, _ := os.ReadFile(filepath.Join(root, "config", "paper.yml")); string(b) != "verbose: true\n" {
			t.Fatalf("link target = %q, want the new content", b)
		}
		if info, err := os.Lstat(filepath.Join(root, "paper-link.yml")); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("the link itself was replaced: %v %v", info, err)
		}
	})

	t.Run("a relative link climbing out of the root is refused", func(t *testing.T) {
		if err := os.Symlink("../../outside/secret.txt", filepath.Join(root, "config", "climb")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		res, err := run(root, OpWrite, "config/climb", []byte("pwned"), "")
		if err != nil || res.Code != CodeBadPath {
			t.Fatalf("Execute = %+v, %v; want bad_path", res, err)
		}
	})
}

func TestWriteDetectsConcurrentChange(t *testing.T) {
	root, _ := worldRoot(t)
	props := filepath.Join(root, "server.properties")
	if err := os.WriteFile(props, []byte("motd=hello\nrcon.password=hunter2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	read, err := run(root, OpRead, "server.properties", nil, "")
	if err != nil || read.Code != "" || len(read.SHA256) != 64 {
		t.Fatalf("read = %+v, %v; want content and a sha256", read, err)
	}
	// The hash is of the file on disk, or saving an unchanged server.properties would always conflict.
	if bytes.Contains(read.Content, []byte("hunter2")) {
		t.Fatal("rcon password was not redacted")
	}

	// Someone else saves in between.
	if err := os.WriteFile(props, []byte("motd=theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := run(root, OpWrite, "server.properties", []byte("motd=mine\n"), read.SHA256)
	if err != nil || res.Code != CodeConflict {
		t.Fatalf("stale write = %+v, %v; want a conflict", res, err)
	}
	if b, _ := os.ReadFile(props); string(b) != "motd=theirs\n" {
		t.Fatalf("stale write overwrote the other edit: %q", b)
	}
	if res.SHA256 != digest([]byte("motd=theirs\n")) {
		t.Fatalf("conflict sha256 = %q, want the file's current hash", res.SHA256)
	}

	// With the current hash the save lands and reports the new one.
	res, err = run(root, OpWrite, "server.properties", []byte("motd=mine\n"), res.SHA256)
	if err != nil || res.Code != "" || res.SHA256 != digest([]byte("motd=mine\n")) {
		t.Fatalf("fresh write = %+v, %v", res, err)
	}

	// A file deleted since it was read is a conflict too, never a silent re-create.
	if err := os.Remove(props); err != nil {
		t.Fatal(err)
	}
	res, err = run(root, OpWrite, "server.properties", []byte("motd=mine\n"), res.SHA256)
	if err != nil || res.Code != CodeConflict {
		t.Fatalf("write over a deleted file = %+v, %v; want a conflict", res, err)
	}
	if _, err := os.Stat(props); err == nil {
		t.Fatal("a conditional write re-created a deleted file")
	}
}

func TestSimultaneousSavesKeepOnlyOne(t *testing.T) {
	previous := syncWritten
	defer func() { syncWritten = previous }()

	for name, save := range map[string]func(root, content, expect string) Result{
		"edit": func(root, content, expect string) Result {
			res, _ := run(root, OpWrite, "config.yml", []byte(content), expect)
			return res
		},
		"create": func(root, content, _ string) Result {
			res, _ := Execute(root, Request{Op: OpWrite, Path: "new.yml", Content: []byte(content), CreateOnly: true})
			return res
		},
	} {
		t.Run(name, func(t *testing.T) {
			for range 50 {
				root, _ := worldRoot(t)
				if err := os.WriteFile(filepath.Join(root, "config.yml"), []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
				var written sync.WaitGroup
				written.Add(2)
				syncWritten = func(*os.File) error {
					written.Done()
					written.Wait()
					return nil
				}
				results := make([]Result, 2)
				var done sync.WaitGroup
				for i := range results {
					done.Go(func() { results[i] = save(root, fmt.Sprintf("editor %d", i), digest([]byte("old"))) })
				}
				done.Wait()
				if (results[0].Code == "") == (results[1].Code == "") {
					t.Fatalf("two saves of one version ended as %+v and %+v; want one of them refused", results[0], results[1])
				}
			}
		})
	}
}

func TestWriteChecksTheContentDigest(t *testing.T) {
	root, _ := worldRoot(t)
	props := filepath.Join(root, "server.properties")
	if err := os.WriteFile(props, []byte("motd=hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sent := sha256.Sum256([]byte("motd=mine\n"))
	req := Request{Op: OpWrite, Path: "server.properties", Content: []byte("motd=mint\n"), ContentSHA256: hex.EncodeToString(sent[:])}
	res, err := Execute(root, req)
	if err != nil || res.Code != CodeDigestMismatch {
		t.Fatalf("changed write = %+v, %v; want %s", res, err, CodeDigestMismatch)
	}
	if b, _ := os.ReadFile(props); string(b) != "motd=hello\n" {
		t.Fatalf("a changed write replaced the file with %q", b)
	}
	assertNoTemporaries(t, root)

	req.Content = []byte("motd=mine\n")
	if res, err := Execute(root, req); err != nil || res.Code != "" {
		t.Fatalf("write as sent = %+v, %v", res, err)
	}
	if b, _ := os.ReadFile(props); string(b) != "motd=mine\n" {
		t.Fatalf("on disk %q, want the bytes as sent", b)
	}
}

func assertNoTemporaries(t *testing.T, dir string) {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, de := range des {
		if strings.Contains(de.Name(), ".felis-edit-") {
			t.Fatalf("temporary %s left behind", de.Name())
		}
	}
}

func TestReadRedactsLimboForwardingSecret(t *testing.T) {
	root := t.TempDir()
	props := "spawn-x=8\nforwarding-secrets=shared-key\nvelocity-modern=true\n"
	if err := os.WriteFile(filepath.Join(root, "server.properties"), []byte(props), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, "server.properties"), filepath.Join(root, "copy.properties")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"server.properties", "copy.properties"} {
		res, err := run(root, OpRead, path, nil, "")
		if err != nil || res.Code != "" {
			t.Fatalf("read: %+v %v", res, err)
		}
		if strings.Contains(string(res.Content), "shared-key") || !strings.Contains(string(res.Content), "spawn-x=8") {
			t.Fatalf("unsafe redaction: %s", res.Content)
		}
	}
}
