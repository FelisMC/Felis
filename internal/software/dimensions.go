package software

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
)

type dimensionLayout int

const (
	layoutUnmanaged dimensionLayout = iota // unknown, or arranged by the software itself
	layoutNested                           // world/DIM-1
	layoutSibling                          // world_nether/DIM-1
)

func layoutOf(s Spec) dimensionLayout {
	switch s.Type {
	case Vanilla, Fabric, Quilt, Forge, NeoForge:
		return layoutNested
	case Paper, Purpur:
		if _, release := parseMC(s.MinecraftVersion); release && !AtLeast(s.MinecraftVersion, "26.1") {
			return layoutSibling
		}
		return layoutUnmanaged
	default:
		return layoutUnmanaged
	}
}

const replacedDimensionsDir = ManagedDir + "/replaced-dimensions"

// arrangeDimensions moves the Nether and End to where the new software opens them; it never overwrites a folder that holds chunks.
func (in *Installer) arrangeDimensions(prev *Record, s Spec) error {
	target := layoutOf(s)
	if target == layoutUnmanaged || prev != nil && layoutOf(prev.Plan.Spec) == target {
		return nil
	}
	level := in.LevelName
	if safeRel(level) != nil || strings.Contains(level, `\`) {
		in.logf("felis install-server: the Nether and End stay in place: level-name %q is not a plain folder name", level)
		return nil
	}
	root, err := os.OpenRoot(in.DataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Lstat(level + "/level.dat"); err != nil {
		return nil
	}

	for _, d := range []struct{ nested, sibling, modern string }{
		{level + "/DIM-1", level + "_nether/DIM-1", level + "/dimensions/minecraft/the_nether"},
		{level + "/DIM1", level + "_the_end/DIM1", level + "/dimensions/minecraft/the_end"},
	} {
		from, to := d.sibling, d.nested
		if target == layoutSibling {
			from, to = d.nested, d.sibling
		}
		movable, err := movableDimension(root, from, to, d.modern)
		if err != nil {
			in.logf("felis install-server: %s stays in place: %v", from, err)
			continue
		}
		if !movable {
			continue
		}
		if target == layoutSibling {
			world := path.Dir(to)
			// CraftBukkit creates the sibling world itself, but gives up when its folder is already there.
			if _, err := root.Lstat(world); errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err := copyIfMissing(root, level+"/level.dat", world+"/level.dat"); err != nil {
				return fmt.Errorf("software: prepare %s: %w", world, err)
			}
		}
		if err := moveDimension(root, from, to); err != nil {
			return fmt.Errorf("software: move %s to %s: %w", from, to, err)
		}
		in.logf("felis install-server: moved %s to %s", from, to)
	}
	return nil
}

// movableDimension reports whether from holds chunks that neither to nor modern would lose; an error names why the folders stay as they are.
func movableDimension(root *os.Root, from, to, modern string) (bool, error) {
	if held, err := holdsChunks(root, from); err != nil || !held {
		return false, err
	}
	for _, other := range []string{to, modern} {
		held, err := holdsChunks(root, other)
		if err != nil {
			return false, err
		}
		if held {
			return false, fmt.Errorf("%s holds chunks too", other)
		}
	}
	for _, dir := range []string{from, to} {
		info, err := root.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, fmt.Errorf("%s is not a directory", dir)
		}
	}
	return true, nil
}

func holdsChunks(root *os.Root, dimension string) (bool, error) {
	region, err := root.Open(dimension + "/region")
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer region.Close()
	_, err = region.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	return err == nil, err
}

// moveDimension keeps a chunkless folder found at to under replacedDimensionsDir.
func moveDimension(root *os.Root, from, to string) error {
	if _, err := root.Lstat(to); err == nil {
		aside := path.Join(replacedDimensionsDir, time.Now().UTC().Format("20060102T150405"))
		if err := root.MkdirAll(aside, 0o755); err != nil {
			return err
		}
		if err := root.Rename(to, path.Join(aside, path.Base(to))); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := root.MkdirAll(path.Dir(to), 0o755); err != nil {
		return err
	}
	return root.Rename(from, to)
}

func copyIfMissing(root *os.Root, from, to string) error {
	if _, err := root.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	content, err := root.ReadFile(from)
	if err != nil {
		return err
	}
	partial := to + ".tmp"
	if err := root.WriteFile(partial, content, 0o644); err != nil {
		return err
	}
	return root.Rename(partial, to)
}
