package software

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	maxModTagBytes   = 256 << 10
	maxModTagRead    = 128 << 20 // of one jar
	maxNestedJar     = 32 << 20
	maxNestedJarDeep = 3
)

// tagRegistries maps the tag folders of a jar, whose names were plural before 1.21, to registries.
var tagRegistries = map[string]string{
	"banner_pattern": "banner_pattern",
	"block":          "block",
	"blocks":         "block",
	"damage_type":    "damage_type",
	"entity_type":    "entity_type",
	"entity_types":   "entity_type",
	"fluid":          "fluid",
	"fluids":         "fluid",
	"game_event":     "game_event",
	"game_events":    "game_event",
	"item":           "item",
	"items":          "item",
}

var tagFile = regexp.MustCompile(`^data/([a-z0-9_.-]+)/tags/([a-z_]+)/([a-z0-9_./-]+)\.json$`)

// NeedsModTags reports whether clients of this Minecraft version leave a server that lacks a tag one of their mods names.
func NeedsModTags(mc string) bool {
	return AtLeast(mc, "26.1") || AtLeast(mc, "1.16") && !AtLeast(mc, "1.18.2")
}

// ModTags collects the names of the tags that mods define, by registry.
type ModTags struct {
	Names map[string][]string
	seen  map[string]bool
	bytes int
}

// AddJar adds the tags of a mod and of the mods inside its jar, and drops those past the size limit.
func (t *ModTags) AddJar(src io.ReaderAt, size int64) error {
	return t.addJar(&jarReadBudget{src: src, left: maxModTagRead}, size, 0)
}

func (t *ModTags) addJar(src io.ReaderAt, size int64, deep int) error {
	jar, err := zip.NewReader(src, size)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return err
	}
	var errs []error
	for _, f := range jar.File {
		if m := tagFile.FindStringSubmatch(f.Name); m != nil {
			t.add(tagRegistries[m[2]], m[1]+":"+m[3])
			continue
		}
		dir := path.Dir(f.Name)
		nested := (dir == "META-INF/jars" || dir == "META-INF/jarjar") && strings.HasSuffix(f.Name, ".jar")
		if !nested || deep == maxNestedJarDeep || f.UncompressedSize64 > maxNestedJar {
			continue
		}
		errs = append(errs, t.addNested(f, deep+1))
	}
	return errors.Join(errs...)
}

func (t *ModTags) addNested(f *zip.File, deep int) error {
	in, err := f.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	body, err := io.ReadAll(io.LimitReader(in, maxNestedJar))
	if err != nil {
		return err
	}
	return t.addJar(bytes.NewReader(body), int64(len(body)), deep)
}

func (t *ModTags) add(registry, name string) {
	key := registry + " " + name
	if registry == "" || t.seen[key] || t.bytes+len(name) > maxModTagBytes {
		return
	}
	if t.seen == nil {
		t.seen, t.Names = map[string]bool{}, map[string][]string{}
	}
	t.seen[key] = true
	t.bytes += len(name)
	t.Names[registry] = append(t.Names[registry], name)
}

// Sorted returns the names in a stable order.
func (t *ModTags) Sorted() map[string][]string {
	for _, names := range t.Names {
		slices.Sort(names)
	}
	return t.Names
}
