package api

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/naming"
)

// heldSource serves half of a file and the rest once sendRest is called.
func heldSource(t *testing.T) (client *http.Client, sendRest func()) {
	t.Helper()
	finish := make(chan struct{})
	sendRest = sync.OnceFunc(func() { close(finish) })
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "8")
		_, _ = io.WriteString(w, "half")
		w.(http.Flusher).Flush()
		<-finish
		_, _ = io.WriteString(w, "rest")
	}))
	t.Cleanup(source.Close)
	t.Cleanup(sendRest)
	return &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, network, source.Listener.Addr().String())
		},
	}}, sendRest
}

func awaitDownloadEnd(t *testing.T, a *API, server string) {
	t.Helper()
	running := func() bool {
		ops := a.fileDownloads.list(server, a.now())
		return len(ops) > 0 && ops[0].State == fileedit.OpRunning
	}
	for deadline := time.Now().Add(10 * time.Second); running(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the download never ended")
		}
	}
}

func wantRefusedOp(t *testing.T, h http.Handler, files, code string) {
	t.Helper()
	w := do(h, "GET", files+"/ops", "", nil)
	var got struct {
		Ops []fileOpView `json:"ops"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("files/ops = %d %s: %v", w.Code, w.Body, err)
	}
	if len(got.Ops) != 1 || got.Ops[0].Error == nil || got.Ops[0].Error.Code != code {
		t.Fatalf("files/ops = %s, want one operation refused as %s", w.Body, code)
	}
}

func TestDownloadNeverLandsOnceAccessEnds(t *testing.T) {
	for _, tc := range []struct {
		name, server string
		p            *Principal
		err          error
		want         string
	}{
		{"session ended", "survival", nil, errUnauthorized, "unauthorized"},
		{"owner demoted to admin", naming.SystemLoginServer,
			&Principal{UserID: "u-owner", Username: "owner", Role: "admin", ViaAdminAccess: true}, nil, "login_owner_only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, cl, ext := seedCollaboratorFixture(t, "Stopped", false)
			cl.byName[naming.SystemLoginServer] = &ServerInfo{
				Name: naming.SystemLoginServer, Subdomain: naming.SystemLoginServer,
				Phase: string(v1alpha1.PhaseStopped), DesiredState: string(v1alpha1.DesiredStopped),
			}
			a.Files.(*fakeFileEditor).free = 1 << 20
			owner, _ := ext.Authenticate(nil)
			client, sendRest := heldSource(t)
			a.FileDownloadClient = client

			h, files := a.ExternalHandler(), "/api/v1/servers/"+tc.server+"/files"
			w := do(h, "POST", files+"/from-url",
				`{"url":"http://downloads.example.com/plugin.jar","path":"plugins/plugin.jar"}`, jsonHeader)
			if w.Code != http.StatusAccepted {
				t.Fatalf("start the download = %d %s, want 202", w.Code, w.Body)
			}

			ext.set(tc.p, tc.err)
			sendRest()
			awaitDownloadEnd(t, a, tc.server)

			ext.set(owner, nil)
			wantRefusedOp(t, h, files, tc.want)
			if op := a.Files.(*fakeFileEditor).gotOp; op == fileedit.OpUpload {
				t.Fatal("the file was written although access had ended")
			}
		})
	}
}

func TestCancelledDownloadNeverReplacesAFile(t *testing.T) {
	a, _, _, _ := seedCollaboratorFixture(t, "Stopped", false)
	editor := a.Files.(*fakeFileEditor)
	editor.entries, editor.free = []fileedit.Entry{{Name: "plugin.jar"}}, 1<<20
	client, sendRest := heldSource(t)
	a.FileDownloadClient = client

	h, files := a.ExternalHandler(), "/api/v1/servers/survival/files"
	w := do(h, "POST", files+"/from-url",
		`{"url":"http://downloads.example.com/plugin.jar","path":"plugins/plugin.jar","overwrite":true}`, jsonHeader)
	var started struct {
		Op fileOpView `json:"op"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil || w.Code != http.StatusAccepted {
		t.Fatalf("start the download = %d %s: %v", w.Code, w.Body, err)
	}
	if w := do(h, "DELETE", files+"/ops/"+started.Op.ID, "", nil); w.Code != http.StatusNoContent {
		t.Fatalf("cancel the download = %d %s, want 204", w.Code, w.Body)
	}
	sendRest()
	awaitDownloadEnd(t, a, "survival")

	if editor.gotOp == fileedit.OpUpload {
		t.Fatal("the cancelled download replaced the file")
	}
	wantRefusedOp(t, h, files, "download_cancelled")
}
