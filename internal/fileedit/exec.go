package fileedit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/safeopen"
	"felis.lolicon.best/internal/software"
)

// World owners can upload executable plugins inside their server mount; all paths remain contained by os.Root.
const (
	OpList             = "list"
	OpRead             = "read"
	OpWrite            = "write"
	OpMkdir            = "mkdir"
	OpDelete           = "delete"
	OpRename           = "rename"
	OpUpload           = "upload"
	OpUnzip            = "unzip"
	OpSearch           = "search"
	OpCopy             = "copy"
	OpMove             = "move"
	OpZip              = "zip"
	OpExtensions       = "extensions"
	OpModTags          = "mod-tags"
	OpLogTail          = "log-tail"
	OpDiskUsage        = "disk-usage"
	OpSweep            = "sweep"
	OpPaperGlobalRead  = "paper-global-read"
	OpPaperGlobalPatch = "paper-global-patch"
)

func mutates(op string) bool {
	return !browses(op) && !scans(op)
}

// browses marks what a person reads, which a shared session answers.
func browses(op string) bool {
	switch op {
	case OpList, OpRead, OpSearch, OpExtensions, OpPaperGlobalRead, OpLogTail:
		return true
	default:
		return false
	}
}

// scans marks what the platform itself reads in the background.
func scans(op string) bool { return op == OpDiskUsage || op == OpModTags }

// growsWorld marks the operations that may only fill the space the server has left.
func growsWorld(op string) bool {
	return op == OpUpload || op == OpUnzip || op == OpCopy || op == OpZip
}

func validOp(op string) bool {
	switch op {
	case OpList, OpRead, OpWrite, OpMkdir, OpDelete, OpRename, OpUpload, OpUnzip, OpSearch, OpCopy, OpMove, OpZip,
		OpExtensions, OpModTags, OpPaperGlobalRead, OpPaperGlobalPatch, OpLogTail, OpDiskUsage, OpSweep:
		return true
	default:
		return false
	}
}

// Caller mistakes return Result codes; infrastructure failures return errors and exit nonzero.
const (
	CodeBadPath  = "bad_path"
	CodeNotFound = "not_found"
	CodeTooLarge = "too_large"
	CodeConflict = "conflict"
	CodeRecovery = "rollback_incomplete"
	// CodeNoSpace preserves the original file because replacement is atomic.
	CodeNoSpace        = "no_space"
	CodeExists         = "exists"
	CodeDigestMismatch = "digest_mismatch"
	// CodeProtected refuses to move the files Felis manages.
	CodeProtected = "path_protected"
	// CodeInterrupted reports a fault of the volume or its node, which says nothing about the path.
	CodeInterrupted   = "files_interrupted"
	CodeSourceChanged = "source_changed"
)

// ResultPrefix identifies compact JSON in merged stdout and stderr; readers select the last marked line.
const ResultPrefix = "FELIS-FILES-RESULT: "

// ContentEnv splits base64 content across variables below execve's per-string limit; jobs:get can read the content in the spec.
const (
	ContentEnv      = "FELIS_FILE_CONTENT"
	ContentPartsEnv = ContentEnv + "_PARTS"
	contentChunk    = 64 << 10
)

// UploadTokenEnv grants one fetch of this Job's staged upload.
const UploadTokenEnv = "FELIS_UPLOAD_TOKEN"

// Write size bounds the Job spec, read and listing limits bound pod-log memory, and one-request uploads stay below the edge body limit.
const (
	MaxInlineWriteBytes = 256 << 10
	MaxWriteBytes       = 5 << 20
	MaxReadBytes        = 5 << 20
	MaxEntries          = 2000
	MaxUploadBytes      = 64 << 20
)

// maxListScan bounds how many names a listing reads before it sorts them.
const maxListScan = 50_000

type Entry struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	IsDir   bool      `json:"is_dir"`
	ModTime time.Time `json:"mod_time"`
}

