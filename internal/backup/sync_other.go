//go:build !linux

package backup

import (
	"os"
	"syscall"
)

func syncFilesystem(*os.Root) error { return syscall.Sync() }
