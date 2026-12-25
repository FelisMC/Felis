package api

import (
	"errors"
	"net/http"
	"strings"

	"felis.lolicon.best/internal/naming"
)

type setProtectionRequest struct {
	Protected bool `json:"protected"`
}

type setCollaboratorRequest struct {
	Role string `json:"role"`
}

const collaboratorCandidatesShown = 50

type collaboratorsView struct {
	Server         string                  `json:"server"`
	Protected      bool                    `json:"protected"`
	Collaborators  []CollaboratorRecord    `json:"collaborators"`
	Candidates     []CollaboratorCandidate `json:"candidates"`
	MoreCandidates bool                    `json:"more_candidates"`
}

func (a *API) collaboratorTarget(w http.ResponseWriter, r *http.Request) (*ServerRecord, bool) {
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return nil, false
	}
	rec, err := a.Repo.ServerByName(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return nil, false
	}
	p := principalFromContext(r.Context())
	if !canManageCollaborators(principalPlatformRole(p), rec.Protected) {
		writeError(w, r, errForbidden)
		return nil, false
	}
	return rec, true
}

func (a *API) handleSetServerProtection(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body setProtectionRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	withdrawn, err := a.Repo.SetServerProtected(r.Context(), name, body.Protected, p.UserID)
	if errors.Is(err, ErrRemovalStarted) {
		err = errRemovalStarted
	}
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	detail := map[string]any{"protected": body.Protected}
	if withdrawn {
		detail["removal_cancelled"] = true
	}
	a.auditDetail(r, "server.protection", name, detail)
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "protected": body.Protected})
}

func (a *API) handleListCollaborators(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.collaboratorTarget(w, r)
	if !ok {
		return
	}
	list, err := a.Repo.ServerCollaborators(r.Context(), rec.Name)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if list == nil {
		list = []CollaboratorRecord{}
	}
	p := principalFromContext(r.Context())
	for i := range list {
		list[i].Email = collaboratorEmail(p, list[i].Email)
	}
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	candidates, err := a.Repo.CollaboratorCandidates(r.Context(), rec.Name, query, collaboratorCandidatesShown+1)
	if err != nil {
		writeError(w, r, err)
		return
	}
	more := len(candidates) > collaboratorCandidatesShown
	if more {
		candidates = candidates[:collaboratorCandidatesShown]
	}
	for i := range candidates {
		if candidates[i].Email != "" {
			candidates[i].Email = maskEmail(candidates[i].Email)
		}
	}
	if candidates == nil {
		candidates = []CollaboratorCandidate{}
	}
	writeJSON(w, http.StatusOK, collaboratorsView{
		Server:         rec.Name,
		Protected:      rec.Protected,
		Collaborators:  list,
		Candidates:     candidates,
		MoreCandidates: more,
	})
}

func (a *API) handleSetCollaborator(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	if !requireNoAPIKey(w, r, p) {
		return
	}
	rec, ok := a.collaboratorTarget(w, r)
	if !ok {
		return
	}
	userID := r.PathValue("user_id")
	if userID == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "user_id is required"))
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body setCollaboratorRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if !validCollaboratorRole(body.Role) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "role must be operator or manager"))
		return
	}
	target, err := a.Repo.UserDetail(r.Context(), userID)
	if errors.Is(err, ErrNotFound) || (err == nil && (target.Disabled || target.DeletedAt != nil)) {
		writeError(w, r, newError(http.StatusBadRequest, "unknown_user", "collaborator must be an active account"))
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	if isOwnerRole(target.Role) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "platform owner already has full access"))
		return
	}
	saved, err := a.Repo.UpsertServerCollaborator(r.Context(), rec.Name, userID, body.Role, p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if body.Role != CollabRoleManager {
		a.endUploads(rec.Name, func(user string) bool { return user == userID })
	}
	a.auditDetail(r, "server.collaborator.set", rec.Name, map[string]any{"user_id": userID, "role": body.Role})
	saved.Email = collaboratorEmail(p, saved.Email)
	writeJSON(w, http.StatusOK, saved)
}

// collaboratorEmail masks the address for everyone but the platform Owner.
func collaboratorEmail(p *Principal, email string) string {
	if email == "" || p.IsOwner() {
		return email
	}
	return maskEmail(email)
}

func (a *API) handleRemoveCollaborator(w http.ResponseWriter, r *http.Request) {
	if !requireNoAPIKey(w, r, principalFromContext(r.Context())) {
		return
	}
	rec, ok := a.collaboratorTarget(w, r)
	if !ok {
		return
	}
	userID := r.PathValue("user_id")
	if userID == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "user_id is required"))
		return
	}
	if err := a.Repo.DeleteServerCollaborator(r.Context(), rec.Name, userID); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeError(w, r, newError(http.StatusNotFound, "not_found", "collaborator not found"))
			return
		}
		writeError(w, r, err)
		return
	}
	a.endUploads(rec.Name, func(user string) bool { return user == userID })
	a.auditDetail(r, "server.collaborator.remove", rec.Name, map[string]any{"user_id": userID})
	w.WriteHeader(http.StatusNoContent)
}

// endUploads drops the unfinished uploads to server of accounts that lost their access to its files.
func (a *API) endUploads(server string, lost func(user string) bool) {
	if a.FileStage != nil {
		a.FileStage.Revoke(server, lost)
	}
}