// Result.Content is []byte so JSON preserves arbitrary bytes through base64 encoding.
type Result struct {
	// Code and Error are both empty on success.
	Code  string `json:"code,omitempty"`
	Error string `json:"error,omitempty"`

	Entries     []Entry            `json:"entries,omitempty"`
	Content     []byte             `json:"content,omitempty"`
	Truncated   bool               `json:"truncated,omitempty"`
	Extensions  []Extension        `json:"extensions,omitempty"`
	PaperGlobal *PaperGlobalConfig `json:"paper_global,omitempty"`
	LogTail     *LogTailPage       `json:"log_tail,omitempty"`
	UsedBytes   *int64             `json:"used_bytes,omitempty"`
	// Closed counts the entries a disk scan could not open.
	Closed int `json:"closed,omitempty"`
	// ModTags are the tags and registry entries that the mods define, by folder.
	ModTags map[string][]string `json:"mod_tags,omitempty"`
	// Leftovers lists folders in which a file operation that died left temporary entries.
	Leftovers []string `json:"leftovers,omitempty"`
	SweepNow  bool     `json:"sweep_now,omitempty"`
	// Deletions lists the hidden folders whose contents were being deleted.
	Deletions []string `json:"deletions,omitempty"`
	// Staged is how much of UsedBytes lies in the temporary files of each running operation, by stagingSuffix.
	Staged map[string]int64 `json:"staged,omitempty"`
	// SHA256 covers on-disk bytes before redaction, or the current file on conflict; use it as the next write's expected hash.
	SHA256 string `json:"sha256,omitempty"`
	// ContentSHA256 covers transmitted bytes after redaction.
	ContentSHA256 string `json:"content_sha256,omitempty"`

	// Conflicts is sorted and capped by count and name bytes; ConflictCount reports the total.
	Conflicts     []string `json:"conflicts,omitempty"`
	ConflictCount int      `json:"conflict_count,omitempty"`
	Entry         string   `json:"entry,omitempty"`
	RecoveryPaths []string `json:"recovery_paths,omitempty"`
	// Need and Avail are bytes; listings use Avail=-1 when free space is unknown.
	Need  int64 `json:"need,omitempty"`
	Avail int64 `json:"avail,omitempty"`
	Files int   `json:"files,omitempty"`
	Bytes int64 `json:"bytes,omitempty"`
	// Grew is how many bytes the world gained, less the files that were replaced.
	Grew int64 `json:"grew,omitempty"`
	// Skipped and Withheld count the entries a zip leaves out.
	Skipped  int `json:"skipped,omitempty"`
	Withheld int `json:"withheld,omitempty"`
}

type Request struct {
	Op     string
	Path   string
	To     string
	Query  string
	Cursor string
	Paths  []string
	// Expect conditions writes on the current file hash; ContentSHA256 verifies incoming bytes before any modification.
	Content       []byte
	Expect        string
	ContentSHA256 string
	CreateOnly    bool
	Upload        *Upload
	Overwrite     bool
	// StorageLeft is what the server's storage allotment had left at StorageSampledAt, nil when unknown.
	StorageLeft      *int64
	StorageSampledAt time.Time
	// OpID names the operation's temporary entries; empty picks a random name.
	OpID string
	// Abandoned lists the temporary entries of operations that ended without a result.
	Abandoned []string
	// Progress runs frequently from the copy loop; the caller must throttle updates.
	Progress func(done, total int64)
}

// Upload verifies both declared size and SHA-256 before replacing the destination.
type Upload struct {
	Size   int64
	SHA256 string
	// Open runs only after target checks pass so rejected uploads do not fetch bytes.
	Open func() (io.ReadCloser, error)
	// Landed releases staging only after success; failed Jobs can retry without reuploading.
	Landed func()
}

