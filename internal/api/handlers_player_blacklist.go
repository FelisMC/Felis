package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

func (a *API) handleCheckBlacklist(w http.ResponseWriter, r *http.Request) {
	mcUUID, err := parseMCUUID(r.PathValue("mc_uuid"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	blacklisted, err := a.Repo.IsUsernameBlacklisted(r.Context(), mcUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"blacklisted": blacklisted})
}

const maxBlacklistReason = 200

func (a *API) handleListPlayerBlacklist(w http.ResponseWriter, r *http.Request) {
	entries, err := a.Repo.ListPlayerBlacklist(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (a *API) handleAddPlayerBlacklist(w http.ResponseWriter, r *http.Request) {
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var req struct {
		Source string `json:"source"`
		Player string `json:"player"`
		Reason string `json:"reason"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || utf8.RuneCountInString(reason) > maxBlacklistReason || strings.ContainsFunc(reason, unicode.IsControl) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_blacklist_reason",
			"reason must be 1 to %d characters without line breaks or control characters", maxBlacklistReason))
		return
	}
	entry, err := a.blacklistIdentity(r.Context(), req.Source, strings.TrimSpace(req.Player))
	if err != nil {
		writeError(w, r, err)
		return
	}
	entry.Reason, entry.BlacklistedAt = reason, a.now().UTC()
	added, err := a.Repo.AddPlayerBlacklist(r.Context(), entry)
	if errors.Is(err, ErrConflict) {
		writeError(w, r, newError(http.StatusConflict, "protected_admin",
			"that game identity is linked to an admin or Owner account"))
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	if added {
		a.auditDetail(r, "player.blacklist.add", "", map[string]any{"mc_uuid": entry.MCUUID, "username": entry.Username, "reason": reason})
	}
	writeJSON(w, http.StatusOK, map[string]bool{"added": added})
}

func (a *API) handleRemovePlayerBlacklist(w http.ResponseWriter, r *http.Request) {
	mcUUID, err := parseMCUUID(r.PathValue("mc_uuid"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.Repo.RemovePlayerBlacklist(r.Context(), mcUUID); err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.auditDetail(r, "player.blacklist.remove", "", map[string]any{"mc_uuid": mcUUID})
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) blacklistIdentity(ctx context.Context, source, player string) (BlacklistEntry, error) {
	sources, err := a.currentAuthSources(ctx)
	if err != nil {
		return BlacklistEntry{}, err
	}
	src, found := findAuthSourceByTag(sources, source)
	if !found {
		return BlacklistEntry{}, errAuthSourceUnknown
	}
	profile, err := resolvePlayer(ctx, src, player)
	if err != nil {
		return BlacklistEntry{}, err
	}
	if profile.Name == "" {
		return BlacklistEntry{MCUUID: profile.MCUUID}, nil
	}
	// The entry bars the UUID, also when the player can get no in-game name.
	name, _ := a.thirdPartyName(ctx, sources, src, profile.MCUUID, profile.Name)
	return BlacklistEntry{MCUUID: profile.MCUUID, Username: name}, nil
}
