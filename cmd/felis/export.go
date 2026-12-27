package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/archivetransfer"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/podnet"
	"felis.lolicon.best/internal/worldexport"
)

// Redact secrets on export; backups retain them for restoration.
func cmdExport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mode := fs.String("mode", "", "what to export: world, backup or files")
	server := fs.String("server", "", "server name being exported (for logging)")
	target := fs.String("target-url", "", "felis-api URL to PUT the export to")
	ref := fs.String("ref", "", "backup only: absolute path to the archive on the backup mount")
	backupRoot := fs.String("backup-root", "/backups", "backup only: mount path of the backup PVC (the ref must resolve under it)")
	sum := fs.String("sha256", "", "backup only: the sha256 recorded when the archive was written; a mismatch fails the export before its end is sent")
	worldsRoot := fs.String("worlds-root", "/world", "world and files: mount path of the world PVC")
	var selected []string
	fs.Func("select", "files: selected path; repeat for each item", func(value string) error { selected = append(selected, value); return nil })
	path := fs.String("path", "", "files only: the file or folder to send, relative to the world root")
	rawArchive := fs.Bool("archive-raw", false, "internal archive transfer: preserve the complete world")
	unfinished := fs.String("half-restored", string(worldexport.HalfRestoredRefuse), "archive-raw only: refuse, skip or keep a world whose last restore never finished")
	skipEmpty := fs.Bool("skip-empty", false, "archive-raw only: store no archive of a world that holds no files")
	dir := fs.Bool("dir", false, "files only: the path is a folder, sent as a zip")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	token := os.Getenv(worldexport.TokenEnv)
	if *target == "" || token == "" {
		fmt.Fprintf(stderr, "felis export: --target-url and %s are required\n", worldexport.TokenEnv)
		return 2
	}
	limitHeapToCgroup()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch *mode {
	case worldexport.ModeBackup:
		if *ref == "" {
			fmt.Fprintln(stderr, "felis export: --ref is required for a backup")
			return 2
		}
		err = exportBackup(ctx, *target, token, *ref, *backupRoot, *sum, stdout)
	case worldexport.ModeWorld:
		switch {
		case !*rawArchive:
			err = exportWorld(ctx, *target, token, *worldsRoot, stdout)
		case *skipEmpty && emptyWorld(*worldsRoot):
			fmt.Fprintf(stdout, "felis export: the world of %s holds no files, so no archive is stored\n", *server)
			err = declineArchive(ctx, *target, token, "empty")
		default:
			err = exportArchive(ctx, *target, token, *worldsRoot, *server, worldexport.HalfRestored(*unfinished), stdout)
		}
	case worldexport.ModeFiles:
		if *path == "" && len(selected) == 0 {
			fmt.Fprintln(stderr, "felis export: --path is required for files")
			return 2
		}
		if len(selected) > 0 {
			err = exportSelectedFiles(ctx, *target, token, *worldsRoot, selected, stdout)
		} else {
			err = exportFiles(ctx, *target, token, *worldsRoot, *path, *dir, stdout)
		}
	default:
		fmt.Fprintf(stderr, "felis export: --mode must be %s, %s or %s\n", worldexport.ModeWorld, worldexport.ModeBackup, worldexport.ModeFiles)
		return 2
	}
	switch {
	case errors.Is(err, errExportAbandoned):
		fmt.Fprintf(stdout, "felis export: server=%s mode=%s ended without a download: %v\n", *server, *mode, err)
		return 0
	case err != nil:
		fmt.Fprintf(stderr, "felis export: %v\n", err)
		if errors.Is(err, errBackupDigest) {
			return api.ExitCorruptArchive
		}
		return 1
	}
	fmt.Fprintf(stdout, "felis export: server=%s mode=%s downloaded\n", *server, *mode)
	return 0
}

// errExportAbandoned means nobody finished the download.
var errExportAbandoned = errors.New("the download was abandoned")

// archiveType is the content type of a world or backup export.
const archiveType = "application/gzip"

var errBackupDigest = errors.New("the backup archive does not match the sha256 recorded when it was written")

