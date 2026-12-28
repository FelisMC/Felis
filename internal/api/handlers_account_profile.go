package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

type linkedProfile struct {
	Source      string `json:"source"`
	Name        string `json:"name"`
	ProfileUUID string `json:"profile_uuid"`
	MCUUID      string `json:"mc_uuid"`
	AuthSource  string `json:"auth_source"`
}

func profileAPIBase(src AuthSource) string {
	if src.APIURL != "" {
		return strings.TrimRight(src.APIURL, "/")
	}
	const suffix = "/sessionserver/session/minecraft/hasJoined"
	if strings.HasSuffix(src.URL, suffix) {
		return strings.TrimSuffix(src.URL, suffix)
	}
	return ""
}

func (a *API) handleLinkSources(w http.ResponseWriter, r *http.Request) {
	type sourceView struct {
		Tag             string `json:"tag"`
		LookupAvailable bool   `json:"lookup_available"`
	}
	configured, err := a.currentAuthSources(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	sources := make([]sourceView, 0, len(configured))
	for _, src := range configured {
		sources = append(sources, sourceView{src.Tag, src.Identity || profileAPIBase(src) != ""})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": sources})
}

func (a *API) handleLookupProfile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	profile, err := a.lookupProfile(r.Context(), q.Get("source"), q.Get("profile"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, profile)
}

// handleLinkProfile assigns staff roles, not ownership proof; source mapping and target identity are determined server-side.
func (a *API) handleLinkProfile(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req struct {
		Source      string `json:"source"`
		ProfileUUID string `json:"profile_uuid"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	if _, err := uuid.Parse(req.ProfileUUID); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "profile_uuid must be a role UUID"))
		return
	}
	profile, err := a.lookupProfile(r.Context(), req.Source, req.ProfileUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	err = a.Repo.LinkStaffAccount(r.Context(), p.UserID, profile.MCUUID, profile.AuthSource)
	switch {
	case errors.Is(err, ErrConflict):
		writeError(w, r, newError(http.StatusConflict, "already_linked", "that Minecraft role is linked to another user"))
		return
	case errors.Is(err, ErrNotFound):
		writeError(w, r, errForbidden)
		return
	case err != nil:
		writeError(w, r, err)
		return
	}
	a.savePlayerName(r.Context(), profile.MCUUID)
	a.auditDetail(r, "account.link_profile", "", map[string]any{"mc_uuid": profile.MCUUID, "auth_source": profile.AuthSource})
	writeJSON(w, http.StatusOK, map[string]any{"linked": true, "mc_uuid": profile.MCUUID, "auth_source": profile.AuthSource})
}

func findAuthSourceByTag(sources []AuthSource, tag string) (AuthSource, bool) {
	for _, candidate := range sources {
		if candidate.Tag == tag {
			return candidate, true
		}
	}
	return AuthSource{}, false
}

func buildProfileLookupRequest(ctx context.Context, src AuthSource, input string, id uuid.UUID, isUUID bool) (*http.Request, error) {
	var (
		method string
		target string
		body   io.Reader
	)
	if src.Identity {
		method = http.MethodGet
		if isUUID {
			target = strings.TrimSuffix(src.URL, "/hasJoined") + "/profile/" + strings.ReplaceAll(id.String(), "-", "")
		} else {
			target = mojangProfileAPI + url.PathEscape(input)
		}
	} else {
		base := profileAPIBase(src)
		if base == "" {
			return nil, newError(http.StatusBadRequest, "auth_source_lookup_unsupported", "this source needs api_url for role lookup; game-code linking is still available")
		}
		if isUUID {
			method, target = http.MethodGet, base+"/sessionserver/session/minecraft/profile/"+strings.ReplaceAll(id.String(), "-", "")
		} else {
			method, target = http.MethodPost, base+"/api/profiles/minecraft"
			encoded, err := json.Marshal([]string{input})
			if err != nil {
				return nil, err
			}
			body = bytes.NewReader(encoded)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func decodeProfileLookupResponse(method, input string, body io.Reader) (sessionProfile, error) {
	decoder := json.NewDecoder(io.LimitReader(body, 1<<16))
	if method != http.MethodPost {
		var profile sessionProfile
		if err := decoder.Decode(&profile); err != nil {
			return sessionProfile{}, newError(http.StatusBadGateway, "auth_source_unavailable", "invalid profile response")
		}
		return profile, nil
	}
	var profiles []sessionProfile
	if err := decoder.Decode(&profiles); err != nil {
		return sessionProfile{}, newError(http.StatusBadGateway, "auth_source_unavailable", "invalid profile response")
	}
	for _, candidate := range profiles {
		if strings.EqualFold(candidate.Name, input) {
			return candidate, nil
		}
	}
	return sessionProfile{}, newError(http.StatusNotFound, "minecraft_profile_not_found", "no role matched in the selected source")
}

var errAuthSourceUnknown = newError(http.StatusBadRequest, "auth_source_unknown", "select a configured authentication source")

func (a *API) lookupProfile(ctx context.Context, source, input string) (*linkedProfile, error) {
	sources, err := a.currentAuthSources(ctx)
	if err != nil {
		return nil, err
	}
	src, found := findAuthSourceByTag(sources, source)
	if !found {
		return nil, errAuthSourceUnknown
	}
	return lookupSourceProfile(ctx, src, strings.TrimSpace(input))
}

// lookupSourceProfile returns the same canonical UUID the proxy receives when this profile joins.
func lookupSourceProfile(ctx context.Context, src AuthSource, input string) (*linkedProfile, error) {
	id, idErr := uuid.Parse(input)
	isUUID := idErr == nil
	if !isUUID && !mcUsernameRe.MatchString(input) {
		return nil, newError(http.StatusBadRequest, "bad_request", "provide a Minecraft role name or UUID")
	}
	req, err := buildProfileLookupRequest(ctx, src, input, id, isUUID)
	if err != nil {
		return nil, err
	}
	resp, err := authHTTPClient.Do(req)
	if err != nil {
		return nil, newError(http.StatusServiceUnavailable, "auth_source_unavailable", "the selected authentication source is unavailable")
	}
	defer drainAndClose(resp.Body)
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusNotFound {
		return nil, newError(http.StatusNotFound, "minecraft_profile_not_found", "no role matched in the selected source")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, newError(http.StatusServiceUnavailable, "auth_source_unavailable", "the selected authentication source returned HTTP %d", resp.StatusCode)
	}
	profile, err := decodeProfileLookupResponse(req.Method, input, resp.Body)
	if err != nil {
		return nil, err
	}
	profileID, err := uuid.Parse(profile.ID)
	if err != nil || !mcUsernameRe.MatchString(profile.Name) ||
		(isUUID && profileID != id) || (!isUUID && !strings.EqualFold(profile.Name, input)) {
		return nil, newError(http.StatusBadGateway, "auth_source_unavailable", "the source returned a mismatched or invalid role")
	}
	canonical, err := canonicalProfileUUID(src, profile.ID)
	if err != nil {
		return nil, err
	}
	return &linkedProfile{
		Source: src.Tag, Name: profile.Name, ProfileUUID: profile.ID, MCUUID: canonical.String(), AuthSource: linkAuthSource(src),
	}, nil
}

func linkAuthSource(src AuthSource) string {
	if src.Identity {
		return authSourceMojang
	}
	return authSourceThirdParty
}

// resolvePlayer accepts a role UUID without its name when the source cannot answer a lookup.
func resolvePlayer(ctx context.Context, src AuthSource, player string) (*linkedProfile, error) {
	profile, err := lookupSourceProfile(ctx, src, player)
	if err == nil {
		return profile, nil
	}
	id, notUUID := uuid.Parse(player)
	var refused *apiError
	if notUUID != nil || !errors.As(err, &refused) || refused.code == "minecraft_profile_not_found" {
		return nil, err
	}
	nativeID := strings.ReplaceAll(id.String(), "-", "")
	canonical, err := canonicalProfileUUID(src, nativeID)
	if err != nil {
		return nil, err
	}
	return &linkedProfile{Source: src.Tag, ProfileUUID: nativeID, MCUUID: canonical.String(), AuthSource: linkAuthSource(src)}, nil
}
