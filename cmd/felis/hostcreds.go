package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const hostSMTPPasswordPath = "/etc/felis/smtp-password"

// writeHostCredential replaces the file through a temporary one, so a crash leaves the old value or the new one, never part of it.
func writeHostCredential(path, value string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(value); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// readHostCredential returns ok false for a missing file; an empty file is a value, the password of a relay without AUTH.
func readHostCredential(path string) (value string, ok bool, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(b), true, nil
}
