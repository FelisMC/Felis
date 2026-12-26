package software

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type noDownloads struct{}

func (noDownloads) Fetch(_ context.Context, f File, _ string) error {
	return errors.New("unexpected download of " + f.Path)
}

func TestDimensionsStayWhenTheRecordCannotBeStored(t *testing.T) {
	const (
		jar    = ".felis/server/minecraft_server.1.21.4.jar"
		nether = "world_nether/DIM-1/region/r.0.0.mca"
	)
	record, err := json.Marshal(Record{Format: PlanFormat, Plan: Plan{
		Format: PlanFormat, Spec: Spec{Type: Paper, MinecraftVersion: "1.21.4", Build: "232", Java: 21},
	}})
	if err != nil {
		t.Fatal(err)
	}
	dir := writeWorld(t, map[string]string{
		jar:               "server",
		RecordPath:        string(record),
		"world/level.dat": "level",
		nether:            "nether",
	})
	if err := os.Mkdir(filepath.Join(dir, ".felis", "installed.json.tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	mojang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/manifest.json" {
			fmt.Fprintf(w, `{"versions":[{"id":"1.21.4","type":"release","url":"http://%s/1.21.4.json"}]}`, req.Host)
			return
		}
		fmt.Fprintf(w, `{"downloads":{"server":{"sha1":"%x","size":6,"url":"https://mojang.invalid/server.jar"}}}`, sha1.Sum([]byte("server")))
	}))
	defer mojang.Close()

	in := &Installer{
		DataDir: dir, LevelName: "world", Fetch: noDownloads{},
		Resolver: &Resolver{MojangManifest: mojang.URL + "/manifest.json"},
	}
	if _, err := in.Install(t.Context(), Spec{Type: Vanilla, MinecraftVersion: "1.21.4", Java: 21}); err == nil {
		t.Fatal("Install succeeded without storing its record")
	}
	files := readWorld(t, dir)
	if files[nether] != "nether" || files[RecordPath] != string(record) {
		t.Fatalf("files = %v; want the Nether where the recorded Paper opens it", files)
	}
}

func TestOlderForgeDoesNotStartTheNewerOne(t *testing.T) {
	dir := writeWorld(t, map[string]string{
		"run.sh":                   "#!/usr/bin/env sh\njava @user_jvm_args.txt @libraries/net/minecraftforge/forge/1.20.1-47.4.32/unix_args.txt \"$@\"\n",
		"forge-1.16.5-36.2.34.jar": "",
		"libraries/net/minecraftforge/forge/1.20.1-47.4.32/unix_args.txt": "",
	})
	launch, err := ForgeLaunch(dir, LoaderInstaller{Type: Forge, Version: "1.16.5-36.2.34"})
	if err != nil {
		t.Fatal(err)
	}
	if launch.Jar != "forge-1.16.5-36.2.34.jar" || len(launch.Args) != 0 {
		t.Fatalf("launch = %+v, want the 1.16.5 jar", launch)
	}
}

func fabricModJar(t *testing.T, id string) string {
	t.Helper()
	var jar strings.Builder
	zw := zip.NewWriter(&jar)
	w, err := zw.Create("fabric.mod.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(w, `{"id":%q}`, id); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return jar.String()
}

func TestCustomJarFromAnEarlierReleaseKeepsWorkingForwarding(t *testing.T) {
	const (
		proxyLite = "mods/felis-managed-FabricProxy-Lite-2.9.0.jar"
		fabricAPI = "mods/felis-managed-fabric-api-0.119.2+1.21.4.jar"
	)
	custom := Spec{Type: Custom, Jar: "fabric-launcher.jar", Java: 21}
	record, err := json.Marshal(Record{Format: PlanFormat, Plan: Plan{Format: PlanFormat, Spec: custom}})
	if err != nil {
		t.Fatal(err)
	}
	for secret, kept := range map[string]bool{"": false, "set-by-hand": true} {
		dir := writeWorld(t, map[string]string{
			custom.Jar:                     "launcher",
			RecordPath:                     string(record),
			proxyLite:                      fabricModJar(t, "fabricproxy-lite"),
			fabricAPI:                      fabricModJar(t, "fabric-api"),
			"config/FabricProxy-Lite.toml": fmt.Sprintf("hackOnlineMode = true\nsecret = %q\n", secret),
		})
		if _, err := (&Installer{DataDir: dir, Fetch: noDownloads{}}).Install(t.Context(), custom); err != nil {
			t.Fatal(err)
		}
		files := readWorld(t, dir)
		if _, has := files[proxyLite]; has != kept {
			t.Errorf("secret %q: FabricProxy-Lite present %v, want %v", secret, has, kept)
		}
		if _, has := files[fabricAPI]; !has {
			t.Errorf("secret %q: Fabric API is gone, which other mods need", secret)
		}
	}
}

func TestInstalledPaperGainsTheLookupFilter(t *testing.T) {
	const jar = ".felis/server/paper-1.16.4-416.jar"
	spec := Spec{Type: Paper, MinecraftVersion: "1.16.4", Build: "416", Java: 8}
	file := embeddedFile(jar, "server")
	launch := Launch{Jar: jar, JVMArgs: []string{"-Dlog4j2.formatMsgNoLookups=true"}, GameArgs: []string{"nogui"}}
	record, err := json.Marshal(Record{
		Format:      PlanFormat,
		Plan:        Plan{Format: PlanFormat, Spec: spec, Files: []File{file}, Launch: launch},
		Launch:      launch,
		InstalledAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := writeWorld(t, map[string]string{jar: "server", RecordPath: string(record)})

	for range 2 {
		got, err := (&Installer{DataDir: dir, Fetch: noDownloads{}}).Install(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		var configuration []string
		for _, arg := range got.JVMArgs {
			if list, ok := strings.CutPrefix(arg, "-Dlog4j.configurationFile="); ok {
				configuration = append(configuration, list)
			}
		}
		if len(configuration) != 1 {
			t.Fatalf("java arguments = %q, want one logging configuration", got.JVMArgs)
		}
		bundled, filter, _ := strings.Cut(configuration[0], ",")
		if bundled != "log4j2.xml" {
			t.Fatalf("logging configuration = %q, want the server's own first", configuration[0])
		}
		if !strings.Contains(readWorld(t, dir)[filter], `onMatch="DENY"`) {
			t.Fatalf("%q does not hold the filter", filter)
		}
	}
}
