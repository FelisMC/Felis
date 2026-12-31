package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"felis.lolicon.best/internal/nodecontrol"
)

// KeyScope is how much of its owner's access an API key carries.
type KeyScope string

const (
	KeyRead    KeyScope = "read"
	KeyOperate KeyScope = "operate"
	KeyFull    KeyScope = "full"
)

var keyScopes = []KeyScope{KeyRead, KeyOperate, KeyFull}

func (s KeyScope) valid() bool { return slices.Contains(keyScopes, s) }

// covers is false for any scope outside keyScopes, on either side.
func (s KeyScope) covers(need KeyScope) bool {
	return need.valid() && slices.Index(keyScopes, s) >= slices.Index(keyScopes, need)
}

// A route in none of the four sets below takes no API key at all.
var readKeyRoutes = routeSet(
	"GET /api/v1/auth/setup/status",
	"GET /api/v1/me", "GET /api/v1/me/servers", "GET /api/v1/me/server-quota",
	"GET /api/v1/programs", "GET /api/v1/programs/{name}/frp",
	"GET /api/v1/me/submissions", "GET /api/v1/me/submissions/limits", "GET /api/v1/me/submissions/{id}/context/upload",
	"GET /api/v1/players/{mc_uuid}/avatar",
	"GET /api/v1/software", "GET /api/v1/software/{type}/versions", "GET /api/v1/software/{type}/versions/{version}",
	"GET /api/v1/servers/{name}/status", "GET /api/v1/servers/{name}/usage", "GET /api/v1/servers/{name}/jobs",
	"GET /api/v1/servers/{name}/startup-settings", "GET /api/v1/servers/{name}/extensions",
	"GET /api/v1/servers/{name}/config/paper-global",
	"GET /api/v1/servers/{name}/console", "GET /api/v1/servers/{name}/console/recent", "GET /api/v1/servers/{name}/console/history",
	"GET /api/v1/servers/{name}/access/whitelist", "GET /api/v1/servers/{name}/access/sources",
	"GET /api/v1/servers/{name}/access/players", "GET /api/v1/servers/{name}/access/ban",
	"GET /api/v1/servers/{name}/access/luckperms/{player}", "GET /api/v1/servers/{name}/allowlist",
	"GET /api/v1/servers/{name}/collaborators", "GET /api/v1/servers/{name}/assignment",
	"GET /api/v1/servers/{name}/files", "GET /api/v1/servers/{name}/files/search", "GET /api/v1/servers/{name}/file",
	"GET /api/v1/servers/{name}/files/ops", "GET /api/v1/servers/{name}/files/uploads/{id}", "POST /api/v1/servers/{name}/files/download",
	"GET /api/v1/servers/{name}/schedules",
	"GET /api/v1/servers/{name}/migrations", "GET /api/v1/servers/{name}/migrations/{id}",
	"GET /api/v1/backups", "GET /api/v1/exports/{ticket}", "GET /api/v1/exports/{ticket}/download",
	"POST /api/v1/account/link/start", "GET /api/v1/account/link/sources", "GET /api/v1/account/link/profile",
	"GET /api/v1/account/approvals", "GET /api/v1/account/approvals/{id}",
	"GET /api/v1/fleet", "GET /api/v1/fleet/usage", "GET /api/v1/nodes", "GET /api/v1/nodes/{node}/failover",
	"GET /api/v1/images", "GET /api/v1/images/build", "GET /api/v1/images/build/{id}", "GET /api/v1/images/build/{id}/logs",
	"GET /api/v1/images/build/{id}/scan", "GET /api/v1/images/build/{id}/scan/report", "GET /api/v1/images/build/{id}/sbom",
	"GET /api/v1/submissions", "GET /api/v1/submissions/{id}/context",
	"GET /api/v1/settings/node-control", "GET /api/v1/settings/node-control/tasks/{id}",
	"GET /api/v1/settings/features", "GET /api/v1/settings/entry-policy", "GET /api/v1/settings/wake-policy",
	"GET /api/v1/settings/api-tokens", "GET /api/v1/settings/default-language", "GET /api/v1/settings/branding",
	"GET /api/v1/settings/auth-sources", "GET /api/v1/settings/player-blacklist", "GET /api/v1/settings/smtp",
	"GET /api/v1/settings/archive-policy", "GET /api/v1/settings/heartbeat", "GET /api/v1/settings/failover", "GET /api/v1/settings/self-service",
	"GET /api/v1/updates/window", "GET /api/v1/updates/report",
	"GET /api/v1/platform/host", "GET /api/v1/platform/audit", "GET /api/v1/platform/db-backup",
	"GET /api/v1/users", "GET /api/v1/users/{id}", "GET /api/v1/users/{id}/quotas",
	"POST "+mcpPath,
)

