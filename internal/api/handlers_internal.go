package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/naming"
)

func handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleConsoleURLs gives a proxy the console addresses with the port players must use; an empty value means no host is known.
func (a *API) handleConsoleURLs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"panel_url": a.panelURL(), "admin_url": a.adminURL()})
}

// readyDBTimeout leaves the answer time to arrive within the kubelet probe's one second.
const readyDBTimeout = 500 * time.Millisecond

// handleReadyz stays ready through a database outage in a cluster.
func (a *API) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if a.Cluster != nil && !dependencyReady(r.Context(), "k8s_api", a.Cluster.Ping) {
		writeError(w, r, newError(http.StatusServiceUnavailable, "not_ready", "%s is unavailable", "k8s_api"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readyDBTimeout)
	defer cancel()
	dbReady := dependencyReady(ctx, "db", a.Repo.Ping)
	if a.Cluster == nil && !dbReady {
		writeError(w, r, newError(http.StatusServiceUnavailable, "not_ready", "%s is unavailable", "db"))
		return
	}
	body := map[string]string{"status": "ready"}
	if !dbReady {
		body["db"] = "unavailable"
	}
	writeJSON(w, http.StatusOK, body)
}

// dependencyReady logs the failure, whose text may name the database or host and must stay out of the response.
func dependencyReady(ctx context.Context, name string, ping func(context.Context) error) bool {
	err := ping(ctx)
	if err != nil {
		log.Printf("api: readyz: %s: %v (request_id=%s)", name, err, requestIDFromContext(ctx))
	}
	return err == nil
}

func (a *API) handleListServers(w http.ResponseWriter, r *http.Request) {
	servers, err := a.Cluster.ListServers(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if servers == nil {
		servers = []ServerInfo{} // encode an empty fleet as []
	}
	// Routing must keep working without Postgres; only the MOTD wording loses this field.
	if owners, err := a.Repo.ServerOwners(r.Context()); err != nil {
		log.Printf("api: server list for the proxy: read retirement: %v", err)
	} else {
		for i := range servers {
			servers[i].Retiring = owners[servers[i].Name].Retire
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

// handleReady is advisory; the RCON probe remains authoritative.
func (a *API) handleReady(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}
	a.auditEntry(r, AuditEntry{
		Actor: "backend", Source: internalSource(r), Action: "ready", ServerName: name,
	})
	w.WriteHeader(http.StatusNoContent)
}

type joinEventRequest struct {
	MCUUID string `json:"mc_uuid"`
}

func (a *API) handleJoinEvent(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}
	var req joinEventRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	mcUUID, err := parseMCUUID(req.MCUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	login, _ := a.lastRecentJoin(mcUUID)
	if err := a.Repo.RecordJoin(r.Context(), name, mcUUID, login.playerName); err != nil {
		writeLookupError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type internalWakeRequest struct {
	MCUUID string `json:"mc_uuid"`
}

func (a *API) checkInternalWakeGate(w http.ResponseWriter, r *http.Request, name string, info *ServerInfo, rec *ServerRecord) bool {
	if rec.leaving() {
		refusal := errServerRetiring
		if rec.Retire == nil {
			refusal = errWorldReclaiming
		}
		writeError(w, r, refusal)
		return false
	}
	// Exhausted restarts require human intervention; joins must not reset the restart budget or enqueue players.
	if info.StartGaveUp && info.DesiredState == string(v1alpha1.DesiredRunning) {
		writeError(w, r, newError(http.StatusConflict, "start_failed",
			"the server failed to start and its automatic retries are spent; its owner can retry from the panel"))
		return false
	}
	if info.CrashStopped {
		writeError(w, r, errCrashStopped)
		return false
	}
	// A join must not call off an announced stop; the proxy asks again and starts the server once it is down.
	if info.StopsInSeconds > 0 {
		writeError(w, r, newError(http.StatusTooManyRequests, "stopping", "the server is about to stop, retry shortly"))
		return false
	}
	policy, _, err := a.readWakePolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if !a.limiter().allowed(name, policy.cooldown(a.WakeCooldown)) {
		writeError(w, r, newError(http.StatusTooManyRequests, "cooldown", "wake is cooling down, retry shortly"))
		return false
	}
	// Capacity refusal is 503, distinct from cooldown's 429; Velocity must not enqueue players when no startup is pending.
	return a.requireRunningCap(w, r, info, policy.MaxRunningServers)
}

// handleInternalWake shares the external wake cooldown; 429 means the server is down and Velocity has to ask again.
func (a *API) handleInternalWake(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}
	var req internalWakeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	mcUUID, err := parseMCUUID(req.MCUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}

	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	// Joining a server that is already running or on its way up needs no wake policy check or cooldown.
	if startingOrRunning(info) {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"name": name, "desiredState": info.DesiredState,
			"phase": info.Phase, "ready": info.Ready,
		})
		return
	}
	rec, err := a.Repo.ServerByName(r.Context(), name)
	if err != nil && !errors.Is(err, ErrNotFound) {
		writeError(w, r, err)
		return
	}
	standing, err := a.authorizeWakeByUUID(r.Context(), mcUUID, info, rec)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !a.checkInternalWakeGate(w, r, name, info, rec) {
		return
	}

	if err := a.Cluster.SetDesiredState(r.Context(), name, v1alpha1.DesiredRunning); err != nil {
		writeLookupError(w, r, joinRefusal(err))
		return
	}
	// Consume the cooldown only after a successful wake so capacity refusals and write failures do not throttle retries.
	a.limiter().record(name)
	a.auditEntry(r, AuditEntry{
		Actor: "mc:" + mcUUID, ActorUserID: standing.userID, Source: internalSource(r), Action: "wake", ServerName: name,
	})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"name": name, "desiredState": "Running",
		"phase": info.Phase, "ready": info.Ready,
	})
}

// joinRefusal has the player wait for work that ends by itself; during a restore or a move the server stays down on purpose.
func joinRefusal(err error) error {
	var busy *MaintenanceBusyError
	if !errors.As(err, &busy) {
		return err
	}
	switch busy.Kind {
	case maintenance.KindReap:
		return errWorldReclaiming // the server comes back with an empty world
	case maintenance.KindBackup, maintenance.KindExport, maintenance.KindFileWrite, maintenance.KindConfigWrite, maintenance.KindAssignment:
		return newError(http.StatusTooManyRequests, "world_busy",
			"%s is running on this server's world, retry shortly", maintenanceLabel(busy.Kind))
	}
	return err
}

// errCrashStopped reuses start_failed so the proxy and lobby show one notice.
var errCrashStopped = newError(http.StatusConflict, "start_failed",
	"the server stopped after crashing and no longer restarts on its own; its owner can start it from the panel")

var errStopUnderway = newError(http.StatusConflict, "stop_underway",
	"the server is already shutting down; start it again once it has stopped")

var errRestartUnderway = newError(http.StatusConflict, "restart_underway", "the restart has already begun")

var errWorldReclaiming = newError(http.StatusConflict, "world_reclaiming",
	"this server sat idle too long and its world is being archived; afterwards it is released with an empty world")

var errClaimOverQuota = newError(http.StatusForbidden, "quota_exceeded",
	"the server does not fit in the account's quota of servers, CPU, memory or storage")

// claimRefusal answers a claim over quota with the caps it would pass and keeps other errors.
func claimRefusal(err error) error {
	if errors.Is(err, ErrQuotaExceeded) {
		return errClaimOverQuota.exceeding(err)
	}
	return err
}

var errStandingUnconfirmed = newError(http.StatusForbidden, "link_unconfirmed",
	"this Minecraft identity was linked to a staff account without an in-game code; confirm it with /link first")

type internalClaimRequest struct {
	MCUUID string `json:"mc_uuid"`
}

// handleInternalClaim resolves the linked game UUID and claims atomically; waking remains a separate policy-gated call.
func (a *API) handleInternalClaim(w http.ResponseWriter, r *http.Request) {
	if !a.requireCommunityMode(w, r) {
		return
	}
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}
	var req internalClaimRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, r, err)
		return
	}
	mcUUID, err := parseMCUUID(req.MCUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}

	// An unlinked claimant is 412, distinct from a missing server's 404.
	standing, err := a.standingByUUID(r.Context(), mcUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if standing.unconfirmed {
		writeError(w, r, errStandingUnconfirmed)
		return
	}
	if standing.userID == "" {
		writeError(w, r, newError(http.StatusPreconditionFailed, "not_linked",
			"link your Minecraft account before claiming (see /api/v1/account/link/start)"))
		return
	}
	userID := standing.userID

	res, err := a.claimResources(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	if err := a.Repo.QuotaCheck(r.Context(), userID, "", res); err != nil {
		writeError(w, r, claimRefusal(err))
		return
	}

	if err := a.RecordRestores(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}
	claimed, err := a.Repo.ClaimServer(r.Context(), name, userID)
	if err != nil {
		// The atomic claim repeats the quota gate so concurrent requests cannot exceed the tenant's allowance.
		writeLookupError(w, r, claimRefusal(err))
		return
	}
	if !claimed {
		writeError(w, r, newError(http.StatusConflict, "already_claimed", "server is already claimed"))
		return
	}

	a.auditEntry(r, AuditEntry{
		Actor: "mc:" + mcUUID, ActorUserID: userID, Source: internalSource(r), Action: "claim", ServerName: name,
	})
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "claimed": true})
}

