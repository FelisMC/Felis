package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/safeopen"
)

// gameSettings are the files a server writes anew while it starts, so a host that goes down then leaves them empty or cut off.
var gameSettings = []string{
	"server.properties", "bukkit.yml", "spigot.yml", "paper.yml", "purpur.yml",
	"config/paper-global.yml", "config/paper-world-defaults.yml",
	"whitelist.json", "ops.json", "banned-players.json", "banned-ips.json",
}

const keptSettingsDir = fileedit.KeptSettingsDir

// keepSettings copies the intact settings for restoreSettings at a later start and drops the copies of deleted ones.
func keepSettings(dataDir string) error {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range gameSettings {
		content, err := readSettings(root, name)
		if errors.Is(err, os.ErrNotExist) {
			if err := root.RemoveAll(keptSettingsDir + "/" + name); err != nil {
				return err
			}
			continue
		}
		if err != nil || settingsLost(name, content) {
			continue
		}
		kept := filepath.Join(dataDir, keptSettingsDir, name)
		if err := os.MkdirAll(filepath.Dir(kept), fwdDirMode); err != nil {
			return err
		}
		if err := writeFileMode(kept, fileedit.RedactProps(content)); err != nil {
			return err
		}
	}
	return nil
}

// restoreSettings brings back what an interrupted write lost; a file the owner deleted stays deleted.
func restoreSettings(dataDir string, stdout io.Writer) error {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range gameSettings {
		content, err := readSettings(root, name)
		if err != nil || !settingsLost(name, content) {
			continue
		}
		kept, err := readSettings(root, keptSettingsDir+"/"+name)
		if err != nil {
			continue
		}
		path := filepath.Join(dataDir, name)
		if len(bytes.Trim(content, blankBytes)) > 0 {
			if err := writeFileMode(path+".invalid", content); err != nil {
				return err
			}
		}
		if err := writeFileMode(path, kept); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "felis: %s was empty or cut off, as after a power failure; restored it as it was at the last start\n", name)
	}
	return nil
}

func readSettings(root *os.Root, name string) ([]byte, error) {
	f, _, err := safeopen.Regular(root, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// blankBytes includes NUL, which some file systems leave in place of data that never reached the disk.
const blankBytes = "\x00 \t\r\n"

// settingsLost reports a file with nothing in it, or a player list without its closing bracket.
func settingsLost(name string, content []byte) bool {
	content = bytes.Trim(content, blankBytes)
	if strings.HasSuffix(name, ".json") {
		return !bytes.HasSuffix(content, []byte("]"))
	}
	return len(content) == 0
}