// Execute routes every filesystem access through os.Root; absolute paths and escapes remain errors rather than being reinterpreted.
func Execute(root string, req Request) (Result, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return Result{}, fmt.Errorf("open world root %q: %w", root, err)
	}
	defer r.Close()

	path := actualPath(req.Path)
	if path == "" {
		path = "."
	}
	req.To = actualPath(req.To)

	if InternalPath(path) || InternalPath(req.To) {
		return Result{Code: CodeBadPath, Error: "internal operation staging is not accessible"}, nil
	}
	if mutates(req.Op) {
		req.StorageLeft = reclaimAbandoned(r, req.Abandoned, req.StorageLeft, req.StorageSampledAt)
	}
	switch req.Op {
	case OpList:
		return list(r, root, path), nil
	case OpRead:
		return read(r, path), nil
	case OpSearch:
		return search(r, path, req.Query), nil
	case OpExtensions:
		return extensions(r), nil
	case OpModTags:
		return modTags(r), nil
	case OpPaperGlobalRead, OpPaperGlobalPatch:
		return paperGlobal(r, req), nil
	case OpLogTail:
		return logTail(r, req.Cursor), nil
	case OpDiskUsage:
		if req.Path != "" || req.To != "" {
			return Result{Code: CodeBadPath, Error: "disk usage is sampled only at the world root"}, nil
		}
		res := diskUsage(r)
		res.Leftovers, res.SweepNow = addAbandoned(r, res.Leftovers, req.Abandoned)
		return res, nil
	case OpSweep:
		return sweepFolders(r, req.Paths), nil
	case OpWrite:
		return write(r, path, req.Content, req.ContentSHA256, req.Expect, req.CreateOnly), nil
	case OpMkdir:
		return mkdir(r, path), nil
	case OpDelete:
		return remove(r, path, req), nil
	case OpRename:
		return rename(r, path, req.To), nil
	case OpUpload:
		if req.Upload == nil {
			return Result{}, errors.New("an upload needs a source")
		}
		return upload(r, root, path, req)
	case OpCopy, OpMove:
		return transfer(r, root, req), nil
	case OpZip:
		return packZip(r, root, req), nil
	case OpUnzip:
		return unzip(r, root, path, req), nil
	default:
		return Result{}, fmt.Errorf("unknown op %q", req.Op)
	}
}

func list(r *os.Root, rootPath, path string) Result {
	f, err := r.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return failure(err, path)
	}
	defer f.Close()

	// Read one extra entry to detect truncation without traversing the whole directory.
	dirents, err := f.ReadDir(maxListScan + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return failure(err, path)
	}
	truncated := len(dirents) > maxListScan
	dirents = slices.DeleteFunc(dirents, func(de fs.DirEntry) bool { return InternalPath(de.Name()) })
	slices.SortFunc(dirents, foldersFirst)
	if len(dirents) > MaxEntries {
		dirents, truncated = dirents[:MaxEntries], true
	}

	entries := make([]Entry, 0, len(dirents))
	for _, de := range dirents {
		e := Entry{Name: shownName(de.Name()), IsDir: de.IsDir()}
		// Retain names with zero size and time when an entry disappears between ReadDir and Info.
		if info, err := de.Info(); err == nil {
			e.Size, e.ModTime = info.Size(), info.ModTime()
		}
		entries = append(entries, e)
	}
	res := Result{Entries: entries, Truncated: truncated, Avail: -1}
	if avail, _, err := statfs(rootPath); err == nil {
		res.Avail = int64(min(avail, math.MaxInt64))
	}
	return res
}

func foldersFirst(a, b fs.DirEntry) int {
	if a.IsDir() == b.IsDir() {
		return strings.Compare(a.Name(), b.Name())
	}
	if a.IsDir() {
		return -1
	}
	return 1
}

// secretConfigPath holds the shared forwarding key; deny reads to prevent cross-server credential exposure.
const secretConfigPath = "config/paper-global.yml"

