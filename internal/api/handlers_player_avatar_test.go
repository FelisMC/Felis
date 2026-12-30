package api

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestSkinAtAPrivateAddressIsReadOnlyFromAnEnteredSource(t *testing.T) {
	var skin bytes.Buffer
	if err := png.Encode(&skin, image.NewNRGBA(image.Rect(0, 0, 64, 64))); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		_, _ = w.Write(skin.Bytes())
	}))
	defer site.Close()
	const player = "11111111-1111-4111-8111-111111111111"
	cases := []struct {
		name      string
		sources   []AuthSource
		status    int
		wantReads int32
	}{
		{"unknown host", nil, http.StatusServiceUnavailable, 0},
		{"host of a source", []AuthSource{{Tag: "skins", URL: site.URL + "/session"}}, http.StatusOK, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reads.Store(0)
			repo := newFakeRepo()
			repo.skins[player] = site.URL + "/skin.png"
			api := newTestAPI(repo, newFakeCluster())
			api.AuthSources = c.sources
			api.External = staticExternal{p: &Principal{UserID: "u1", Role: "user"}}
			w := do(api.ExternalHandler(), "GET", "/api/v1/players/"+player+"/avatar", "", nil)
			if w.Code != c.status || reads.Load() != c.wantReads {
				t.Fatalf("avatar = %d %s after %d reads; want %d after %d", w.Code, w.Body, reads.Load(), c.status, c.wantReads)
			}
		})
	}
}
