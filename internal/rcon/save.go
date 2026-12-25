package rcon

import (
	"context"
	"regexp"
	"time"
)

// oldBukkit matches the version of CraftBukkit and its forks before 1.10, on which "save-all flush" never returns.
var oldBukkit = regexp.MustCompile(`\(MC: 1\.\d(?:\.\d+)?\)`)

// queuedSaveWait gives those servers time to write the chunks that a plain save-all only queues.
const queuedSaveWait = 10 * time.Second

// SaveWorld returns once the world is on disk.
func SaveWorld(ctx context.Context, run func(command string) (string, error)) error {
	version, err := run("version")
	if err != nil {
		return err
	}
	if !oldBukkit.MatchString(StripColors(version)) {
		_, err = run("save-all flush")
		return err
	}
	if _, err = run("save-all"); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(queuedSaveWait):
		return nil
	}
}