func read(r *os.Root, name string) Result {
	// Use Linux path cleaning to recognize alternate spellings of the protected config path.
	if path.Clean(name) == secretConfigPath {
		return Result{Code: CodeBadPath, Error: fmt.Sprintf(
			"%s holds the proxy forwarding secret, which is shared cluster-wide, and is not readable through the editor", name)}
	}

	f, info, err := safeopen.Regular(r, name)
	if err != nil {
		return failure(err, name)
	}
	defer f.Close()
	withhold, redact := NewGuard(r).Rule(info)
	if withhold {
		return Result{Code: CodeBadPath, Error: fmt.Sprintf(
			"%s is the file holding the proxy forwarding secret, which is shared cluster-wide, and is not readable through the editor", name)}
	}
	if info.Size() > MaxReadBytes {
		return Result{Code: CodeTooLarge, Error: fmt.Sprintf(
			"%s is %d bytes; the editor reads at most %d", name, info.Size(), MaxReadBytes)}
	}

	// LimitReader also bounds files that grow after Stat.
	b, err := io.ReadAll(io.LimitReader(f, MaxReadBytes+1))
	if err != nil {
		return failure(err, name)
	}
	if len(b) > MaxReadBytes {
		return Result{Code: CodeTooLarge, Error: "the file grew beyond the editor limit"}
	}
	content := b
	if redact {
		content = RedactProps(b)
	}
	return Result{Content: content, SHA256: digest(b), ContentSHA256: digest(content)}
}

// write checks the expected file hash and incoming content digest before atomic replacement; it never creates parent directories.
func write(r *os.Root, name string, content []byte, sum, expect string, createOnly bool) Result {
	if sum != "" {
		if got := digest(content); got != sum {
			return Result{Code: CodeDigestMismatch, Error: fmt.Sprintf(
				"the content hashes to %s and was sent as %s; nothing was written", got, sum)}
		}
	}
	if len(content) > MaxWriteBytes {
		return Result{Code: CodeTooLarge, Error: fmt.Sprintf(
			"content is %d bytes; the editor writes at most %d", len(content), MaxWriteBytes)}
	}
	target, mode, res := landingTarget(r, name, !createOnly)
	if res.Code != "" {
		return res
	}
	if name == naming.ExperienceConfigFile && target != name {
		return Result{Code: CodeBadPath, Error: "the experience config must be a regular file, not a symlink"}
	}
	check := func() Result {
		switch {
		case expect != "":
			return checkUnchanged(r, name, target, expect)
		case createOnly:
			return checkAbsent(r, name)
		default:
			return Result{}
		}
	}
	if res := check(); res.Code != "" {
		return res
	}
	content, res = preserveSecretProps(r, name, target, content, expect)
	if res.Code != "" {
		return res
	}
	res, _ = landChecked(r, name, stagingPath(OpWrite, target, ""), target, mode, func(w io.Writer) error {
		_, err := w.Write(content)
		return err
	}, func() Result {
		if res := check(); res.Code != "" || len(bytes.TrimSpace(content)) > 0 {
			return res
		}
		return forgetKeptSettings(r, name)
	})
	if res.Code == "" {
		res.SHA256 = digest(content)
	}
	return res
}

// KeptSettingsDir holds the settings of the last start, without their credentials, for a start that finds them emptied by a power failure.
const KeptSettingsDir = software.ManagedDir + "/settings"

// forgetKeptSettings keeps the next start from restoring a file that is emptied on purpose.
func forgetKeptSettings(r *os.Root, name string) Result {
	if err := r.RemoveAll(path.Join(KeptSettingsDir, name)); err != nil {
		return failure(err, name)
	}
	return Result{}
}

