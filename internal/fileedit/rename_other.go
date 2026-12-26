//go:build !linux

package fileedit

import (
	"errors"
	"fmt"
	"os"
)

func renameNoReplace(_ *os.Root, _, _ string) error {
	return fmt.Errorf("fileedit: atomic file placement requires Linux: %w", errors.ErrUnsupported)
}
