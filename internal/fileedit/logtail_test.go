package fileedit

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func logTailFixture(t *testing.T, content []byte) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "logs"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, logTailPath), content, 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestLogTailRefusesLinksAndProtectedAliases(t *testing.T) {
	for _, fixture := range []string{"internal file link", "external file link", "internal directory link", "external directory link", "properties hard link", "secret hard link", "fifo", "directory"} {
		t.Run(fixture, func(t *testing.T) {
			root := logTailFixture(t, nil)
			log := filepath.Join(root, logTailPath)
			if err := os.Remove(log); err != nil {
				t.Fatal(err)
			}
			switch fixture {
			case "internal file link", "external file link":
				folder := root
				if fixture == "external file link" {
					folder = t.TempDir()
				}
				target := filepath.Join(folder, "other.log")
				if err := os.WriteFile(target, []byte("fake log\n"), 0600); err != nil {
					t.Fatal(err)
				}
				link := target
				if fixture == "internal file link" {
					link = "../other.log"
				}
				if err := os.Symlink(link, log); err != nil {
					t.Fatal(err)
				}
			case "internal directory link", "external directory link":
				folder := root
				if fixture == "external directory link" {
					folder = t.TempDir()
				}
				target := filepath.Join(folder, "existing-logs")
				if err := os.Mkdir(target, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(target, "latest.log"), []byte("fake log\n"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(root, "logs")); err != nil {
					t.Fatal(err)
				}
				link := target
				if fixture == "internal directory link" {
					link = "existing-logs"
				}
				if err := os.Symlink(link, filepath.Join(root, "logs")); err != nil {
					t.Fatal(err)
				}
			case "properties hard link", "secret hard link":
				name := propsPath
				if fixture == "secret hard link" {
					name = secretConfigPath
				}
				target := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte("rcon.password=fake-rcon\nforwarding-secrets=fake-forward\n"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Link(target, log); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := syscall.Mkfifo(log, 0600); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(log, 0755); err != nil {
					t.Fatal(err)
				}
			}
			res, err := Execute(root, Request{Op: OpLogTail})
			if err != nil || res.Code != CodeBadPath || res.LogTail != nil {
				t.Fatalf("unsafe log accepted: result=%+v error=%v", res, err)
			}
		})
	}
}