// landingTarget follows only contained symlinks and preserves target mode; mayExist=false rejects every existing path, including dangling links.
func landingTarget(r *os.Root, name string, mayExist bool) (string, fs.FileMode, Result) {
	if !mayExist {
		if res := checkAbsent(r, name); res.Code != "" {
			return "", 0, res
		}
	}
	target, res := resolveLink(r, name)
	if res.Code != "" {
		return "", 0, res
	}
	info, err := r.Lstat(target)
	switch {
	case err == nil && info.IsDir():
		return "", 0, Result{Code: CodeBadPath, Error: fmt.Sprintf("%s is a directory, not a file", name)}
	case err == nil && !info.Mode().IsRegular():
		return "", 0, Result{Code: CodeBadPath, Error: fmt.Sprintf("%s is not a regular file", name)}
	case err == nil:
		return target, info.Mode().Perm(), Result{}
	case errors.Is(err, fs.ErrNotExist):
		return target, 0o644, Result{}
	default:
		return "", 0, failure(err, name)
	}
}

// transferError distinguishes failed upload fetches from caller-facing filesystem errors.
type transferError struct{ err error }

func (e *transferError) Error() string { return "fetch upload: " + e.err.Error() }
func (e *transferError) Unwrap() error { return e.err }

const NameMax = 255

// landChecked writes and syncs the temporary sibling tmp before rename so failures preserve either the old or complete new file.
func landChecked(r *os.Root, name, tmp, target string, mode fs.FileMode, fill func(io.Writer) error, check func() Result) (Result, error) {
	f, err := r.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, mode)
	if errors.Is(err, fs.ErrNotExist) {
		return Result{Code: CodeNotFound, Error: fmt.Sprintf("folder %s does not exist", path.Dir(name))}, nil
	}
	if err != nil {
		return writeFailure(err, name), nil
	}
	renamed := false
	defer func() {
		if !renamed {
			_ = r.Remove(tmp)
		}
	}()
	// Apply mode explicitly because creation permissions are filtered by umask.
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return writeFailure(err, name), nil
	}
	if err := fill(f); err != nil {
		f.Close()
		var te *transferError
		if errors.As(err, &te) {
			return Result{}, err
		}
		return writeFailure(err, name), nil
	}
	if err := allowRunning(f, mode); err != nil {
		f.Close()
		return writeFailure(err, name), nil
	}
	// Sync before rename for durability and check Close errors instead of discarding buffered-write failures.
	if err := syncWritten(f); err != nil {
		f.Close()
		return writeFailure(err, name), nil
	}
	if err := f.Close(); err != nil {
		return writeFailure(err, name), nil
	}
	// A start repairs the owners of a game server's files where this fails.
	_ = ownWritten(r, tmp, target)
	if check != nil {
		defer lockReplacements(r)()
		if res := check(); res.Code != "" {
			return res, nil
		}
	}
	if err := r.Rename(tmp, target); err != nil {
		return writeFailure(err, name), nil
	}
	renamed = true
	syncDir(r, path.Dir(target))
	return Result{}, nil
}

// lockReplacements orders the final check and rename of file Jobs sharing a volume; filesystems without flock proceed unlocked.
func lockReplacements(r *os.Root) (unlock func()) {
	d, err := r.Open(".")
	if err != nil {
		return func() {}
	}
	_ = syscall.Flock(int(d.Fd()), syscall.LOCK_EX)
	return func() { d.Close() }
}

