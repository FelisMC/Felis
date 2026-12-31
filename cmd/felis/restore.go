package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/naming"
)

// Restore Jobs receive no database or Kubernetes credentials; admission belongs to felis-api.
func cmdRestore(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	source := fs.String("source-url", "", "one-use archive download URL")
	sum := fs.String("sha256", "", "required digest for remote archive")
	limit := fs.Int64("max-bytes", archivetransfer.DefaultLimit, "maximum download size")
	server := fs.String("server", "", "server name being restored (for logging)")
	ref := fs.String("ref", "", "absolute path to the archive on the backup mount")
	store := fs.String("archive-store", "tarLocal", "archive backend (only tarLocal is implemented)")
	backupRoot := fs.String("backup-root", "/backups", "mount path of the backup PVC (archive refs must resolve under it)")
	worldsRoot := fs.String("worlds-root", "/world", "mount path of the world PVC the archive extracts into")
	gameOwner := fs.Bool("game-owner", false, "give every restored file and directory to the game user")
	recordedOwners := fs.Bool("recorded-owners", false, "give every restored file and directory to the user and group the archive recorded")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if *source != "" {
		dir, err := os.MkdirTemp("/tmp", "felis-restore-")
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer os.RemoveAll(dir)
		*backupRoot = dir
		*ref = filepath.Join(dir, "world.tar.gz")
		if err := archivetransfer.Fetch(ctx, *source, os.Getenv(archivetransfer.TokenEnv), *ref, *sum, *limit); err != nil {
			fmt.Fprintln(stderr, err)
			if errors.Is(err, backup.ErrCorrupt) {
				return api.ExitCorruptArchive
			}
			return 1
		}
	}
	if *ref == "" {
		fmt.Fprintln(stderr, "felis restore: --ref is required")
		return 2
	}
	if *store != "tarLocal" {
		fmt.Fprintf(stderr, "felis restore: archive store %q is not implemented in this build (only tarLocal)\n", *store)
		return 1
	}
	// Validate archive containment inside the backup mount before opening it.
	if !refWithinRoot(*ref, *backupRoot) {
		fmt.Fprintf(stderr, "felis restore: ref %q is not under backup root %q\n", *ref, *backupRoot)
		return 1
	}

	// The Job mounts the target PVC directly; source archive references remain absolute.
	archiver := &backup.TarLocal{
		BackupRoot: *backupRoot,
		Resolve: func(string) (string, error) {
			return *worldsRoot, nil
		},
		ReadBack: *source != "",
	}
	switch {
	case *gameOwner:
		archiver.Own = func(root *os.Root, name string, _, _ int) error {
			return root.Lchown(name, int(naming.GameUID), int(naming.GameGID))
		}
	case *recordedOwners:
		archiver.Own = (*os.Root).Lchown
	}

	if err := archiver.RestoreVerified(ctx, backup.ArchiveRef(*ref), *server, *sum); err != nil {
		fmt.Fprintf(stderr, "felis restore: %v\n", err)
		// A downloaded copy already matched its digest, so the damage is on this node and the original stays usable.
		if *source == "" && errors.Is(err, backup.ErrCorrupt) {
			return api.ExitCorruptArchive
		}
		return 1
	}
	fmt.Fprintf(stdout, "felis restore: server=%s restored from %s into %s\n", *server, *ref, *worldsRoot)
	return 0
}

// refWithinRoot cleans both paths first, so "/backups/../etc/passwd" cannot slip through.
func refWithinRoot(ref, root string) bool {
	cleanRoot := filepath.Clean(root)
	cleanRef := filepath.Clean(ref)
	if cleanRef == cleanRoot {
		return true
	}
	return strings.HasPrefix(cleanRef, cleanRoot+string(filepath.Separator))
}
