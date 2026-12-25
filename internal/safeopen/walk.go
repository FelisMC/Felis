package safeopen

import (
	"cmp"
	"io/fs"
	"os"
	"path"
	"slices"
)

// Walk is fs.WalkDir for names holding any bytes; fs.WalkDir over root.FS() stops at a folder whose name is not valid UTF-8.
func Walk(root *os.Root, name string, fn fs.WalkDirFunc) error {
	info, err := root.Stat(name)
	if err != nil {
		err = fn(name, nil, err)
	} else {
		err = walk(root, name, fs.FileInfoToDirEntry(info), fn)
	}
	if err == fs.SkipDir || err == fs.SkipAll {
		return nil
	}
	return err
}

func walk(root *os.Root, name string, entry fs.DirEntry, fn fs.WalkDirFunc) error {
	err := fn(name, entry, nil)
	if err == fs.SkipDir && entry.IsDir() {
		return nil
	}
	if err != nil || !entry.IsDir() {
		return err
	}
	children, err := readDir(root, name)
	if err != nil {
		err = fn(name, entry, err)
		if err == fs.SkipDir {
			return nil
		}
		if err != nil {
			return err
		}
	}
	for _, child := range children {
		err := walk(root, path.Join(name, child.Name()), child, fn)
		if err == fs.SkipDir {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func readDir(root *os.Root, name string) ([]fs.DirEntry, error) {
	dir, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	return entries, err
}