// Hash the entire source archive and abort upload before completion on a digest mismatch.
func exportBackup(ctx context.Context, target, token, ref, root, want string, stdout io.Writer) error {
	// Defense in depth: this process opens a ref it got from felis-api, so it confirms the ref stays on the backup mount.
	if !refWithinRoot(ref, root) {
		return fmt.Errorf("ref %q is not under backup root %q", ref, root)
	}
	f, err := os.Open(ref)
	if err != nil {
		return err
	}
	defer f.Close()
	var src io.Reader = f
	if want != "" {
		src = &digestReader{r: f, sum: sha256.New(), want: want}
	}
	var withheld []string
	var readErr error
	err = streamExport(ctx, target, token, archiveType, -1, func(w io.Writer) error {
		withheld, readErr = backup.FilterTarGz(ctx, w, src, archiveFilter)
		return readErr
	})
	if want != "" && readErr != nil && !errors.Is(readErr, io.ErrClosedPipe) && ctx.Err() == nil {
		// Unpacking a damaged archive stops early, and its digest is known only at the end of the file.
		if _, rest := io.Copy(io.Discard, src); errors.Is(rest, errBackupDigest) {
			err = rest
		}
	}
	if errors.Is(err, errBackupDigest) {
		return errBackupDigest // the jobs list shows it as it is, not wrapped as a read error
	}
	reportWithheld(stdout, len(withheld))
	return err
}

// exportArchive sends the world complete, secrets included, to the platform's own archive service.
func exportArchive(ctx context.Context, target, token, root, server string, unfinished worldexport.HalfRestored, stdout io.Writer) error {
	if halfRestored(root) {
		switch unfinished {
		case worldexport.HalfRestoredKeep:
		case worldexport.HalfRestoredSkip:
			return declineArchive(ctx, target, token, "half-restored")
		default:
			return halfRestoredError(server)
		}
	}
	if err := backup.CheckEntries(root); err != nil {
		return err
	}
	var skipped []string
	trailer := http.Header{
		archivetransfer.SkippedTrailer:  nil,
		archivetransfer.SoftwareTrailer: {archivetransfer.EncodeSoftware(backup.WorldSoftware(root))},
	}
	err := streamExportTrailer(ctx, target, token, archiveType, -1, trailer, func(w io.Writer) error {
		var err error
		skipped, _, err = backup.WriteTarGz(ctx, w, root, nil)
		if err == nil {
			trailer.Set(archivetransfer.SkippedTrailer, strconv.Itoa(len(skipped)))
		}
		return err
	})
	reportSkipped(stdout, len(skipped))
	return err
}

func reportSkipped(stdout io.Writer, n int) {
	if n > 0 {
		fmt.Fprintf(stdout, "felis export: left out %d entries a tar cannot hold (symbolic links, devices, sockets)\n", n)
	}
}

func declineArchive(ctx context.Context, target, token, why string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set(worldexport.DeclinedHeader, why)
	return sendExport(req, token)
}

// exportWorld streams the archive into the request body, so a world of any size needs no scratch space.
func exportWorld(ctx context.Context, target, token, root string, stdout io.Writer) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	guard := fileedit.NewGuard(r)
	r.Close()
	var skipped, withheld []string
	err = streamExport(ctx, target, token, archiveType, -1, func(w io.Writer) error {
		var err error
		skipped, withheld, err = backup.WriteTarGz(ctx, w, root, worldFilter(guard))
		return err
	})
	reportSkipped(stdout, len(skipped))
	reportWithheld(stdout, len(withheld))
	return err
}

// Stream files at their known length and directories as ZIPs; dir records the caller's observed type.
func exportFiles(ctx context.Context, target, token, root, path string, dir bool, stdout io.Writer) error {
	d, err := fileedit.OpenDownload(root, path, dir)
	if err != nil {
		return err
	}
	defer d.Close()
	err = streamExport(ctx, target, token, d.ContentType, d.Size, func(w io.Writer) error { return d.WriteTo(ctx, w) })
	reportLeftOutOfZip(stdout, d)
	return err
}

func reportLeftOutOfZip(stdout io.Writer, d *fileedit.Download) {
	if d.Skipped > 0 {
		fmt.Fprintf(stdout, "felis export: left out %d entries that a zip does not carry (symbolic links, devices, sockets) or that disappeared meanwhile\n", d.Skipped)
	}
	reportWithheld(stdout, d.Withheld)
}

