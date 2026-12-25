//go:build linux

package backup

import (
	"os"

	"golang.org/x/sys/unix"
)

func syncFilesystem(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return unix.Syncfs(int(dir.Fd()))
}
