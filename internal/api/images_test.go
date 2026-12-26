package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"felis.lolicon.best/internal/build"
	"felis.lolicon.best/internal/imagepin"
)

type whitelistStore struct {
	build.Store
	images []build.Image
}

func (s whitelistStore) ListImages(context.Context) ([]build.Image, error) { return s.images, nil }

func TestAWhitelistedTagDoesNotAdmitAnotherDigest(t *testing.T) {
	current, withdrawn := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		digest := path.Base(r.URL.Path)
		if digest == "v2" {
			digest = current
		}
		w.Header().Set("Docker-Content-Digest", digest)
	}))
	defer registry.Close()
	host := registry.Listener.Addr().String()
	tag := host + "/game:v2"
	exact := host + "/pack:v1@" + withdrawn

	a := newTestAPI(newFakeRepo(), newFakeCluster())
	a.Images = imagepin.Resolver{Registry: host}
	a.Builder = &build.Builder{Store: whitelistStore{images: []build.Image{
		{ImageRef: tag, Enabled: true}, {ImageRef: exact, Enabled: true},
	}}}

	for _, ref := range []string{tag + "@" + current, exact} {
		if got, err := a.admitImage(t.Context(), ref); err != nil || got != ref {
			t.Errorf("admit %s = (%q, %v)", ref, got, err)
		}
	}
	_, err := a.admitImage(t.Context(), tag+"@"+withdrawn)
	var refusal *apiError
	if !errors.As(err, &refusal) || refusal.code != "image_not_whitelisted" {
		t.Errorf("a digest the whitelisted tag does not name was not refused: %v", err)
	}
}
