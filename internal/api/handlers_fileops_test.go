package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"felis.lolicon.best/internal/fileedit"
)

func stageUpload(t *testing.T, h http.Handler, uploads, content string) string {
	t.Helper()
	w := do(h, "POST", uploads+"?path=world/level.dat", fmt.Sprintf(`{"size":%d}`, len(content)), jsonHeader)
	var begun fileSessionView
	if err := json.Unmarshal(w.Body.Bytes(), &begun); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("begin the upload = %d %s, want 201", w.Code, w.Body)
	}
	sum := sha256.Sum256([]byte(content))
	digest := "sha-256=:" + base64.StdEncoding.EncodeToString(sum[:]) + ":"
	w = do(h, "PUT", uploads+"/"+begun.ID+"?offset=0", content, map[string]string{"Content-Digest": digest})
	if w.Code != http.StatusOK {
		t.Fatalf("send the content = %d %s, want 200", w.Code, w.Body)
	}
	return begun.ID
}

func commitUpload(t *testing.T, h http.Handler, uploads, id string) fileOpView {
	t.Helper()
	w := do(h, "POST", uploads+"/"+id+"/commit", `{"overwrite":true}`, jsonHeader)
	var got struct {
		Op fileOpView `json:"op"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusAccepted {
		t.Fatalf("commit the upload = %d %s, want 202", w.Code, w.Body)
	}
	return got.Op
}

func TestCommitAnswersOnlyWithItsOwnUpload(t *testing.T) {
	a, _, _, _ := seedCollaboratorFixture(t, "Stopped", false)
	editor := a.Files.(*fakeFileEditor)
	h, uploads := a.ExternalHandler(), "/api/v1/servers/survival/files/uploads"

	first := stageUpload(t, h, uploads, "first")
	commitUpload(t, h, uploads, first)
	landed := editor.gotSource
	if err := a.FileStage.Landed(first, landed.Token); err != nil {
		t.Fatal(err)
	}
	editor.ops = []fileedit.OpState{{
		ID: landed.OpID, Op: fileedit.OpUpload, Path: "world/level.dat", State: fileedit.OpSucceeded,
	}}

	second := stageUpload(t, h, uploads, "second")
	commitUpload(t, h, uploads, second)
	if editor.gotSource.URL == landed.URL {
		t.Fatal("the second upload was reported as landed although it was never written")
	}

	calls := editor.calls
	if op := commitUpload(t, h, uploads, first); op.ID != landed.OpID || editor.calls != calls {
		t.Fatalf("the repeated commit answered with operation %q after %d new writes, want %q and none", op.ID, editor.calls-calls, landed.OpID)
	}
}
