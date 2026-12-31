package api

import (
	"context"
	"net/http"

	"felis.lolicon.best/internal/naming"
)

type ServerAction int

const (
	ActionViewStatus ServerAction = iota
	ActionOperate
	ActionManage
	ActionAdminDestructive
)

const (
	CollabRoleOperator = "operator"
	CollabRoleManager  = "manager"
)

const (
	AccessRoleOwner    = "owner"
	AccessRoleAdmin    = "admin"
	AccessRoleManager  = "manager"
	AccessRoleOperator = "operator"
	AccessRoleReadonly = "readonly"
	AccessRoleNone     = ""
)

type serverAccessInput struct {
	UserID       string
	PlatformRole string
	ServerOwner  string
	Protected    bool
	CollabRole   string
	System       bool
	Action       ServerAction
}

func validCollaboratorRole(role string) bool {
	return role == CollabRoleOperator || role == CollabRoleManager
}

func effectiveAccessRole(in serverAccessInput) string {
	ownServer := in.ServerOwner != "" && in.ServerOwner == in.UserID
	switch PlatformRole(in.PlatformRole) {
	case RoleOwner:
		return AccessRoleOwner
	case RoleAdmin:
		if !in.Protected || in.System {
			return AccessRoleAdmin
		}
		if ownServer {
			return AccessRoleOwner
		}
		if validCollaboratorRole(in.CollabRole) {
			return in.CollabRole
		}
		return AccessRoleReadonly
	default:
		if in.System {
			return AccessRoleNone
		}
		if ownServer {
			return AccessRoleOwner
		}
		if validCollaboratorRole(in.CollabRole) {
			return in.CollabRole
		}
		return AccessRoleNone
	}
}

func serverAccessAllowed(in serverAccessInput) bool {
	role := effectiveAccessRole(in)
	switch in.Action {
	case ActionViewStatus:
		return role != AccessRoleNone
	case ActionOperate:
		return role == AccessRoleOwner || role == AccessRoleAdmin || role == AccessRoleManager || role == AccessRoleOperator
	case ActionManage:
		return role == AccessRoleOwner || role == AccessRoleAdmin || role == AccessRoleManager
	case ActionAdminDestructive:
		switch PlatformRole(in.PlatformRole) {
		case RoleOwner:
			return true
		case RoleAdmin:
			return !in.Protected || in.System
		default:
			return false
		}
	default:
		return false
	}
}

func canManageCollaborators(platformRole string, protected bool) bool {
	switch PlatformRole(platformRole) {
	case RoleOwner:
		return true
	case RoleAdmin:
		return !protected
	default:
		return false
	}
}

// canDeleteServer includes the owner of a program, which is never given up to somebody else.
func canDeleteServer(p *Principal, rec *ServerRecord) bool {
	ownProgram := rec.Program && rec.OwnerID != "" && rec.OwnerID == p.UserID
	return p.IsOwner() || ((p.IsAdmin() || ownProgram) && !rec.Protected)
}

func canReleaseServer(p *Principal, rec *ServerRecord) bool {
	ownServer := rec.OwnerID != "" && rec.OwnerID == p.UserID
	return canDeleteServer(p, rec) || (ownServer && !rec.Protected)
}

func principalPlatformRole(p *Principal) string {
	if p.IsOwner() {
		return string(RoleOwner)
	}
	if p.IsAdmin() {
		return string(RoleAdmin)
	}
	return string(RoleUser)
}

func (a *API) serverAccess(ctx context.Context, p *Principal, name string, rec *ServerRecord) (serverAccessInput, error) {
	in := serverAccessInput{UserID: p.UserID, PlatformRole: principalPlatformRole(p), System: naming.IsSystemServer(name)}
	if rec != nil {
		in.ServerOwner, in.Protected = rec.OwnerID, rec.Protected
	}
	if in.System || p.IsOwner() || p.UserID == "" {
		return in, nil
	}
	var err error
	in.CollabRole, err = a.Repo.UserCollaboratorRole(ctx, name, p.UserID)
	return in, err
}

func (a *API) checkServerAccess(ctx context.Context, p *Principal, name string, rec *ServerRecord, action ServerAction) (bool, string, error) {
	if p == nil {
		return false, "", nil
	}
	in, err := a.serverAccess(ctx, p, name, rec)
	if err != nil {
		return false, "", err
	}
	in.Action = action
	return serverAccessAllowed(in), in.CollabRole, nil
}

func (a *API) authorizeServer(w http.ResponseWriter, r *http.Request, action ServerAction) (*ServerRecord, string, bool) {
	return a.authorizeServerName(w, r, r.PathValue("name"), action)
}

func (a *API) authorizeServerName(w http.ResponseWriter, r *http.Request, name string, action ServerAction) (*ServerRecord, string, bool) {
	if err := validateManagedServerName(r, name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return nil, "", false
	}
	rec, err := a.managedServerRecord(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return nil, "", false
	}
	p := principalFromContext(r.Context())
	allowed, collabRole, err := a.checkServerAccess(r.Context(), p, name, rec, action)
	if err != nil {
		writeError(w, r, err)
		return nil, "", false
	}
	if !allowed {
		writeError(w, r, errForbidden)
		return nil, "", false
	}
	return rec, collabRole, true
}
