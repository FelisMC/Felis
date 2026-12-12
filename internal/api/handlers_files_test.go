package api

import (
	"context"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/fileedit"
)

type fakeFileEditor struct {
	err error

	calls         int
	gotOp         string
	gotServer     string
	gotPath       string
	gotPaths      []string
	gotQuery      string
	gotCursor     string
	gotContent    []byte
	gotExpect     string
	gotCreateOnly bool
	gotTo         string
	gotSource     fileedit.UploadSource
	gotOverwrite  bool
	gotValues     map[string]any
	// onUpload, when set, runs inside Upload the way the real Job fetches the
	// staged bytes while the handler waits.
	onUpload func(fileedit.UploadSource)

	entries     []fileedit.Entry
	extensions  []fileedit.Extension
	logTail     fileedit.LogTailPage
	truncated   bool
	free        int64
	content     []byte
	sum         string
	paperGlobal fileedit.PaperGlobalConfig

	// op is what StartUpload and StartUnzip answer (started), ops what Ops does.
	op       fileedit.OpState
	ops      []fileedit.OpState
	opsCalls int
	opsErr   error
}

func (f *fakeFileEditor) List(_ context.Context, server, path string) (fileedit.Listing, error) {
	f.calls++
	f.gotServer, f.gotPath = server, path
	return fileedit.Listing{Entries: f.entries, Truncated: f.truncated, Free: f.free}, f.err
}

func (f *fakeFileEditor) Search(_ context.Context, server, path, query string) (fileedit.Listing, error) {
	f.calls++
	f.gotOp, f.gotServer, f.gotPath, f.gotQuery = "search", server, path, query
	return fileedit.Listing{Entries: f.entries, Truncated: f.truncated, Free: f.free}, f.err
}

func (f *fakeFileEditor) Extensions(_ context.Context, server string) (fileedit.ExtensionList, error) {
	f.calls++
	f.gotOp, f.gotServer = "extensions", server
	return fileedit.ExtensionList{Entries: f.extensions, Truncated: f.truncated}, f.err
}

func (f *fakeFileEditor) ReadPaperGlobal(_ context.Context, server string) (fileedit.PaperGlobalConfig, error) {
	f.calls++
	f.gotOp, f.gotServer = "paper-global-read", server
	return f.paperGlobal, f.err
}

func (f *fakeFileEditor) PatchPaperGlobal(_ context.Context, server string, values map[string]any, expect string) (fileedit.PaperGlobalConfig, error) {
	f.calls++
	f.gotOp, f.gotServer, f.gotValues, f.gotExpect = "paper-global-patch", server, values, expect
	return f.paperGlobal, f.err
}

func (f *fakeFileEditor) LogTail(_ context.Context, server, cursor string) (fileedit.LogTailPage, error) {
	f.calls++
	f.gotOp, f.gotServer, f.gotCursor = "log-tail", server, cursor
	return f.logTail, f.err
}

func (f *fakeFileEditor) StartTransfer(_ context.Context, server, op string, paths []string, to string, overwrite bool) (fileedit.OpState, error) {
	f.calls++
	f.gotOp, f.gotServer, f.gotPaths, f.gotTo, f.gotOverwrite = op, server, paths, to, overwrite
	return f.started(op, to), f.err
}

func (f *fakeFileEditor) StartZip(_ context.Context, server string, paths []string, to string, overwrite bool) (fileedit.OpState, error) {
	f.calls++
	f.gotOp, f.gotServer, f.gotPaths, f.gotTo, f.gotOverwrite = "zip", server, paths, to, overwrite
	return f.started("zip", to), f.err
}

func (f *fakeFileEditor) Read(_ context.Context, server, path string) ([]byte, string, error) {
	f.calls++
	f.gotServer, f.gotPath = server, path
	return f.content, f.sum, f.err
}

func (f *fakeFileEditor) Write(_ context.Context, server, path string, content []byte, expect string, createOnly bool) (string, error) {
	f.calls++
	f.gotOp = fileedit.OpWrite
	f.gotServer, f.gotPath, f.gotContent, f.gotExpect, f.gotCreateOnly = server, path, content, expect, createOnly
	return f.sum, f.err
}

func (f *fakeFileEditor) Mkdir(_ context.Context, server, path string) error {
	f.calls++
	f.gotOp, f.gotServer, f.gotPath = fileedit.OpMkdir, server, path
	return f.err
}

func (f *fakeFileEditor) Delete(_ context.Context, server, path string) error {
	f.calls++
	f.gotOp, f.gotServer, f.gotPath = fileedit.OpDelete, server, path
	return f.err
}

func (f *fakeFileEditor) Rename(_ context.Context, server, path, to string) error {
	f.calls++
	f.gotOp, f.gotServer, f.gotPath, f.gotTo = fileedit.OpRename, server, path, to
	return f.err
}

func (f *fakeFileEditor) Upload(_ context.Context, server, path string, src fileedit.UploadSource, overwrite bool) error {
	f.calls++
	f.gotOp, f.gotServer, f.gotPath, f.gotSource, f.gotOverwrite = fileedit.OpUpload, server, path, src, overwrite
	if f.onUpload != nil {
		f.onUpload(src)
	}
	return f.err
}

func (f *fakeFileEditor) StartUpload(_ context.Context, server, path string, src fileedit.UploadSource, overwrite bool) (fileedit.OpState, error) {
	f.calls++
	f.gotOp, f.gotServer, f.gotPath, f.gotSource, f.gotOverwrite = fileedit.OpUpload, server, path, src, overwrite
	return f.started(fileedit.OpUpload, path), f.err
}

func (f *fakeFileEditor) StartUnzip(_ context.Context, server, path string, overwrite bool) (fileedit.OpState, error) {
	f.calls++
	f.gotOp, f.gotServer, f.gotPath, f.gotOverwrite = fileedit.OpUnzip, server, path, overwrite
	return f.started(fileedit.OpUnzip, path), f.err
}

// started is the op StartUpload and StartUnzip answer: f.op when a test set
// one, else a running op as the real Editor answers it.
func (f *fakeFileEditor) started(op, path string) fileedit.OpState {
	if f.op.ID != "" {
		return f.op
	}
	return fileedit.OpState{ID: "op" + strconv.Itoa(f.calls), Op: op, Path: path, State: fileedit.OpRunning, Started: time.Now()}
}

func (f *fakeFileEditor) Ops(_ context.Context, server string) ([]fileedit.OpState, error) {
	f.opsCalls++
	f.gotServer = server
	return f.ops, f.opsErr
}

// testSum is a well-formed sha256 hex digest for the fake to hand out.
var testSum = strings.Repeat("a", 64)