// syncDir is best effort after a committed change so a flush failure cannot make the completed edit appear retryable.
func syncDir(r *os.Root, dir string) {
	if d, err := r.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// upload checks available space before fetching and requires the full replacement size free beside the existing file.
func upload(r *os.Root, rootPath, name string, req Request) (Result, error) {
	u, progress := *req.Upload, req.Progress
	target, mode, res := landingTarget(r, name, req.Overwrite)
	if res.Code != "" {
		return res, nil
	}
	replaced := fileSize(r, target)
	if free, ok := spaceLeft(rootPath, req.StorageLeft); ok && u.Size > free {
		return Result{Code: CodeNoSpace, Need: u.Size, Avail: free, Error: fmt.Sprintf(
			"%s is %d bytes and the server has %d free; nothing was changed", name, u.Size, free)}, nil
	}
	check := func() Result {
		if !req.Overwrite {
			if res := checkAbsent(r, name); res.Code != "" {
				return res
			}
		}
		if u.Size > 0 {
			return Result{}
		}
		return forgetKeptSettings(r, name)
	}
	res, err := landChecked(r, name, stagingPath(OpUpload, target, req.OpID), target, mode, func(w io.Writer) error {
		body, err := u.Open()
		if err != nil {
			return &transferError{err}
		}
		defer body.Close()
		h := sha256.New()
		var done int64
		out := io.MultiWriter(w, h)
		if progress != nil {
			out = countingWriter{out, func(n int) { done += int64(n); progress(done, u.Size) }}
		}
		n, err := io.Copy(out, sourceReader{io.LimitReader(body, u.Size+1)})
		if err != nil {
			return err
		}
		if n != u.Size {
			return &transferError{fmt.Errorf("got %d bytes, expected %d", n, u.Size)}
		}
		if sum := hex.EncodeToString(h.Sum(nil)); sum != u.SHA256 {
			return &transferError{fmt.Errorf("got sha256 %s, expected %s", sum, u.SHA256)}
		}
		return nil
	}, check)
	if err != nil || res.Code != "" {
		return res, err
	}
	res.Grew = u.Size - replaced
	if u.Landed != nil {
		u.Landed()
	}
	return res, nil
}

func fileSize(r *os.Root, name string) int64 {
	info, err := r.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

// sourceReader distinguishes network read errors from destination-space failures.
type sourceReader struct{ r io.Reader }

func (s sourceReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = &transferError{err}
	}
	return n, err
}

func mkdir(r *os.Root, name string) Result {
	name = path.Clean(name)
	if name == "." {
		return Result{Code: CodeBadPath, Error: "a folder needs a name"}
	}
	if err := r.Mkdir(name, 0o755); err != nil {
		switch {
		case errors.Is(err, fs.ErrExist):
			return Result{Code: CodeExists, Error: fmt.Sprintf("%s already exists", name)}
		case errors.Is(err, fs.ErrNotExist):
			return Result{Code: CodeNotFound, Error: fmt.Sprintf("folder %s does not exist", path.Dir(name))}
		}
		return writeFailure(err, name)
	}
	_ = ownWritten(r, name, path.Dir(name))
	syncDir(r, path.Dir(name))
	return Result{}
}

// remove deletes symlinks without following them and refuses the world root; a folder is hidden first, so an interrupted deletion leaves no part of it in view.
func remove(r *os.Root, name string, req Request) Result {
	name = path.Clean(name)
	if name == "." {
		return Result{Code: CodeBadPath, Error: "the server's root folder cannot be deleted"}
	}
	info, err := r.Lstat(name)
	if err != nil {
		return failure(err, name)
	}
	doomed := name
	if hidden := stagingPath(OpDelete, name, req.OpID); info.IsDir() && renameNoReplace(r, name, hidden) == nil {
		doomed = hidden
		syncDir(r, path.Dir(name))
		if req.Progress != nil {
			req.Progress(0, 0)
		}
	}
	if err := removeTree(r, doomed); err != nil {
		_ = renameNoReplace(r, doomed, name)
		if info.IsDir() {
			return Result{Code: CodeInterrupted, Error: err.Error()}
		}
		return failure(err, name)
	}
	syncDir(r, path.Dir(name))
	return Result{}
}

// removeTree also deletes folders whose mode denies their owner access.
func removeTree(r *os.Root, name string) error {
	err := r.RemoveAll(name)
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	unlockFolders(r, name)
	return r.RemoveAll(name)
}

func unlockFolders(r *os.Root, name string) {
	info, err := r.Lstat(name)
	if err != nil || !info.IsDir() {
		return
	}
	if info.Mode().Perm()&0o700 != 0o700 {
		_ = r.Chmod(name, 0o700)
	}
	dir, err := r.Open(name)
	if err != nil {
		return
	}
	entries, _ := dir.ReadDir(-1)
	dir.Close()
	for _, entry := range entries {
		if entry.IsDir() {
			unlockFolders(r, path.Join(name, entry.Name()))
		}
	}
}

func rename(r *os.Root, from, to string) Result {
	from, to = path.Clean(from), path.Clean(to)
	if from == "." || to == "." {
		return Result{Code: CodeBadPath, Error: "the server's root folder cannot be moved"}
	}
	info, err := r.Lstat(from)
	if err != nil {
		return failure(err, from)
	}
	if res := guardMove(r, from, info); res.Code != "" {
		return res
	}
	defer lockReplacements(r)()
	if res := checkAbsent(r, to); res.Code != "" {
		return res
	}
	err = renameFree(r, from, to)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrExist):
		return Result{Code: CodeExists, Error: fmt.Sprintf("%s already exists", to)}
	case errors.Is(err, fs.ErrNotExist):
		return Result{Code: CodeNotFound, Error: fmt.Sprintf("folder %s does not exist", path.Dir(to))}
	default:
		return failure(err, to)
	}
	syncDir(r, path.Dir(from))
	syncDir(r, path.Dir(to))
	return Result{}
}

