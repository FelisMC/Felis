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

var (
	tagFile = regexp.MustCompile(`^data/([a-z0-9_.-]+)/tags/([a-z_]+)/([a-z0-9_./-]+)\.json$`)
	// entryFile matches the registries that a server sends to its players and that items and blocks refer to.
	entryFile = regexp.MustCompile(`^data/([a-z0-9_.-]+)/(banner_pattern|block_sound_set|block_transformer|damage_type|decorated_pot_pattern` +
		`|dispense_behavior|enchantment|instrument|jukebox_song|sulfur_cube_archetype|trim_material|trim_pattern|[a-z_]+_variant)/([a-z0-9_./-]+)\.json$`)
)

// NeedsModTags reports whether clients of this Minecraft version leave a server that lacks a tag or entry one of their mods names.
func NeedsModTags(mc string) bool {
	return AtLeast(mc, "26.1") || AtLeast(mc, "1.16") && !AtLeast(mc, "1.18.2")
}

// ModTags collects the names of what mods define, by folder of a data pack: tags under tags/item, and registry entries under trim_material.
type ModTags struct {
	Names map[string][]string
	seen  map[string]bool
	bytes int
}

// AddJar adds the names of a mod and of the mods inside its jar, and drops those past the size limit.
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
		if folder, name := definedBy(f.Name); folder != "" {
			t.add(folder, name)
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

// definedBy names the tag or entry that this file of a jar defines, and the folder for it.
func definedBy(file string) (folder, name string) {
	if m := entryFile.FindStringSubmatch(file); m != nil {
		return m[2], m[1] + ":" + m[3]
	}
	m := tagFile.FindStringSubmatch(file)
	if m == nil || tagRegistries[m[2]] == "" {
		return "", ""
	}
	return "tags/" + tagRegistries[m[2]], m[1] + ":" + m[3]
}

func (t *ModTags) add(folder, name string) {
	key := folder + " " + name
	if t.seen[key] || t.bytes+len(name) > maxModTagBytes {
		return
	}
	if t.seen == nil {
		t.seen, t.Names = map[string]bool{}, map[string][]string{}
	}
	t.seen[key] = true
	t.bytes += len(name)
	t.Names[folder] = append(t.Names[folder], name)
}

// Sorted returns the names in a stable order.
func (t *ModTags) Sorted() map[string][]string {
	for _, names := range t.Names {
		slices.Sort(names)
	}
	return t.Names
}