var operateKeyRoutes = routeSet(
	"POST /api/v1/servers/{name}/wake", "POST /api/v1/servers/{name}/stop", "DELETE /api/v1/servers/{name}/stop",
	"POST /api/v1/servers/{name}/kill", "POST /api/v1/servers/{name}/restart", "DELETE /api/v1/servers/{name}/restart",
	"POST /api/v1/servers/{name}/command",
	"POST /api/v1/servers/{name}/access/whitelist", "PUT /api/v1/servers/{name}/access/whitelist",
	"POST /api/v1/servers/{name}/access/kick", "POST /api/v1/servers/{name}/access/ban",
	"POST /api/v1/servers/{name}/access/permission", "POST /api/v1/servers/{name}/access/group",
	"PUT /api/v1/servers/{name}/allowlist/{uuid}", "PUT /api/v1/servers/{name}/tags",
	"PATCH /api/v1/servers/{name}/config/paper-global",
	"POST /api/v1/servers/{name}/backup", "POST /api/v1/servers/{name}/backups/{id}/export", "POST /api/v1/backups/{id}/export",
	"POST /api/v1/servers/{name}/world/export", "DELETE /api/v1/servers/{name}/exports",
	"PUT /api/v1/servers/{name}/file", "DELETE /api/v1/servers/{name}/file",
	"POST /api/v1/servers/{name}/files/transfer", "POST /api/v1/servers/{name}/files/zip", "POST /api/v1/servers/{name}/files/unzip",
	"POST /api/v1/servers/{name}/files/from-url", "POST /api/v1/servers/{name}/files/mkdir", "POST /api/v1/servers/{name}/files/rename",
	"PUT /api/v1/servers/{name}/files/upload", "POST /api/v1/servers/{name}/files/uploads",
	"PUT /api/v1/servers/{name}/files/uploads/{id}", "DELETE /api/v1/servers/{name}/files/uploads/{id}",
	"POST /api/v1/servers/{name}/files/uploads/{id}/commit", "DELETE /api/v1/servers/{name}/files/ops/{id}",
	"POST /api/v1/servers/{name}/schedules", "PUT /api/v1/servers/{name}/schedules/{id}",
	"DELETE /api/v1/servers/{name}/schedules/{id}", "POST /api/v1/servers/{name}/schedules/{id}/run",
)