// renameFree relies on the caller's check that to is free where the filesystem has no rename that refuses to replace.
func renameFree(r *os.Root, from, to string) error {
	err := renameNoReplace(r, from, to)
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, errors.ErrUnsupported) {
		return r.Rename(from, to)
	}
	return err
}

// guardedPaths cannot be renamed because moving secret-bearing files would bypass name-based read protection.
var guardedPaths = append([]string{secretConfigPath, path.Dir(secretConfigPath), paperBackupDir}, redactedPaths...)

// guardMove compares file identity so aliases and contained symlinks cannot bypass protected-path checks.
func guardMove(r *os.Root, from string, info fs.FileInfo) Result {
	for _, g := range guardedPaths {
		for _, stat := range []func(string) (fs.FileInfo, error){r.Lstat, r.Stat} {
			if gi, err := stat(g); err == nil && os.SameFile(info, gi) {
				return Result{Code: CodeProtected, Error: fmt.Sprintf(
					"%s is managed by felis and cannot be moved or renamed", from)}
			}
		}
	}
	return Result{}
}

// spaceLeft is the smaller of the volume's free bytes and the storage allotment's remainder; ok is false when neither is known.
func spaceLeft(rootPath string, storageLeft *int64) (free int64, ok bool) {
	if storageLeft != nil {
		free, ok = max(*storageLeft, 0), true
	}
	if avail, _, err := statfs(rootPath); err == nil && (!ok || avail < uint64(free)) {
		free, ok = int64(min(avail, math.MaxInt64)), true
	}
	return free, ok
}

func writeFailure(err error, name string) Result {
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return Result{Code: CodeNoSpace, Error: fmt.Sprintf(
			"the server's volume is full; %s was left unchanged", name)}
	}
	return failure(err, name)
}

const maxLinkHops = 8

// resolveLink follows final-component symlinks relative to their containing directory and rejects absolute or escaping targets.
func resolveLink(r *os.Root, name string) (string, Result) {
	cur := name
	for range maxLinkHops {
		info, err := r.Lstat(cur)
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			return cur, Result{}
		}
		dest, err := r.Readlink(cur)
		if err != nil {
			return "", failure(err, name)
		}
		if path.IsAbs(dest) {
			return "", Result{Code: CodeBadPath, Error: fmt.Sprintf(
				"%s is a symbolic link to %s, outside the server's files", name, dest)}
		}
		cur = path.Join(path.Dir(cur), dest)
		if cur == ".." || strings.HasPrefix(cur, "../") {
			return "", Result{Code: CodeBadPath, Error: fmt.Sprintf(
				"%s is a symbolic link leading outside the server's files", name)}
		}
	}
	return "", Result{Code: CodeBadPath, Error: fmt.Sprintf("%s: too many levels of symbolic links", name)}
}