// handleInternalMenuStatus reports whether anyone may claim; link and quota eligibility are checked when claiming.
func (a *API) handleInternalMenuStatus(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}
	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	rec, err := a.Repo.ServerByName(r.Context(), name)
	if err != nil && !errors.Is(err, ErrNotFound) {
		writeError(w, r, err)
		return
	}
	claimable, err := a.openToClaim(r.Context(), rec)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":          name,
		"phase":         info.Phase,
		"ready":         info.Ready,
		"playersOnline": info.PlayersOnline,
		"playersMax":    info.PlayersMax,
		"claimable":     claimable,
	})
}

const (
	menuRetiring        = "retiring"
	menuStartFailed     = "start_failed"
	menuOwner           = "owner"
	menuWake            = "wake"
	menuLinkUnconfirmed = "link_unconfirmed"
	menuOwnerOnly       = "owner_only"
	menuAllowlist       = "allowlist"
)

// handleInternalMenuAccess projects wake eligibility without transient cooldown and capacity refusals.
func (a *API) handleInternalMenuAccess(w http.ResponseWriter, r *http.Request) {
	mcUUID, err := parseMCUUID(r.PathValue("mc_uuid"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	infos, err := a.Cluster.ListServers(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	owners, err := a.Repo.ServerOwners(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	standing, err := a.standingByUUID(r.Context(), mcUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	verdicts := make(map[string]string, len(infos))
	for i := range infos {
		info := &infos[i]
		if naming.ValidateServerName(info.Name) != nil {
			continue
		}
		own := owners[info.Name]
		switch {
		case own.Retire != nil || own.RemovalStarted:
			verdicts[info.Name] = menuRetiring
		case info.StartGaveUp && info.DesiredState == string(v1alpha1.DesiredRunning), info.CrashStopped:
			verdicts[info.Name] = menuStartFailed
		case standing.userID != "" && standing.userID == own.OwnerID:
			verdicts[info.Name] = menuOwner
		case startingOrRunning(info):
			verdicts[info.Name] = menuWake
		default:
			rec := &ServerRecord{Name: info.Name, OwnerID: own.OwnerID, Protected: own.Protected}
			ok, err := a.joinWakes(r.Context(), mcUUID, standing, info, rec)
			if err != nil {
				writeError(w, r, err)
				return
			}
			switch {
			case ok:
				verdicts[info.Name] = menuWake
			case standing.unconfirmed:
				verdicts[info.Name] = menuLinkUnconfirmed
			case info.AutostartPolicy == string(v1alpha1.AutostartAllowlist):
				verdicts[info.Name] = menuAllowlist
			default:
				verdicts[info.Name] = menuOwnerOnly
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": verdicts})
}

// authorizeWakeByUUID applies the panel's wake rule to the account linked to mcUUID and returns its standing.
func (a *API) authorizeWakeByUUID(ctx context.Context, mcUUID string, info *ServerInfo, rec *ServerRecord) (uuidStanding, error) {
	s, err := a.standingByUUID(ctx, mcUUID)
	if err != nil {
		return uuidStanding{}, err
	}
	ok, err := a.joinWakes(ctx, mcUUID, s, info, rec)
	switch {
	case err != nil:
		return uuidStanding{}, err
	case ok:
		return s, nil
	case s.unconfirmed:
		return uuidStanding{}, errStandingUnconfirmed
	default:
		return uuidStanding{}, a.wakeRefusal(ctx, info, rec)
	}
}

var (
	errWakeUnclaimed = newError(http.StatusForbidden, "wake_unclaimed", "the server has no owner yet; a player starts it by claiming it")
	errWakeNotListed = newError(http.StatusForbidden, "wake_not_listed", "the player is not on the server's wake list")
	errWakeStaffOnly = newError(http.StatusForbidden, "wake_staff_only", "only administrators and the server's collaborators may start it")
	errWakeOwnerOnly = newError(http.StatusForbidden, "wake_owner_only", "only the server's owner, its collaborators and administrators may start it")
)

// wakeRefusal tells a player whose join does not start the server who can start it.
func (a *API) wakeRefusal(ctx context.Context, info *ServerInfo, rec *ServerRecord) error {
	open, err := a.openToClaim(ctx, rec)
	switch {
	case err != nil:
		return err
	case open:
		return errWakeUnclaimed
	case info.AutostartPolicy == string(v1alpha1.AutostartAllowlist):
		return errWakeNotListed
	case rec == nil || rec.OwnerID == "":
		return errWakeStaffOnly
	default:
		return errWakeOwnerOnly
	}
}

func (a *API) openToClaim(ctx context.Context, rec *ServerRecord) (bool, error) {
	if rec == nil || rec.OwnerID != "" || rec.Protected || rec.leaving() {
		return false, nil
	}
	mode, err := a.effectiveMode(ctx)
	return mode == ModeCommunity, err
}

// startingOrRunning reports a server someone already started that has not given up, so joining only waits for it.
func startingOrRunning(info *ServerInfo) bool {
	return info.DesiredState == string(v1alpha1.DesiredRunning) && !info.StartGaveUp && !info.CrashStopped
}

// uuidStanding has an empty user ID for unlinked UUIDs and for unconfirmed staff links.
type uuidStanding struct {
	userID      string
	role        string
	unconfirmed bool
}

// principal is nil for an unlinked UUID; a linked staff member keeps their console standing in game.
func (s uuidStanding) principal() *Principal {
	if s.userID == "" {
		return nil
	}
	return &Principal{UserID: s.userID, Role: s.role, ViaAdminAccess: true}
}

// standingByUUID gives no standing for a missing link or an unconfirmed staff link, and treats a missing user as non-staff.
func (a *API) standingByUUID(ctx context.Context, mcUUID string) (uuidStanding, error) {
	userID, err := a.Repo.UserByMCUUID(ctx, mcUUID)
	switch {
	case errors.Is(err, ErrNotFound):
		return uuidStanding{}, nil
	case err != nil:
		return uuidStanding{}, err
	}
	switch u, err := a.Repo.UserByID(ctx, userID); {
	case err == nil && staffRole(u.Role):
		confirmed, err := a.linkConfirmed(ctx, userID, mcUUID)
		if err != nil || !confirmed {
			return uuidStanding{unconfirmed: err == nil}, err
		}
		return uuidStanding{userID: userID, role: u.Role}, nil
	case err == nil:
		return uuidStanding{userID: userID, role: u.Role}, nil
	case errors.Is(err, ErrNotFound):
		return uuidStanding{userID: userID}, nil
	default:
		return uuidStanding{}, err
	}
}

func (a *API) joinWakes(ctx context.Context, mcUUID string, s uuidStanding, info *ServerInfo, rec *ServerRecord) (bool, error) {
	return a.wakeAdmits(ctx, s.principal(), info, rec, func() (bool, error) {
		return a.Repo.UUIDInAllowlist(ctx, info.Name, mcUUID)
	})
}

func writeLookupError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, r, newError(http.StatusNotFound, "not_found", "not found"))
	case errors.Is(err, ErrConflict):
		writeError(w, r, newError(http.StatusConflict, "conflict", "conflict"))
	case errors.Is(err, ErrMaintenanceInProgress), errors.Is(err, ErrNotStopped):
		writeError(w, r, maintenanceError(err, "stop the server completely first"))
	default:
		writeError(w, r, err)
	}
}