var fullKeyRoutes = routeSet(
	"POST /api/v1/me/servers", "PATCH /api/v1/me/servers/{name}", "POST /api/v1/servers", "PATCH /api/v1/servers/{name}",
	"POST /api/v1/programs", "PATCH /api/v1/programs/{name}", "PUT /api/v1/programs/{name}/frp",
	"POST /api/v1/servers/{name}/emergency-stop", "POST /api/v1/servers/{name}/claim", "PUT /api/v1/servers/{name}/protection",
	"DELETE /api/v1/servers/{name}/collaborators/{user_id}",
	"PUT /api/v1/servers/{name}/retirement", "DELETE /api/v1/servers/{name}/retirement",
	"POST /api/v1/servers/{name}/restore-backup", "DELETE /api/v1/backups/{id}",
	"POST /api/v1/servers/{name}/migrations", "POST /api/v1/servers/{name}/migrations/{id}/retry", "POST /api/v1/servers/{name}/migrations/{id}/abort",
	"POST /api/v1/nodes/{node}/failover",
	"POST /api/v1/me/submissions", "POST /api/v1/me/submissions/{id}/context", "PUT /api/v1/me/submissions/{id}/context/upload",
	"POST /api/v1/me/submissions/{id}/context/upload/complete", "DELETE /api/v1/me/submissions/{id}",
	"POST /api/v1/submissions/{id}/approve", "POST /api/v1/submissions/{id}/reject", "DELETE /api/v1/submissions/{id}",
	"POST /api/v1/images/build", "POST /api/v1/images/build/{id}/cancel", "POST /api/v1/images", "DELETE /api/v1/images",
	"PUT /api/v1/settings/failover", "PUT /api/v1/settings/self-service", "PUT /api/v1/settings/features",
	"PUT /api/v1/settings/entry-policy", "PUT /api/v1/settings/wake-policy", "PUT /api/v1/settings/default-language",
	"PUT /api/v1/settings/branding", "PUT /api/v1/settings/branding/logo", "DELETE /api/v1/settings/branding/logo",
	"PUT /api/v1/settings/branding/background", "DELETE /api/v1/settings/branding/background",
	"PUT /api/v1/settings/heartbeat", "DELETE /api/v1/settings/heartbeat",
	"POST /api/v1/settings/player-blacklist", "DELETE /api/v1/settings/player-blacklist/{mc_uuid}",
	"PUT /api/v1/updates/window", "POST /api/v1/platform/host/quiet", "POST /api/v1/platform/host/ignore",
	"GET /api/v1/platform/audit-export",
	"POST /api/v1/settings/node-control/tasks", "POST /api/v1/settings/node-control/tasks/{id}/retry",
	"GET /api/v1/settings/node-control/tasks/{id}/artifact",
	"PUT /api/v1/users/{id}/quotas", "DELETE /api/v1/users/{id}/quotas", "DELETE /api/v1/users/{id}", "POST /api/v1/users/{id}/disable",
	"GET /api/v1/users/{id}/sessions", "DELETE /api/v1/users/{id}/sessions", "DELETE /api/v1/users/{id}/sessions/{hash}",
	"DELETE /api/v1/users/{id}/links/{mc_uuid}",
	"GET /api/v1/account/sessions", "GET /api/v1/account/passkey/credentials", "GET /api/v1/account/totp",
	"GET /api/v1/account/password", "GET /api/v1/account/links", "GET /api/v1/account/migrate",
)

// approvedKeyRoutes hand out lasting access or change how people reach and sign in to the platform.
var approvedKeyRoutes = routeSet(
	"POST /api/v1/servers/{name}/assignment", "PUT /api/v1/servers/{name}/collaborators/{user_id}",
	"POST /api/v1/platform/offsite/key",
	"PUT /api/v1/settings/auth-sources", "POST /api/v1/settings/auth-sources/test",
	"PUT /api/v1/settings/smtp", "DELETE /api/v1/settings/smtp", "POST /api/v1/settings/smtp/test",
	"PUT /api/v1/settings/archive-policy", "DELETE /api/v1/settings/archive-policy",
	"POST /api/v1/users", "PATCH /api/v1/users/{id}", "POST /api/v1/users/{id}/setup-link", "POST /api/v1/users/{id}/links",
	"DELETE /api/v1/users/{id}/passkeys", "DELETE /api/v1/users/{id}/totp",
)

const retryNodeTaskRoute = "POST /api/v1/settings/node-control/tasks/{id}/retry"

// partlyApprovedKeyRoutes need approval only for the requests that the function returns true for.
var partlyApprovedKeyRoutes = map[string]func(a *API, r *http.Request, body []byte) (bool, error){
	"POST /api/v1/users/{id}/disable":          enablesUser,
	"POST /api/v1/settings/node-control/tasks": startsApprovedTask,
	retryNodeTaskRoute:                         retriesApprovedTask,
}

