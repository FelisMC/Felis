package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"felis.lolicon.best/internal/config"
)

const authSourcesKey = "auth_sources"

type mojangAuthSource struct {
	Enabled  bool `json:"enabled"`
	Position int  `json:"position"`
}

type authSourceEntry struct {
	config.AuthSourceConfig
	Enabled bool `json:"enabled"`
}

// Retired source tags may return only with their original endpoint because reusing a tag could transfer existing player identities.
type retiredAuthSource struct {
	Tag string `json:"tag"`
	URL string `json:"url"`
}

type authSourcesView struct {
	Mojang   mojangAuthSource    `json:"mojang"`
	Sources  []authSourceEntry   `json:"sources"`
	Retired  []retiredAuthSource `json:"retired"`
	Revision string              `json:"revision"`
	Managed  bool                `json:"managed"`
}

// storedAuthSources also accepts the legacy bare sources array without a mojang object.
type storedAuthSources struct {
	Mojang  *mojangAuthSource   `json:"mojang,omitempty"`
	Sources []authSourceEntry   `json:"sources"`
	Retired []retiredAuthSource `json:"retired"`
}

// AuthSourceSettings reads durable overrides on login; store failures must not revive disabled sources.
type AuthSourceSettings struct {
	Repo                  Repo
	Defaults              []AuthSource
	DefaultMojangDisabled bool
}

func defaultMojangConfig(disabled bool) mojangAuthSource {
	return mojangAuthSource{Enabled: !disabled, Position: 0}
}

func validateMojangAuthSource(m mojangAuthSource, sourceCount int) error {
	if m.Position < 0 || m.Position > sourceCount {
		return fmt.Errorf("mojang position %d is outside 0..%d", m.Position, sourceCount)
	}
	return nil
}

func findIdentitySource(sources []AuthSource) *AuthSource {
	for _, s := range sources {
		if s.Identity {
			copy := s
			return &copy
		}
	}
	return nil
}

func hasIdentitySource(sources []AuthSource) bool {
	return findIdentitySource(sources) != nil
}

func mergeActiveAuthSources(identity *AuthSource, mojang mojangAuthSource, entries []authSourceEntry) []AuthSource {
	out := make([]AuthSource, 0, len(entries)+1)
	for i := 0; i <= len(entries); i++ {
		if i == mojang.Position && mojang.Enabled && identity != nil {
			out = append(out, *identity)
		}
		if i < len(entries) && entries[i].Enabled {
			e := entries[i]
			out = append(out, AuthSource{Tag: e.Tag, Prefix: e.Prefix, URL: e.URL, APIURL: e.APIURL})
		}
	}
	return out
}

func validateAuthSourceEntries(entries []authSourceEntry) error {
	if entries == nil || len(entries) > 32 {
		return fmt.Errorf("provide a sources array with at most 32 entries")
	}
	sources := make([]config.AuthSourceConfig, len(entries))
	for i, entry := range entries {
		sources[i] = entry.AuthSourceConfig
	}
	return config.ValidateAuthSources(sources)
}

func defaultAuthSourceEntries(defaults []AuthSource) []authSourceEntry {
	entries := make([]authSourceEntry, 0, len(defaults))
	for _, source := range defaults {
		if source.Identity {
			continue
		}
		entries = append(entries, authSourceEntry{
			AuthSourceConfig: config.AuthSourceConfig{
				Tag: source.Tag, Prefix: source.Prefix, URL: source.URL, APIURL: source.APIURL,
			},
			Enabled: true,
		})
	}
	return entries
}

func decodeStoredAuthSources(raw []byte) (storedAuthSources, error) {
	var stored storedAuthSources
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] == '[' {
		return stored, json.Unmarshal(raw, &stored.Sources)
	}
	return stored, json.Unmarshal(raw, &stored)
}

func (s *AuthSourceSettings) read(ctx context.Context) (authSourcesView, []byte, error) {
	view := authSourcesView{
		Mojang:  defaultMojangConfig(false),
		Sources: []authSourceEntry{},
		Retired: []retiredAuthSource{},
	}
	raw, err := s.Repo.GetSetting(ctx, authSourcesKey)
	switch {
	case errors.Is(err, ErrNotFound):
		view.Mojang = defaultMojangConfig(s.DefaultMojangDisabled)
		view.Sources = defaultAuthSourceEntries(s.Defaults)
		raw = nil
	case err != nil:
		return view, nil, err
	default:
		stored, err := decodeStoredAuthSources(raw)
		if err != nil {
			return view, nil, fmt.Errorf("auth sources: invalid stored configuration: %w", err)
		}
		if stored.Mojang != nil {
			view.Mojang = *stored.Mojang
		}
		view.Sources, view.Managed = stored.Sources, true
		if stored.Retired != nil {
			view.Retired = stored.Retired
		}
	}
	if err := validateAuthSourceEntries(view.Sources); err != nil {
		return view, nil, err
	}
	if err := validateMojangAuthSource(view.Mojang, len(view.Sources)); err != nil {
		return view, nil, err
	}
	view.Revision = authSourcesRevision(view.Mojang, view.Sources)
	return view, raw, nil
}

