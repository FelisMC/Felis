// Package safeopen opens files in a tree that someone else can change, such as a server's world.
package safeopen

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

var (
	ErrNotRegular = errors.New("not a regular file")
	ErrChanged    = errors.New("the file was replaced while it was being opened")
)

// Regular opens a regular file under root; O_NONBLOCK keeps a pipe planted there from blocking the open.
func Regular(root *os.Root, name string) (*os.File, fs.FileInfo, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = &fs.PathError{Op: "open", Path: name, Err: ErrNotRegular}
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// Same opens name only while it is still the regular file that seen describes.
func Same(root *os.Root, name string, seen fs.FileInfo) (*os.File, error) {
	f, info, err := Regular(root, name)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(seen, info) {
		f.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: ErrChanged}
	}
	return f, nil
}
