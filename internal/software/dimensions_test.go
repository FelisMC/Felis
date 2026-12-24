package software

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func writeWorld(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func readWorld(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := fs.WalkDir(os.DirFS(dir), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		content, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		files[path] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestDimensionsFollowTheSoftware(t *testing.T) {
	var (
		paper      = Spec{Type: Paper, MinecraftVersion: "1.21.4"}
		fabric     = Spec{Type: Fabric, MinecraftVersion: "1.21.4"}
		paperWorld = map[string]string{
			"world/level.dat":                       "level",
			"world/region/r.0.0.mca":                "overworld",
			"world_nether/level.dat":                "nether level",
			"world_nether/DIM-1/region/r.0.0.mca":   "nether",
			"world_nether/DIM-1/entities/r.0.0.mca": "nether entities",
			"world_the_end/DIM1/region/r.0.0.mca":   "end",
		}
	)
	for name, tc := range map[string]struct {
		level       string
		from, to    Spec
		files, want map[string]string
	}{
		"Paper to Fabric": {
			from: paper, to: fabric, files: paperWorld,
			want: map[string]string{
				"world/level.dat":                "level",
				"world/region/r.0.0.mca":         "overworld",
				"world_nether/level.dat":         "nether level",
				"world/DIM-1/region/r.0.0.mca":   "nether",
				"world/DIM-1/entities/r.0.0.mca": "nether entities",
				"world/DIM1/region/r.0.0.mca":    "end",
			},
		},
		"custom level name": {
			level: "smp", from: paper, to: fabric,
			files: map[string]string{"smp/level.dat": "level", "smp_nether/DIM-1/region/r.0.0.mca": "nether"},
			want:  map[string]string{"smp/level.dat": "level", "smp/DIM-1/region/r.0.0.mca": "nether"},
		},
		"both sides hold chunks": {
			from: paper, to: fabric,
			files: map[string]string{
				"world/level.dat":                     "level",
				"world/DIM-1/region/r.0.0.mca":        "older nether",
				"world_nether/DIM-1/region/r.0.0.mca": "nether",
			},
			want: map[string]string{
				"world/level.dat":                     "level",
				"world/DIM-1/region/r.0.0.mca":        "older nether",
				"world_nether/DIM-1/region/r.0.0.mca": "nether",
			},
		},
		"already upgraded to the 26.1 layout": {
			from: paper, to: Spec{Type: Vanilla, MinecraftVersion: "26.1"},
			files: map[string]string{
				"world/level.dat": "level",
				"world/dimensions/minecraft/the_nether/region/r.0.0.mca": "upgraded nether",
				"world_nether/DIM-1/region/r.0.0.mca":                    "nether",
			},
			want: map[string]string{
				"world/level.dat": "level",
				"world/dimensions/minecraft/the_nether/region/r.0.0.mca": "upgraded nether",
				"world_nether/DIM-1/region/r.0.0.mca":                    "nether",
			},
		},
		"Fabric back to Paper beside a leftover folder": {
			from: fabric, to: paper,
			files: map[string]string{
				"world/level.dat":              "level",
				"world/DIM-1/region/r.0.0.mca": "nether",
				"world_nether/paper-world.yml": "settings",
			},
			want: map[string]string{
				"world/level.dat":                     "level",
				"world_nether/level.dat":              "level",
				"world_nether/DIM-1/region/r.0.0.mca": "nether",
				"world_nether/paper-world.yml":        "settings",
			},
		},
		"a reset Nether is not brought back by a version change": {
			from: fabric, to: Spec{Type: Fabric, MinecraftVersion: "1.21.5"},
			files: map[string]string{"world/level.dat": "level", "world_nether/DIM-1/region/r.0.0.mca": "nether"},
			want:  map[string]string{"world/level.dat": "level", "world_nether/DIM-1/region/r.0.0.mca": "nether"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeWorld(t, tc.files)
			level := tc.level
			if level == "" {
				level = "world"
			}
			in := &Installer{DataDir: dir, LevelName: level}
			prev := &Record{Plan: Plan{Spec: tc.from}}
			for range 2 {
				if err := in.arrangeDimensions(prev, tc.to); err != nil {
					t.Fatal(err)
				}
				if got := readWorld(t, dir); !maps.Equal(got, tc.want) {
					t.Fatalf("files = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestDimensionsLeaveLinkedFoldersAlone(t *testing.T) {
	outside := writeWorld(t, map[string]string{"region/r.0.0.mca": "another server"})
	dir := writeWorld(t, map[string]string{"world/level.dat": "level", "world_nether/level.dat": "level"})
	link := filepath.Join(dir, "world_nether", "DIM-1")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	in := &Installer{DataDir: dir, LevelName: "world"}
	if err := in.arrangeDimensions(nil, Spec{Type: Fabric, MinecraftVersion: "1.21.4"}); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(link); err != nil || target != outside {
		t.Fatalf("link = %q, %v; want %q", target, err, outside)
	}
	if got := readWorld(t, outside)["region/r.0.0.mca"]; got != "another server" {
		t.Fatalf("linked chunks = %q", got)
	}
}