func authSourcesRevision(mojang mojangAuthSource, sources []authSourceEntry) string {
	canonical, _ := json.Marshal(struct {
		Mojang  mojangAuthSource  `json:"mojang"`
		Sources []authSourceEntry `json:"sources"`
	}{Mojang: mojang, Sources: sources})
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}

func retireAuthSources(view authSourcesView, next []authSourceEntry) ([]retiredAuthSource, error) {
	byTag := make(map[string]authSourceEntry, len(next))
	for _, source := range next {
		byTag[source.Tag] = source
	}
	retired := make([]retiredAuthSource, 0, len(view.Retired)+len(view.Sources))
	for _, old := range view.Retired {
		source, back := byTag[old.Tag]
		if !back {
			retired = append(retired, old)
			continue
		}
		if source.URL != old.URL {
			return nil, newError(http.StatusConflict, "auth_source_tag_retired",
				"the ID %q belonged to a deleted source at %s; reuse it only with that address, or choose another ID", old.Tag, old.URL)
		}
	}
	for _, existing := range view.Sources {
		if _, kept := byTag[existing.Tag]; !kept {
			retired = append(retired, retiredAuthSource{Tag: existing.Tag, URL: existing.URL})
		}
	}
	return retired, nil
}

func (a *API) currentAuthSources(ctx context.Context) ([]AuthSource, error) {
	if a.AuthSourceSettings == nil {
		return a.AuthSources, nil
	}
	view, _, err := a.AuthSourceSettings.read(ctx)
	if err != nil {
		return nil, err
	}
	return mergeActiveAuthSources(findIdentitySource(a.AuthSourceSettings.Defaults), view.Mojang, view.Sources), nil
}

func (a *API) handleGetAuthSources(w http.ResponseWriter, r *http.Request) {
	if a.AuthSourceSettings == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "auth_sources_unavailable", "authentication source settings are not configured"))
		return
	}
	view, _, err := a.AuthSourceSettings.read(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *API) handleSetAuthSources(w http.ResponseWriter, r *http.Request) {
	if !a.requireReauth(w, r, principalFromContext(r.Context())) {
		return
	}
	if a.AuthSourceSettings == nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "auth_sources_unavailable", "authentication source settings are not configured"))
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body struct {
		Mojang   *mojangAuthSource `json:"mojang"`
		Sources  []authSourceEntry `json:"sources"`
		Revision string            `json:"revision"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if body.Mojang == nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "mojang configuration is required"))
		return
	}
	if err := validateAuthSourceEntries(body.Sources); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "%s", err))
		return
	}
	if err := validateMojangAuthSource(*body.Mojang, len(body.Sources)); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "%s", err))
		return
	}
	view, expected, err := a.AuthSourceSettings.read(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if body.Revision != view.Revision {
		writeError(w, r, newError(http.StatusConflict, "auth_sources_changed", "authentication sources changed; reload before saving"))
		return
	}
	retired, err := retireAuthSources(view, body.Sources)
	if err != nil {
		writeError(w, r, err)
		return
	}
	value, _ := json.Marshal(storedAuthSources{Mojang: body.Mojang, Sources: body.Sources, Retired: retired})
	err = a.AuthSourceSettings.Repo.CompareAndSetSetting(r.Context(), authSourcesKey, expected, value)
	if errors.Is(err, ErrConflict) {
		writeError(w, r, newError(http.StatusConflict, "auth_sources_changed", "authentication sources changed; reload before saving"))
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	view.Mojang, view.Sources, view.Retired, view.Managed = *body.Mojang, body.Sources, retired, true
	view.Revision = authSourcesRevision(view.Mojang, body.Sources)
	a.audit(r, "auth_sources.updated", "")
	writeJSON(w, http.StatusOK, view)
}

// handleTestAuthSource requires fresh proof because testing an unsaved URL can probe the cluster's network.
func (a *API) handleTestAuthSource(w http.ResponseWriter, r *http.Request) {
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	if !a.requireReauth(w, r, principalFromContext(r.Context())) {
		return
	}
	var source authSourceEntry
	if err := decodeJSON(w, r, &source); err != nil {
		writeError(w, r, err)
		return
	}
	if err := validateAuthSourceEntries([]authSourceEntry{source}); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "%s", err))
		return
	}
	probeID, err := newPasskeyID()
	if err != nil {
		writeError(w, r, err)
		return
	}
	// A healthy hasJoined endpoint returns 204 for a fresh random serverId that never joined.
	started := time.Now()
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet,
		source.URL+"?username=FelisProbe&serverId="+url.QueryEscape(probeID), nil)
	if err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := authHTTPClient.Do(req)
	if err != nil {
		writeError(w, r, newError(http.StatusServiceUnavailable, "auth_source_unavailable", "the authentication endpoint could not be reached"))
		return
	}
	drainAndClose(resp.Body)
	writeJSON(w, http.StatusOK, map[string]any{"ok": resp.StatusCode == http.StatusNoContent, "status": resp.StatusCode, "elapsed_ms": time.Since(started).Milliseconds()})
}