func enablesUser(_ *API, _ *http.Request, body []byte) (bool, error) {
	var req disableUserRequest
	if err := decodeJSONBytes(body, &req); err != nil {
		return false, err
	}
	return req.Disabled != nil && !*req.Disabled, nil
}

func startsApprovedTask(_ *API, _ *http.Request, body []byte) (bool, error) {
	var req nodecontrol.Request
	if err := decodeJSONBytes(body, &req); err != nil {
		return false, err
	}
	if slices.Contains(directHostActions, req.Action) {
		return false, nil
	}
	if err := req.Validate(); err != nil {
		return false, newError(http.StatusBadRequest, "bad_request", "%v", err)
	}
	return true, nil
}

func retriesApprovedTask(a *API, r *http.Request, _ []byte) (bool, error) {
	if a.NodeControl == nil {
		return false, nodeControlError(r, errors.New("node-control not configured"))
	}
	task, err := a.NodeControl.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		return false, nodeControlError(r, err)
	}
	return !slices.Contains(directHostActions, task.Request.Action), nil
}

// directHostActions keep the platform's nodes, addresses, storage and database as they are.
var directHostActions = []nodecontrol.Action{
	nodecontrol.ActionFence, nodecontrol.ActionUnfence,
	nodecontrol.ActionDBBackup, nodecontrol.ActionDBVerify, nodecontrol.ActionDBDelete,
	nodecontrol.ActionOffsiteSync, nodecontrol.ActionOffsiteList, nodecontrol.ActionOffsiteCheckKey, nodecontrol.ActionBackupNow,
	nodecontrol.ActionRotateToken, nodecontrol.ActionDomainCheck, nodecontrol.ActionConverge, nodecontrol.ActionUpdate,
	nodecontrol.ActionDoctor, nodecontrol.ActionSupportBundle, nodecontrol.ActionHostSettings,
}

// keyScopeFor is the scope an API key needs for a route, keyed "METHOD pattern"; false means that no key may use it.
func keyScopeFor(route string) (KeyScope, bool) {
	switch {
	case readKeyRoutes[route]:
		return KeyRead, true
	case operateKeyRoutes[route]:
		return KeyOperate, true
	case fullKeyRoutes[route], approvedKeyRoutes[route]:
		return KeyFull, true
	default:
		return "", false
	}
}

var errKeyNotAccepted = newError(http.StatusForbidden, "session_required",
	"this needs a signed-in session in the panel; an API key cannot do it")

// keyGate limits a request made with an API key to what the key covers and holds back the ones its owner has to approve.
func (a *API) keyGate(rt apiRoute, next http.HandlerFunc) http.HandlerFunc {
	route := rt.Method + " " + rt.Pattern
	need, accepted := keyScopeFor(route)
	partly := partlyApprovedKeyRoutes[route]
	return func(w http.ResponseWriter, r *http.Request) {
		p := principalFromContext(r.Context())
		switch {
		case p.APIKey == "":
			next(w, r)
			return
		case !accepted:
			writeError(w, r, errKeyNotAccepted)
			return
		case !p.KeyScope.covers(need):
			writeError(w, r, newError(http.StatusForbidden, "key_scope",
				"this needs a key with %q access; the key in use has %q", need, p.KeyScope))
			return
		case !approvedKeyRoutes[route] && partly == nil:
			next(w, r)
			return
		}
		body, err := approvalBody(w, r)
		if err != nil {
			writeError(w, r, err)
			return
		}
		held := approvedKeyRoutes[route]
		if partly != nil {
			if held, err = partly(a, r, body); err != nil {
				writeError(w, r, err)
				return
			}
		}
		if held {
			a.requestApproval(w, r, rt, body)
			return
		}
		next(w, withBody(r, body))
	}
}

func decodeJSONBytes(body []byte, v any) error {
	if len(body) == 0 {
		return newError(http.StatusBadRequest, "bad_request", "the request needs a JSON body")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return newError(http.StatusBadRequest, "bad_request", "invalid request body: %v", err)
	}
	return nil
}
