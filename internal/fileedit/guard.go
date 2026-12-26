package fileedit

import (
	"io/fs"
	"os"
	"path"
	"slices"
)

// Live guards compare file identity to catch symbolic and hard-link aliases; stored archives use cleaned entry names.

type Guard struct {
	secret   fs.FileInfo
	redacted []fs.FileInfo
}

// paperBackupDir is where Paper 1.19 and later keep the paper.yml they converted.
const paperBackupDir = "config/legacy-backup"

// redactedPaths stay readable with their credentials blanked; Paper before 1.19 and Forge keep the proxy forwarding secret in the ones after server.properties.
var redactedPaths = []string{propsPath, "paper.yml", paperBackupDir + "/paper.yml.old", "config/proxy-compatible-forge.toml"}

// NewGuard ignores absent protected files because no entry can share their file identity.
func NewGuard(r *os.Root) Guard {
	var g Guard
	if fi, err := r.Stat(secretConfigPath); err == nil {
		g.secret = fi
	}
	for _, name := range redactedPaths {
		if fi, err := r.Stat(name); err == nil {
			g.redacted = append(g.redacted, fi)
		}
	}
	return g
}

func (g Guard) Rule(fi fs.FileInfo) (withhold, redact bool) {
	if g.secret != nil && os.SameFile(g.secret, fi) {
		return true, false
	}
	return false, slices.ContainsFunc(g.redacted, func(known fs.FileInfo) bool { return os.SameFile(known, fi) })
}

// RuleNow also applies the rule to the protected files as they are now, so replacing one during the walk does not expose it.
func (g Guard) RuleNow(r *os.Root, fi fs.FileInfo) (withhold, redact bool) {
	withhold, redact = g.Rule(fi)
	withholdNow, redactNow := NewGuard(r).Rule(fi)
	return withhold || withholdNow, redact || redactNow
}

// ArchiveRule matches cleaned archive paths because stored entries have no live file identity.
func ArchiveRule(name string) (withhold, redact bool) {
	name = path.Clean(name)
	return name == secretConfigPath, slices.Contains(redactedPaths, name)
}
