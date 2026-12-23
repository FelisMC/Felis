package main

import (
	"fmt"
	"io"
	"runtime"
	"runtime/debug"
)

// version is stamped by the linker; a development commit carries +gSHA metadata, so it does not sort below its release tag.
var version = "dev"

// cmdVersion never touches the cluster, so any user can run it.
func cmdVersion(args []string, stdout, stderr io.Writer) int {
	fmt.Fprintf(stdout, "felis %s\n", version)
	fmt.Fprintf(stdout, "  go:       %s %s/%s\n", runtime.Version(), runtime.GOOS, runtime.GOARCH)
	if rev, ok := vcsRevision(); ok {
		fmt.Fprintf(stdout, "  revision: %s\n", rev)
	}
	return 0
}

// Use Go VCS stamping for local builds; Docker builds obtain identity from ldflags.
func vcsRevision() (string, bool) {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "", false
	}
	for _, s := range bi.Settings {
		if s.Key == "vcs.revision" && s.Value != "" {
			return s.Value, true
		}
	}
	return "", false
}