func exportSelectedFiles(ctx context.Context, target, token, root string, paths []string, stdout io.Writer) error {
	d, err := fileedit.OpenSelectedDownload(root, paths)
	if err != nil {
		return err
	}
	defer d.Close()
	err = streamExport(ctx, target, token, d.ContentType, d.Size, func(w io.Writer) error { return d.WriteTo(ctx, w) })
	reportLeftOutOfZip(stdout, d)
	return err
}

func reportWithheld(stdout io.Writer, n int) {
	if n > 0 {
		fmt.Fprintf(stdout, "felis export: left out %d files that hold platform secrets\n", n)
	}
}

// worldFilter guards by file identity, so a link to a guarded file under another name is caught as well.
func worldFilter(g fileedit.Guard) backup.Filter {
	return func(name string, info fs.FileInfo) (bool, func([]byte) []byte) {
		if fileedit.InternalPath(name) {
			return true, nil
		}
		return guardAction(g.Rule(info))
	}
}

// archiveFilter guards by name, all a stored archive has.
func archiveFilter(name string, _ fs.FileInfo) (bool, func([]byte) []byte) {
	return guardAction(fileedit.ArchiveRule(name))
}

func guardAction(withhold, redact bool) (bool, func([]byte) []byte) {
	if redact {
		return withhold, fileedit.RedactProps
	}
	return withhold, nil
}

// digestReader turns r's EOF into errBackupDigest when the bytes do not hash to want.
type digestReader struct {
	r    io.Reader
	sum  hash.Hash
	want string
}

func (d *digestReader) Read(p []byte) (int, error) {
	n, err := d.r.Read(p)
	d.sum.Write(p[:n])
	if errors.Is(err, io.EOF) && !strings.EqualFold(hex.EncodeToString(d.sum.Sum(nil)), d.want) {
		return n, errBackupDigest
	}
	return n, err
}

// Abort chunked uploads on producer errors; the API verifies the digest before releasing the final bytes.
func streamExport(ctx context.Context, target, token, contentType string, size int64, write func(io.Writer) error) error {
	return streamExportTrailer(ctx, target, token, contentType, size, http.Header{}, write)
}

// streamExportTrailer sends trailer after the body; its keys must exist beforehand, and write may still set their values.
func streamExportTrailer(ctx context.Context, target, token, contentType string, size int64, trailer http.Header, write func(io.Writer) error) error {
	pr, pw := io.Pipe()
	trailer[worldexport.DigestTrailer] = nil
	werr := make(chan error, 1)
	go func() {
		sum := sha256.New()
		err := write(io.MultiWriter(pw, sum))
		if err == nil {
			// Set before the body ends, because the transport reads the trailer right after it.
			trailer.Set(worldexport.DigestTrailer, "sha-256=:"+base64.StdEncoding.EncodeToString(sum.Sum(nil))+":")
		}
		pw.CloseWithError(err)
		werr <- err
	}()
	err := putExport(ctx, target, token, contentType, pr, size, trailer)
	pr.CloseWithError(io.ErrClosedPipe)
	if w := <-werr; w != nil && !errors.Is(w, io.ErrClosedPipe) {
		return w
	}
	return err
}

// Upload tokens are single-use: reject redirects and carry known length separately from chunked framing.
func putExport(ctx context.Context, target, token, contentType string, body io.Reader, size int64, trailer http.Header) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, body)
	if err != nil {
		return err
	}
	req.ContentLength = -1
	req.Trailer = trailer
	if size >= 0 {
		req.Header.Set(worldexport.LengthHeader, strconv.FormatInt(size, 10))
	}
	req.Header.Set("Content-Type", contentType)
	return sendExport(req, token)
}

// answerWait covers the check of a whole uploaded archive, which the archive service finishes before it answers.
const answerWait = 2 * time.Hour

func sendExport(req *http.Request, token string) error {
	req.Header.Set("Authorization", "Bearer "+token)
	client := podnet.Client(answerWait)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if json.Unmarshal(raw, &e) != nil || e.Error.Message == "" {
		return fmt.Errorf("the platform answered %s: %s", resp.Status, bytes.TrimSpace(raw))
	}
	if e.Error.Code == "export_abandoned" {
		return fmt.Errorf("%w: %s", errExportAbandoned, e.Error.Message)
	}
	return fmt.Errorf("felis-api answered %s: %s", resp.Status, e.Error.Message)
}
