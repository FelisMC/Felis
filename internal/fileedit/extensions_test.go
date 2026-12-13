package fileedit

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func extensionJar(t *testing.T, root, name string, entries ...zent) {
	t.Helper()
	full := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	writeZip(t, full, entries...)
}

func TestExtensionsCatalogRefusesLinksAndProtectedAliases(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	extensionJar(t, root, "plugins/real.jar", file("plugin.yml", "name: Real\nversion: '1'\n"))
	extensionJar(t, outside, "outside.jar", file("plugin.yml", "name: Outside\nversion: '1'\n"))
	putTransferFile(t, root, "config/paper-global.yml", "fake forwarding credential")
	putTransferFile(t, root, "server.properties", "rcon.password=fake-rcon\n")
	for _, pair := range [][2]string{{"config/paper-global.yml", "plugins/shared.jar"}, {"server.properties", "plugins/props.jar"}} {
		if err := os.Link(filepath.Join(root, pair[0]), filepath.Join(root, pair[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("real.jar", filepath.Join(root, "plugins/alias.jar")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "mods")); err != nil {
		t.Fatal(err)
	}
	res, err := Execute(root, Request{Op: OpExtensions})
	if err != nil || res.Code != "" || len(res.Extensions) != 1 || res.Extensions[0].Path != "plugins/real.jar" {
		t.Fatalf("unsafe entries reached catalog: %+v %v", res, err)
	}
}

func TestExtensionsConfigPathsRejectContainedDirectoryLinks(t *testing.T) {
	root := t.TempDir()
	extensionJar(t, root, "mods/specific.jar", file("fabric.mod.json", `{"id":"specific","version":"1"}`))
	if err := os.MkdirAll(filepath.Join(root, "existing-config/specific"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("existing-config", filepath.Join(root, "config")); err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	info, err := r.Stat("config/specific")
	r.Close()
	if err != nil || !info.IsDir() {
		t.Fatalf("contained link does not resolve inside the root: %v", err)
	}
	res, err := Execute(root, Request{Op: OpExtensions})
	if err != nil || res.Code != "" || len(res.Extensions) != 1 {
		t.Fatalf("catalog: %+v %v", res, err)
	}
	if res.Extensions[0].ConfigPath != "" {
		t.Fatalf("contained directory link was offered as a config path: %+v", res.Extensions[0])
	}
}

func TestEditorExtensionsUsesReadOnlyOperation(t *testing.T) {
	runner := &fakeRunner{payload: mustPayload(t, Result{Extensions: []Extension{{Path: "plugins/example.jar", Filename: "example.jar", Metadata: []ExtensionMetadata{}}}, Truncated: true})}
	editor := &Editor{Runner: runner, Config: Config{Image: "image"}}
	list, err := editor.Extensions(context.Background(), "survival")
	if err != nil || len(list.Entries) != 1 || !list.Truncated || len(runner.got) != 1 || runner.got[0].Op != OpExtensions {
		t.Fatalf("extensions: %+v %v params=%+v", list, err, runner.got)
	}
	runner.payload = mustPayload(t, Result{})
	list, err = editor.Extensions(context.Background(), "survival")
	if err != nil || list.Entries == nil || len(list.Entries) != 0 {
		t.Fatalf("empty extensions: %+v %v", list, err)
	}
}