// checkUnchanged treats files beyond MaxReadBytes as conflicts because they could not be the version the client read.
func checkUnchanged(r *os.Root, name, target, expect string) Result {
	conflict := func(now, why string) Result {
		return Result{Code: CodeConflict, SHA256: now, Error: fmt.Sprintf(
			"%s %s since it was opened; reload it, or save again to overwrite", name, why)}
	}
	f, info, err := safeopen.Regular(r, target)
	if errors.Is(err, fs.ErrNotExist) {
		return conflict("", "was deleted")
	}
	if err != nil {
		return failure(err, name)
	}
	defer f.Close()
	if info.Size() > MaxReadBytes {
		return conflict("", "has changed")
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, MaxReadBytes+1)); err != nil {
		return failure(err, name)
	}
	if now := hex.EncodeToString(h.Sum(nil)); now != expect {
		return conflict(now, "has changed")
	}
	return Result{}
}

func checkAbsent(r *os.Root, name string) Result {
	_, err := r.Lstat(name)
	switch {
	case err == nil:
		return Result{Code: CodeExists, Error: fmt.Sprintf("%s already exists", name)}
	case errors.Is(err, fs.ErrNotExist):
		return Result{}
	default:
		return failure(err, name)
	}
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

var syncWritten = func(f *os.File) error { return f.Sync() }

// ownWritten gives name the owner of the file at target, or of the folder that will hold it.
var ownWritten = func(r *os.Root, name, target string) error {
	info, err := r.Lstat(target)
	for errors.Is(err, fs.ErrNotExist) && target != "." {
		target = path.Dir(target)
		info, err = r.Lstat(target)
	}
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return errors.ErrUnsupported
	}
	return r.Lchown(name, int(st.Uid), int(st.Gid))
}

// allowRunning lets whoever may read a program or script run it as well, since an upload carries no permissions.
func allowRunning(f *os.File, mode fs.FileMode) error {
	head := make([]byte, 4)
	n, err := f.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if head = head[:n]; !bytes.Equal(head, []byte("\x7fELF")) && !bytes.HasPrefix(head, []byte("#!")) {
		return nil
	}
	return f.Chmod(mode | mode>>2&0o111)
}

var volumeFaults = []syscall.Errno{
	syscall.EIO, syscall.EBUSY, syscall.EROFS, syscall.ESTALE, syscall.EMFILE, syscall.ENFILE, syscall.ENOMEM, syscall.ENOTEMPTY,
}

// failure maps missing paths to not_found, faults of the volume to files_interrupted and other filesystem errors to bad_path, including os.Root containment failures.
func failure(err error, path string) Result {
	if errors.Is(err, fs.ErrNotExist) {
		return Result{Code: CodeNotFound, Error: fmt.Sprintf("%s does not exist", path)}
	}
	if slices.ContainsFunc(volumeFaults, func(fault syscall.Errno) bool { return errors.Is(err, fault) }) {
		return Result{Code: CodeInterrupted, Error: err.Error()}
	}
	return Result{Code: CodeBadPath, Error: err.Error()}
}

// Print emits compact JSON on one marked log line; multiline output cannot be recovered by the prefix reader.
func Print(w io.Writer, res Result) error {
	res.Entry = shownName(res.Entry)
	recovery := make([]string, len(res.RecoveryPaths))
	for i, name := range res.RecoveryPaths {
		recovery[i] = shownName(name)
	}
	res.RecoveryPaths = recovery
	b, err := json.Marshal(res)
	if err != nil {
		return fmt.Errorf("marshal result: %w", err)
	}
	_, err = fmt.Fprintf(w, "%s%s\n", ResultPrefix, b)
	return err
}
