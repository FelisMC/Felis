package updater

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"felis.lolicon.best/internal/updates"
)

// versionFromCLI returns the first parseable whitespace-delimited version or an error if none is present.
func versionFromCLI(raw string) (updates.Version, error) {
	for _, tok := range strings.Fields(raw) {
		if v, err := updates.Parse(tok); err == nil {
			return v, nil
		}
	}
	return updates.Version{}, fmt.Errorf("updater: no version token in CLI output %q", truncate(raw, 80))
}

var jarVersion = regexp.MustCompile(`\d+\.\d+\.\d+|\d+\.\d+`)

// versionFromJarName drops snapshot qualifiers for advisory reporting; it must not drive unattended application.
func versionFromJarName(name string) (updates.Version, error) {
	m := jarVersion.FindString(name)
	if m == "" {
		return updates.Version{}, fmt.Errorf("updater: no version in jar name %q", name)
	}
	v, err := updates.Parse(m)
	if err != nil {
		return updates.Version{}, fmt.Errorf("updater: jar name %q: %w", name, err)
	}
	return v, nil
}

func cliVersion(ctx context.Context, bin string) (updates.Version, error) {
	out, err := exec.CommandContext(ctx, bin, "--version").CombinedOutput()
	if err != nil {
		return updates.Version{}, fmt.Errorf("updater: run %s --version: %w", bin, err)
	}
	v, err := versionFromCLI(string(out))
	if err != nil {
		return updates.Version{}, fmt.Errorf("updater: %s: %w", bin, err)
	}
	return v, nil
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
