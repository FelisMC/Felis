package felis

import (
	_ "embed"
	"strings"
)

//go:embed deploy/game-stack.lock
var gameStackLock string

// ShippedGameVersion is the Minecraft version this release's login space and lobby images speak.
var ShippedGameVersion = lockedGameVersion()

func lockedGameVersion() string {
	for line := range strings.Lines(gameStackLock) {
		if v, ok := strings.CutPrefix(line, "MC_VERSION="); ok {
			return strings.TrimSpace(v)
		}
	}
	panic("deploy/game-stack.lock has no MC_VERSION")
}
