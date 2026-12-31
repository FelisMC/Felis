package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/software"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func (a *API) handleWake(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	name := r.PathValue("name")
	if err := validateManagedServerName(r, name); err != nil {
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

	if err := a.authorizeWake(r.Context(), p, info, rec); err != nil {
		writeError(w, r, err)
		return
	}
	if !a.requireServerStartAllowed(w, r, name) {
		return
	}
	var operatorsOnly error
	switch {
	case info.CrashStopped:
		operatorsOnly = errCrashStopped
	case info.StopsInSeconds > 0:
		operatorsOnly = errStopUnderway
	}
	if operatorsOnly != nil {
		canOp, _, err := a.checkServerAccess(r.Context(), p, name, rec, ActionOperate)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if !canOp {
			writeError(w, r, operatorsOnly)
			return
		}
	}
	// A server pending retirement stays stopped until the reaper archives it; a start would change the archived world.
	if rec.leaving() {
		writeError(w, r, errServerRetiring)
		return
	}
	policy, _, err := a.readWakePolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if wait := a.limiter().remaining(name, policy.cooldown(a.WakeCooldown)); wait > 0 {
		writeError(w, r, newError(http.StatusTooManyRequests, "cooldown", "wake is cooling down, retry shortly").retryAfter(wait))
		return
	}
	if !a.requireRunningCap(w, r, info, policy.MaxRunningServers) {
		return
	}

	// Explicit RetryStart resets the restart budget; join-driven wakes cannot, and maintenance still blocks both.
	action := "wake"
	if info.Phase == string(v1alpha1.PhaseFailed) && info.DesiredState == string(v1alpha1.DesiredRunning) {
		action = "retry_start"
		err = a.Cluster.RetryStart(r.Context(), name)
	} else {
		err = a.Cluster.SetDesiredState(r.Context(), name, v1alpha1.DesiredRunning)
	}
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	// Consume the cooldown only once the wake flipped, so a refused wake does not burn it.
	a.limiter().record(name)
	a.audit(r, action, name)
	writeJSON(w, http.StatusAccepted, map[string]any{"name": name, "desiredState": "Running"})
}

func (a *API) handleRestart(w http.ResponseWriter, r *http.Request) {
	rec, _, ok := a.authorizeServer(w, r, ActionOperate)
	if !ok {
		return
	}
	var body struct {
		Notice bool `json:"notice"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &body); err != nil {
			writeError(w, r, err)
			return
		}
	}
	restart := a.Cluster.RestartServer
	if body.Notice {
		restart = a.Cluster.AnnounceRestart
	}
	if a.restartServer(w, r, rec, restart) {
		writeJSON(w, http.StatusAccepted, map[string]string{"name": rec.Name, "desiredState": "Running"})
	}
}

func (a *API) handleCancelRestart(w http.ResponseWriter, r *http.Request) {
	rec, _, ok := a.authorizeServer(w, r, ActionOperate)
	if !ok {
		return
	}
	if err := a.Cluster.CancelRestart(r.Context(), rec.Name); err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.audit(r, "restart.cancel", rec.Name)
	writeJSON(w, http.StatusAccepted, map[string]string{"name": rec.Name, "desiredState": "Running"})
}

func (a *API) restartServer(w http.ResponseWriter, r *http.Request, rec *ServerRecord, restart func(ctx context.Context, name string) error) bool {
	if !a.requireServerStartAllowed(w, r, rec.Name) {
		return false
	}
	if rec.leaving() {
		writeError(w, r, errServerRetiring)
		return false
	}
	if err := restart(r.Context(), rec.Name); err != nil {
		writeLookupError(w, r, maintenanceError(err, "wait for maintenance to finish before restarting"))
		return false
	}
	a.audit(r, "server.restart", rec.Name)
	return true
}

func (a *API) handleKill(w http.ResponseWriter, r *http.Request) {
	rec, _, ok := a.authorizeServer(w, r, ActionManage)
	if !ok {
		return
	}
	if err := a.takeDownByHand(r.Context(), rec.Name, StepKill); err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.audit(r, "server.kill", rec.Name)
	writeJSON(w, http.StatusAccepted, map[string]string{"name": rec.Name, "desiredState": "Stopped"})
}

func (a *API) handleStop(w http.ResponseWriter, r *http.Request) {
	rec, _, ok := a.authorizeServer(w, r, ActionOperate)
	if !ok {
		return
	}
	if a.stopServer(w, r, rec.Name) {
		writeJSON(w, http.StatusAccepted, map[string]any{"name": rec.Name, "desiredState": "Stopped"})
	}
}

func (a *API) handleCancelStop(w http.ResponseWriter, r *http.Request) {
	rec, _, ok := a.authorizeServer(w, r, ActionOperate)
	if !ok {
		return
	}
	if rec.leaving() {
		writeError(w, r, errServerRetiring)
		return
	}
	if !a.requireServerStartAllowed(w, r, rec.Name) {
		return
	}
	info, err := a.Cluster.GetServer(r.Context(), rec.Name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	policy, _, err := a.readWakePolicy(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !a.requireRunningCap(w, r, info, policy.MaxRunningServers) {
		return
	}
	if err := a.Cluster.CancelStop(r.Context(), rec.Name); err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.audit(r, "stop.cancel", rec.Name)
	writeJSON(w, http.StatusAccepted, map[string]string{"name": rec.Name, "desiredState": "Running"})
}

// takeDownByHand also ends the failover and the scheduled runs that would start the server again, once more after the stop for a run that began in between.
func (a *API) takeDownByHand(ctx context.Context, name, step string) error {
	if err := a.callOffRestarts(ctx, name); err != nil {
		return err
	}
	if err := a.keepStopped(ctx, name); err != nil {
		return err
	}
	if err := a.takeDown(ctx, name, step); err != nil {
		return err
	}
	return a.callOffRestarts(ctx, name)
}

func (a *API) callOffRestarts(ctx context.Context, name string) error {
	if a.Schedules == nil {
		return nil
	}
	return a.Schedules.CallOffRestarts(ctx, name, stoppedByHandDetail)
}

func (a *API) stopServer(w http.ResponseWriter, r *http.Request, name string) bool {
	if err := a.takeDownByHand(r.Context(), name, StepStop); err != nil {
		writeLookupError(w, r, err)
		return false
	}
	a.audit(r, "stop", name)
	return true
}

func (a *API) handleClaim(w http.ResponseWriter, r *http.Request) {
	if !a.requireCommunityMode(w, r) {
		return
	}
	p := principalFromContext(r.Context())
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}

	linked, err := a.Repo.IsLinked(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !linked {
		writeError(w, r, newError(http.StatusPreconditionFailed, "not_linked",
			"link your Minecraft account before claiming (see /api/v1/account/link/start)"))
		return
	}
	if rec, err := a.Repo.ServerByName(r.Context(), name); err == nil && rec.Retire != nil {
		writeError(w, r, errServerRetiring)
		return
	}

	res, err := a.claimResources(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	if err := a.Repo.QuotaCheck(r.Context(), p.UserID, "", res); err != nil {
		writeError(w, r, claimRefusal(err))
		return
	}

	if err := a.RecordRestores(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}
	claimed, err := a.Repo.ClaimServer(r.Context(), name, p.UserID)
	if err != nil {
		// A concurrent claim that spent the last slot surfaces here: ClaimServer re-checks quota under the per-user lock.
		writeLookupError(w, r, claimRefusal(err))
		return
	}
	if !claimed {
		writeError(w, r, newError(http.StatusConflict, "already_claimed", "server is already claimed"))
		return
	}

	a.audit(r, "claim", name)
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "claimed": true})
}

func (a *API) claimResources(ctx context.Context, name string) (ResourceSpec, error) {
	res, err := a.serverResources(ctx, name)
	if err != nil {
		return ResourceSpec{}, err
	}
	if err := a.Repo.UpdateUnownedServerResources(ctx, name, res.CPUMilli, res.MemoryMB, res.StorageMB); err != nil {
		return ResourceSpec{}, err
	}
	return res, nil
}

func (a *API) refreshServerResources(ctx context.Context, name string) error {
	res, err := a.serverResources(ctx, name)
	if err != nil {
		return err
	}
	return a.Repo.UpdateServerResources(ctx, name, res.CPUMilli, res.MemoryMB, res.StorageMB)
}

func (a *API) serverResources(ctx context.Context, name string) (ResourceSpec, error) {
	info, err := a.Cluster.GetServer(ctx, name)
	if err != nil {
		return ResourceSpec{}, err
	}
	return resourcesOf(info), nil
}

func worldStorageMB(size string) int {
	if size == "" {
		size = defaultWorldSize
	}
	q, _ := resource.ParseQuantity(size)
	return quantityToMB(q)
}

func (a *API) handleStatus(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := validateManagedServerName(r, name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}
	info, err := a.Cluster.GetServer(r.Context(), name)
	if err != nil {
		writeLookupError(w, r, err)
		return
	}
	// The internal face (no principal) is the platform itself; externally, only the owner and staff get the full record.
	withUsage := a.usageInfo(*info)
	info = &withUsage
	var idle *IdleNotice
	if p := principalFromContext(r.Context()); p != nil {
		rec, err := a.Repo.ServerByName(r.Context(), name)
		if err != nil && !errors.Is(err, ErrNotFound) {
			writeError(w, r, err)
			return
		}
		access, err := a.serverAccess(r.Context(), p, name, rec)
		if err != nil {
			writeError(w, r, err)
			return
		}
		accessRole := effectiveAccessRole(access)
		entry := a.readBareEntry(r.Context())
		if accessRole == AccessRoleNone && info.Program != nil {
			writeLookupError(w, r, ErrNotFound)
			return
		}
		if accessRole == AccessRoleNone {
			info = publicServerInfo(info)
			info.Entry = entry.withoutAddress().to(name)
		} else {
			joined := *info
			joined.AccessRole = accessRole
			joined.Entry = entry.to(name)
			if rec != nil {
				joined.Protected = rec.Protected
				joined.Retiring, joined.Tags = rec.Retire, rec.Tags
				idle = rec.Idle
			}
			info = &joined
		}
	}
	removalAt, err := a.removalAt(r.Context(), idle)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if info.Retiring, err = a.retireStatus(r.Context(), name, info.Retiring); err != nil {
		writeLookupError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, serverStatusView{ServerInfo: info, RemovalAt: removalAt})
}

type serverStatusView struct {
	*ServerInfo
	// RemovalAt is when an idle server is archived and released, for viewers with access only.
	RemovalAt *time.Time `json:"removalAt,omitempty"`
}

func publicServerInfo(s *ServerInfo) *ServerInfo {
	return &ServerInfo{
		Name:          s.Name,
		Subdomain:     s.Subdomain,
		DisplayName:   s.DisplayName,
		Phase:         s.Phase,
		Ready:         s.Ready,
		PlayersOnline: s.PlayersOnline,
		PlayersMax:    s.PlayersMax,
		DiskFull:      s.DiskFull,
	}
}

func (a *API) handleMe(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	u, err := a.Repo.UserByID(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	links, err := a.Repo.ListUserLinks(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	me := map[string]any{
		"user_id":           p.UserID,
		"username":          u.Username,
		"email":             p.Email,
		"role":              p.Role,
		"is_admin":          p.IsAdmin(),
		"is_owner":          p.IsOwner(),
		"email_verified":    u.EmailVerified,
		"passkey_available": a.Passkey != nil,
		"mail_available":    a.mailer(r.Context()) != nil,
	}
	if len(links) > 0 {
		me["mc_uuid"] = links[0].MCUUID
	}
	if adminURL := a.adminURL(); adminURL != "" && staffRole(p.Role) && !hostIsAdminConsole(r, a.RootDomain, a.PanelHostname, a.AdminHostname) {
		me["admin_url"] = adminURL
	}
	writeJSON(w, http.StatusOK, me)
}

func (a *API) handleMyServers(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	caps, err := a.readCapabilities(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	servers, err := a.Repo.MyServers(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	filtered := servers[:0]
	for i := range servers {
		if !caps.ServerVisibleInLists(servers[i].Name) {
			continue
		}
		if caps.TeamMode() {
			servers[i].Claimable = false
			if servers[i].AccessRole == AccessRoleNone {
				continue
			}
		}
		if servers[i].RemovalAt, err = a.removalAt(r.Context(), servers[i].Idle); err != nil {
			writeError(w, r, err)
			return
		}
		filtered = append(filtered, servers[i])
	}
	servers = filtered
	// Live counts fall back to zero and cached phase on cluster failure; detailed status is joined for owned or collaborated rows.
	if infos, err := a.gameServers(r.Context()); err == nil {
		byName := make(map[string]ServerInfo, len(infos))
		for _, s := range infos {
			byName[s.Name] = s
		}
		entry := a.readBareEntry(r.Context())
		for i := range servers {
			info, ok := byName[servers[i].Name]
			if !ok {
				continue
			}
			v := &servers[i]
			v.PlayersOnline = info.PlayersOnline
			v.PlayersMax = info.PlayersMax
			v.PlayerCountUnknown = info.PlayerCountUnknown
			v.DisplayName = info.DisplayName
			v.DiskFull = info.DiskFull
			v.Entry = entry.withoutAddress().to(v.Name)
			if info.Phase != "" {
				v.Phase = info.Phase
			}
			if v.Owned || v.AccessRole != AccessRoleNone {
				v.Entry = entry.to(v.Name)
				info = a.usageInfo(info)
				v.CPU, v.Memory = info.CPU, info.Memory
				v.CPUMilli, v.MemoryBytes = info.CPUMilli, info.MemoryBytes
				v.Disk = info.Disk
				v.ExtraPorts, v.ExtraPortsPending = info.ExtraPorts, info.ExtraPortsPending
				v.DesiredState = info.DesiredState
				v.AutostartPolicy = info.AutostartPolicy
				v.StopsInSeconds = info.StopsInSeconds
				v.RestartsInSeconds = info.RestartsInSeconds
				v.AutoRestarts = info.AutoRestarts
				v.StartGaveUp = info.StartGaveUp
			}
		}
	}
	if servers == nil {
		servers = []MyServerView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

func (a *API) handleFleet(w http.ResponseWriter, r *http.Request) {
	servers, err := a.gameServers(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	// Ownership is best-effort: on a Postgres failure the rows say the owner is unknown and offer no claim.
	p := principalFromContext(r.Context())
	caps, err := a.readCapabilities(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	owners, err := a.Repo.ServerOwners(r.Context())
	unknown := err != nil
	if unknown {
		log.Printf("api: fleet owners (request_id=%s): %v", requestIDFromContext(r.Context()), err)
	}
	tags, err := a.Repo.ServerTags(r.Context())
	if err != nil {
		log.Printf("api: fleet tags (request_id=%s): %v", requestIDFromContext(r.Context()), err)
	}
	var collabRoles map[string]string
	if !p.IsOwner() && p.UserID != "" {
		collabRoles, err = a.Repo.UserCollaboratorRoles(r.Context(), p.UserID)
		if err != nil {
			log.Printf("api: fleet collaborator roles (request_id=%s): %v", requestIDFromContext(r.Context()), err)
		}
	}
	entry := a.readBareEntry(r.Context())
	views := make([]fleetServerView, 0, len(servers))
	for _, s := range servers {
		if !caps.ServerVisibleInLists(s.Name) {
			continue
		}
		s = a.usageInfo(s)
		s.Entry = entry.to(s.Name)
		o, known := owners[s.Name]
		system := naming.IsSystemServer(s.Name)
		s.Retiring, s.Tags = o.Retire, tags[s.Name]
		s.Protected = o.Protected
		s.AccessRole = effectiveAccessRole(serverAccessInput{
			UserID:       p.UserID,
			PlatformRole: principalPlatformRole(p),
			ServerOwner:  o.OwnerID,
			Protected:    o.Protected,
			CollabRole:   collabRoles[s.Name],
			System:       system,
		})
		removalAt, err := a.removalAt(r.Context(), o.Idle)
		if err != nil {
			writeError(w, r, err)
			return
		}
		views = append(views, fleetServerView{ServerInfo: s, Owner: o.OwnerFor(p), System: system, RemovalAt: removalAt,
			Owned:        o.OwnerID != "" && o.OwnerID == p.UserID,
			Claimable:    caps.CommunityMode() && known && o.OwnerID == "" && !o.Protected && o.Retire == nil && !system,
			OwnerUnknown: unknown})
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": views})
}

type fleetServerView struct {
	ServerInfo
	// Owner is display text; OwnerUnknown distinguishes lookup failure from an unclaimed server.
	Owner string `json:"owner,omitempty"`
	Owned bool   `json:"owned"`
	// Claimable is false while ownership is unknown or deletion is pending.
	Claimable bool `json:"claimable"`
	// OwnerUnknown means an empty Owner does not establish that the server is unclaimed.
	OwnerUnknown bool `json:"ownerUnknown,omitempty"`
	// System identifies platform services with reserved names and no player ownership.
	System    bool       `json:"system,omitempty"`
	RemovalAt *time.Time `json:"removalAt,omitempty"`
}

type createServerRequest struct {
	NodeName        string           `json:"nodeName,omitempty"`
	Name            string           `json:"name"`
	Subdomain       string           `json:"subdomain"`
	DisplayName     string           `json:"displayName,omitempty"`
	Image           string           `json:"image"`
	Memory          string           `json:"memory"`
	Storage         string           `json:"storage"`
	AutostartPolicy string           `json:"autostartPolicy,omitempty"`
	Resources       *resourceRequest `json:"resources,omitempty"`
	Software        *softwareRequest `json:"software,omitempty"`
	// AcceptEULA authorizes writing eula=true on every start of runtime server software.
	AcceptEULA bool   `json:"acceptEula,omitempty"`
	Seed       string `json:"seed,omitempty"`
	// OwnerID gives the new server to an account; empty leaves it unclaimed.
	OwnerID string `json:"ownerId,omitempty"`
}

type resourceRequest struct {
	CPU           string `json:"cpu,omitempty"`
	CPURequest    string `json:"cpuRequest,omitempty"`
	Memory        string `json:"memory,omitempty"`
	MemoryRequest string `json:"memoryRequest,omitempty"`
}

const maxWorldSeed = 64

func parseWorldSeed(raw string) (string, error) {
	seed, err := naming.CleanLabel(raw, maxWorldSeed)
	if err != nil {
		return "", newError(http.StatusBadRequest, "bad_seed", "a world seed has at most %d visible characters", maxWorldSeed)
	}
	return seed, nil
}

// parseServerCreateIdentity accepts an empty name next to a display name, and an empty subdomain; reserveServerName fills both in.
func parseServerCreateIdentity(name, subdomain, rawDisplayName string) (string, error) {
	displayName, err := naming.CleanDisplayName(rawDisplayName)
	if err != nil {
		return "", newError(http.StatusBadRequest, "bad_display_name", "invalid display name: %v", err)
	}
	if name != "" || displayName == "" {
		err = naming.ValidateNewServerName(name)
	}
	if err != nil {
		return "", newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err)
	}
	if subdomain != "" {
		err = naming.ValidateNewServerName(subdomain)
	}
	if err != nil {
		return "", newError(http.StatusBadRequest, "bad_subdomain", "invalid subdomain: %v", err)
	}
	return displayName, nil
}

func (a *API) resolveCreateServerImage(ctx context.Context, body createServerRequest) (string, *v1alpha1.SoftwareSpec, error) {
	if body.Software == nil {
		image, err := a.admitImage(ctx, body.Image)
		return image, nil, err
	}
	if strings.TrimSpace(body.Image) != "" {
		return "", nil, newError(http.StatusBadRequest, "bad_request", "give either an image or server software, not both")
	}
	if !body.AcceptEULA {
		return "", nil, errEULARequired
	}
	sw, image, err := a.resolveSoftware(ctx, *body.Software, "")
	return image, sw, err
}

func (a *API) assignSeededServer(w http.ResponseWriter, r *http.Request, body createServerRequest, res ResourceSpec) ([]QuotaExcess, bool) {
	if body.OwnerID == "" {
		return nil, true
	}
	// Staff choose the owner deliberately, so the owner's self-service quota does not refuse it.
	_, over, err := a.Repo.AssignServer(r.Context(), body.Name, body.OwnerID, nil, res, true)
	if err != nil {
		a.discardSeededServer(r.Context(), body.Name, "", time.Time{}, "could not go to its owner")
		writeAssignError(w, r, err, over)
		return nil, false
	}
	return over, true
}

// discardSeededServer drops a server row that no cluster server backs; failure only leaves the row to count against quota.
func (a *API) discardSeededServer(ctx context.Context, name, owner string, seededAt time.Time, why string) {
	ctx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	if err := a.Repo.DiscardSeededServer(ctx, name, owner, seededAt); err != nil {
		log.Printf("api: server %s %s and its row could not be discarded (request_id=%s): %v",
			name, why, requestIDFromContext(ctx), err)
	}
}

// createSeededServer reads the server back after an unclear create and drops its row only when the cluster has no such server.
func (a *API) createSeededServer(ctx context.Context, in CreateServerInput, owner string, seededAt time.Time) error {
	err := a.Cluster.CreateServer(ctx, in)
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrConflict) {
		return newError(http.StatusConflict, "already_exists", "a server named %q already exists", in.Name)
	}
	checkCtx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	switch _, checkErr := a.Cluster.GetServer(checkCtx, in.Name); {
	case checkErr == nil:
		return nil
	case errors.Is(checkErr, ErrNotFound):
		a.discardSeededServer(ctx, in.Name, owner, seededAt, "was refused by the cluster")
	default:
		log.Printf("api: server %s may exist after a failed create, so its row stays (request_id=%s): %v",
			in.Name, requestIDFromContext(ctx), checkErr)
	}
	return err
}

func (a *API) checkChosenNode(ctx context.Context, node string) error {
	if a.Distribution == nil {
		if node != "" {
			return newError(http.StatusBadRequest, "bad_node", "node selection requires distributed deployment")
		}
		return nil
	}
	if err := a.Distribution.ValidateNode(ctx, node); err != nil {
		return newError(http.StatusBadRequest, "bad_node", "select an approved worker: %v", err)
	}
	return nil
}

func (a *API) handleCreateServer(w http.ResponseWriter, r *http.Request) {
	var body createServerRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	mode, err := a.effectiveMode(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if mode == ModeTeam && body.OwnerID != "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "server ownership assignment is only available in community mode"))
		return
	}
	// Giving a server to someone else is an assignment, which only the Owner may make.
	if p := principalFromContext(r.Context()); body.OwnerID != "" && body.OwnerID != p.UserID && !p.IsOwner() {
		writeError(w, r, newError(http.StatusForbidden, "forbidden", "only the platform owner can create a server for another account"))
		return
	}
	if err := a.checkChosenNode(r.Context(), body.NodeName); err != nil {
		writeError(w, r, err)
		return
	}

	displayName, err := parseServerCreateIdentity(body.Name, body.Subdomain, body.DisplayName)
	if err != nil {
		writeError(w, r, err)
		return
	}
	seed, err := parseWorldSeed(body.Seed)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if seed != "" && body.Software == nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "a world seed needs server software; a server image sets its own"))
		return
	}
	rawPolicy := body.AutostartPolicy
	if rawPolicy == "" && mode == ModeTeam {
		rawPolicy = string(v1alpha1.AutostartPublic)
	}
	policy, err := parseAutostartPolicy(rawPolicy)
	if err != nil {
		writeError(w, r, err)
		return
	}
	javaMemory, resources, err := resolveResources(body.Memory, body.Resources, minServerMemory)
	if err != nil {
		writeError(w, r, err)
		return
	}
	storage, err := parseStorageSize(body.Storage)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.checkGameHost(r.Context()); err != nil {
		writeError(w, r, err)
		return
	}
	image, sw, err := a.resolveCreateServerImage(r.Context(), body)
	if err != nil {
		writeError(w, r, err)
		return
	}

	res := ResourceSpec{
		CPUMilli:  quantityToMilli(resources.Limits[corev1.ResourceCPU]),
		MemoryMB:  quantityToMB(resources.Limits[corev1.ResourceMemory]),
		StorageMB: worldStorageMB(storage),
	}
	// A client that hangs up midway must not leave a server without its row or a row without its server.
	ctx, cancel := detachedCleanupCtx(r.Context())
	defer cancel()
	r = r.WithContext(ctx)
	body.Name, body.Subdomain, err = a.reserveServerName(ctx, "server", body.Name, body.Subdomain, func(name, subdomain string) error {
		return a.Repo.SeedServer(ctx, name, subdomain, res.CPUMilli, res.MemoryMB, res.StorageMB)
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	over, ok := a.assignSeededServer(w, r, body, res)
	if !ok {
		return
	}

	in := CreateServerInput{
		NodeName: body.NodeName, Name: body.Name, Subdomain: body.Subdomain,
		DisplayName: displayName, Image: image, JavaMemory: javaMemory,
		StorageSize: storage, AutostartPolicy: policy, Resources: resources, Software: sw, WorldSeed: seed,
	}
	if err := a.createSeededServer(r.Context(), in, "", time.Time{}); err != nil {
		writeError(w, r, err)
		return
	}

	if body.OwnerID != "" {
		a.auditDetail(r, "server.create", body.Name, map[string]any{"owner_from": nil, "owner_to": body.OwnerID, "over_quota": nonNilExcess(over)})
	} else {
		a.audit(r, "server.create", body.Name)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"name":         body.Name,
		"subdomain":    body.Subdomain,
		"desiredState": string(v1alpha1.DesiredStopped),
	})
}

func parseAutostartPolicy(s string) (v1alpha1.AutostartPolicy, error) {
	switch s {
	case "":
		return v1alpha1.AutostartOwnerOnly, nil
	case string(v1alpha1.AutostartOwnerOnly):
		return v1alpha1.AutostartOwnerOnly, nil
	case string(v1alpha1.AutostartPublic):
		return v1alpha1.AutostartPublic, nil
	case string(v1alpha1.AutostartAllowlist):
		return v1alpha1.AutostartAllowlist, nil
	default:
		return "", newError(http.StatusBadRequest, "bad_request",
			"invalid autostartPolicy %q (want ownerOnly, public, or allowlist)", s)
	}
}

// resolveResources derives the heap from the final nonzero pod memory limit, including overrides.
func resolveResources(memory string, rr *resourceRequest, floor resource.Quantity) (string, corev1.ResourceRequirements, error) {
	memQ, err := parsePositiveQuantity(memory, "memory")
	if err != nil {
		return "", corev1.ResourceRequirements{}, err
	}
	limits := corev1.ResourceList{corev1.ResourceMemory: memQ}
	requests := corev1.ResourceList{corev1.ResourceMemory: memQ}

	if rr != nil {
		if rr.Memory != "" {
			q, err := parsePositiveQuantity(rr.Memory, "resources.memory")
			if err != nil {
				return "", corev1.ResourceRequirements{}, err
			}
			limits[corev1.ResourceMemory] = q
		}
		if rr.MemoryRequest != "" {
			q, err := parsePositiveQuantity(rr.MemoryRequest, "resources.memoryRequest")
			if err != nil {
				return "", corev1.ResourceRequirements{}, err
			}
			requests[corev1.ResourceMemory] = q
		}
		if rr.CPU != "" {
			q, err := parsePositiveQuantity(rr.CPU, "resources.cpu")
			if err != nil {
				return "", corev1.ResourceRequirements{}, err
			}
			limits[corev1.ResourceCPU] = q
		}
		if rr.CPURequest != "" {
			q, err := parsePositiveQuantity(rr.CPURequest, "resources.cpuRequest")
			if err != nil {
				return "", corev1.ResourceRequirements{}, err
			}
			requests[corev1.ResourceCPU] = q
		}
	}

	if err := checkResourceBounds(limits, requests); err != nil {
		return "", corev1.ResourceRequirements{}, err
	}

	memLim, ok := limits[corev1.ResourceMemory]
	if !ok || memLim.IsZero() {
		return "", corev1.ResourceRequirements{}, newError(http.StatusInternalServerError, "internal",
			"refusing to create a server without a memory ceiling")
	}
	if err := checkMemoryFloor(memLim, floor); err != nil {
		return "", corev1.ResourceRequirements{}, err
	}

	return software.JavaHeap(memLim.Value()), corev1.ResourceRequirements{Limits: limits, Requests: requests}, nil
}

// Upper bounds keep MiB and millicore values inside the int4 accounting columns.
var (
	maxMemoryQuantity  = resource.MustParse("4Ti")
	maxCPUQuantity     = resource.MustParse("4096")
	maxStorageQuantity = resource.MustParse("1Pi")
)

func checkResourceBounds(limits, requests corev1.ResourceList) error {
	for _, list := range []corev1.ResourceList{limits, requests} {
		if q, ok := list[corev1.ResourceMemory]; ok && q.Cmp(maxMemoryQuantity) > 0 {
			return newError(http.StatusBadRequest, "bad_request", "memory %s exceeds the maximum %s", q.String(), maxMemoryQuantity.String())
		}
		if q, ok := list[corev1.ResourceCPU]; ok && q.Cmp(maxCPUQuantity) > 0 {
			return newError(http.StatusBadRequest, "bad_request", "cpu %s exceeds the maximum %s", q.String(), maxCPUQuantity.String())
		}
	}
	if memReq, hasReq := requests[corev1.ResourceMemory]; hasReq {
		if memLim, hasLim := limits[corev1.ResourceMemory]; hasLim && memReq.Cmp(memLim) > 0 {
			return newError(http.StatusBadRequest, "bad_request",
				"memory request %s exceeds limit %s", memReq.String(), memLim.String())
		}
	}
	if cpuReq, hasReq := requests[corev1.ResourceCPU]; hasReq {
		if cpuLim, hasLim := limits[corev1.ResourceCPU]; hasLim && cpuReq.Cmp(cpuLim) > 0 {
			return newError(http.StatusBadRequest, "bad_request",
				"cpu request %s exceeds limit %s", cpuReq.String(), cpuLim.String())
		}
	}
	return nil
}

// patchResourceRequest keeps absent fields, permits clearing CPU constraints and never removes the memory limit.
type patchResourceRequest struct {
	CPU           *string `json:"cpu,omitempty"`
	CPURequest    *string `json:"cpuRequest,omitempty"`
	Memory        *string `json:"memory,omitempty"`
	MemoryRequest *string `json:"memoryRequest,omitempty"`
}

// mergeResources preserves absent fields and derives the heap from the final memory limit; top-level memory sets both request and limit.
func mergeResources(cur corev1.ResourceRequirements, memory *string, rr *patchResourceRequest, floor resource.Quantity) (string, bool, corev1.ResourceRequirements, error) {
	out := *cur.DeepCopy()
	if out.Limits == nil {
		out.Limits = corev1.ResourceList{}
	}
	if out.Requests == nil {
		out.Requests = corev1.ResourceList{}
	}
	fail := func(err error) (string, bool, corev1.ResourceRequirements, error) {
		return "", false, corev1.ResourceRequirements{}, err
	}
	set := func(list corev1.ResourceList, key corev1.ResourceName, v *string, field string, removable bool) error {
		if v == nil {
			return nil
		}
		if *v == "" {
			if !removable {
				return newError(http.StatusBadRequest, "bad_request", "%s cannot be empty", field)
			}
			delete(list, key)
			return nil
		}
		q, err := parsePositiveQuantity(*v, field)
		if err != nil {
			return err
		}
		list[key] = q
		return nil
	}

	if err := set(out.Limits, corev1.ResourceMemory, memory, "memory", false); err != nil {
		return fail(err)
	}
	if memory != nil {
		out.Requests[corev1.ResourceMemory] = out.Limits[corev1.ResourceMemory]
	}
	if rr != nil {
		for _, f := range []struct {
			list      corev1.ResourceList
			key       corev1.ResourceName
			v         *string
			field     string
			removable bool
		}{
			{out.Limits, corev1.ResourceMemory, rr.Memory, "resources.memory", false},
			{out.Requests, corev1.ResourceMemory, rr.MemoryRequest, "resources.memoryRequest", false},
			{out.Limits, corev1.ResourceCPU, rr.CPU, "resources.cpu", true},
			{out.Requests, corev1.ResourceCPU, rr.CPURequest, "resources.cpuRequest", true},
		} {
			if err := set(f.list, f.key, f.v, f.field, f.removable); err != nil {
				return fail(err)
			}
		}
	}
	if err := checkResourceBounds(out.Limits, out.Requests); err != nil {
		return fail(err)
	}

	memLim, ok := out.Limits[corev1.ResourceMemory]
	if !ok || memLim.IsZero() {
		return fail(newError(http.StatusBadRequest, "bad_request",
			"this server has no memory ceiling; set memory in the same patch"))
	}
	curLim := cur.Limits[corev1.ResourceMemory]
	moved := memLim.Cmp(curLim) != 0
	if moved {
		if err := checkMemoryFloor(memLim, floor); err != nil {
			return fail(err)
		}
	}
	return software.JavaHeap(memLim.Value()), moved, out, nil
}

// minServerMemory is the smallest memory ceiling a player server is created or resized to; below it Paper fills its container and pages the whole host.
var minServerMemory = resource.MustParse("768Mi")

func checkMemoryFloor(limit, floor resource.Quantity) error {
	if limit.Cmp(floor) < 0 {
		return newError(http.StatusBadRequest, "bad_request", "memory must be at least %s", floor.String())
	}
	return nil
}

func parseStorageQuantity(s string) (resource.Quantity, error) {
	q, err := parsePositiveQuantity(s, "storage")
	if err != nil {
		return resource.Quantity{}, err
	}
	if q.Cmp(maxStorageQuantity) > 0 {
		return resource.Quantity{}, newError(http.StatusBadRequest, "bad_request", "storage %s exceeds the maximum %s", q.String(), maxStorageQuantity.String())
	}
	return q, nil
}

// minServerStorage is the smallest world quota a server is created with or resized to; a value without its unit falls below it.
var minServerStorage = resource.MustParse("1Gi")

func checkStorageFloor(q resource.Quantity) error {
	if q.Cmp(minServerStorage) < 0 {
		return newError(http.StatusBadRequest, "bad_request", "storage must be at least %s", minServerStorage.String())
	}
	return nil
}

func parseStorageSize(s string) (string, error) {
	q, err := parseStorageQuantity(s)
	if err != nil {
		return "", err
	}
	if err := checkStorageFloor(q); err != nil {
		return "", err
	}
	return q.String(), nil
}

const maxQuantityLength = 32

var hugeExponent = regexp.MustCompile(`[eE][+-]?[0-9]{3}`)

func parsePositiveQuantity(s, field string) (resource.Quantity, error) {
	// ParseQuantity expands a decimal exponent to that many digits in memory.
	if len(s) > maxQuantityLength || hugeExponent.MatchString(s) {
		return resource.Quantity{}, newError(http.StatusBadRequest, "bad_request", "invalid %s quantity: the value is out of range", field)
	}
	q, err := resource.ParseQuantity(s)
	if err != nil {
		return resource.Quantity{}, newError(http.StatusBadRequest, "bad_request",
			"invalid %s quantity %q: %v", field, s, err)
	}
	if q.Sign() <= 0 {
		return resource.Quantity{}, newError(http.StatusBadRequest, "bad_request",
			"%s must be a positive quantity", field)
	}
	return q, nil
}

type patchServerRequest struct {
	DisplayName     *string `json:"displayName,omitempty"`
	AutostartPolicy *string `json:"autostartPolicy,omitempty"`
	Image           *string `json:"image,omitempty"`
	// ConfirmImageChange acknowledges world-format changes that may prevent downgrade.
	ConfirmImageChange bool                  `json:"confirmImageChange,omitempty"`
	Memory             *string               `json:"memory,omitempty"`
	Resources          *patchResourceRequest `json:"resources,omitempty"`
	IdleStopSeconds    *int32                `json:"idleStopSeconds,omitempty"`
	IdleAction         *string               `json:"idleAction,omitempty"`
	JavaFlags          *[]string             `json:"java_flags,omitempty"`
	Args               *[]string             `json:"args,omitempty"`
	Env                *[]v1alpha1.EnvVar    `json:"env,omitempty"`
	StopCommands       *[]string             `json:"stop_commands,omitempty"`
	ExtraPorts         *[]v1alpha1.ExtraPort `json:"extraPorts,omitempty"`
	Base               *settingsBase         `json:"base,omitempty"`
	// Software type or Minecraft-version changes require confirmation; moving from a server image also requires EULA acceptance.
	Software              *softwareRequest `json:"software,omitempty"`
	ConfirmSoftwareChange bool             `json:"confirmSoftwareChange,omitempty"`
	AcceptEULA            bool             `json:"acceptEula,omitempty"`
	// Storage sets the world quota the disk scans enforce; it cannot drop to or below the last measured use.
	Storage *string `json:"storage,omitempty"`

	ResumeAfterHostRestart *bool               `json:"resumeAfterHostRestart,omitempty"`
	RestartOnCrash         *bool               `json:"restartOnCrash,omitempty"`
	MaxCrashRestarts       *int32              `json:"maxCrashRestarts,omitempty"`
	Notify                 *notifyPatchRequest `json:"notify,omitempty"`
	// StartTimeoutSeconds bounds a start from the request until the server is ready.
	StartTimeoutSeconds *int32 `json:"startTimeoutSeconds,omitempty"`
}

type notifyPatchRequest struct {
	Started  *bool `json:"started,omitempty"`
	Stopped  *bool `json:"stopped,omitempty"`
	Problems *bool `json:"problems,omitempty"`
}

func (r patchServerRequest) setsRecovery() bool {
	return r.ResumeAfterHostRestart != nil || r.RestartOnCrash != nil || r.MaxCrashRestarts != nil || r.Notify != nil
}

// setsGame reports a setting that a program lacks or that PATCH /api/v1/programs/{name} changes.
func (r patchServerRequest) setsGame() bool {
	return r.AutostartPolicy != nil || r.Image != nil || r.Software != nil || r.IdleStopSeconds != nil || r.IdleAction != nil ||
		r.JavaFlags != nil || r.Args != nil || r.StopCommands != nil || r.StartTimeoutSeconds != nil
}

func (r patchServerRequest) setsLoginExecutable() bool {
	return r.Image != nil || r.Software != nil || r.JavaFlags != nil || r.Args != nil || r.Env != nil || r.StopCommands != nil
}

const (
	minIdleStopSeconds = 60
	maxIdleStopSeconds = 86400
)

func (a *API) handlePatchServer(w http.ResponseWriter, r *http.Request) {
	rec, _, ok := a.authorizeServer(w, r, ActionManage)
	if !ok {
		return
	}

	var body patchServerRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	a.patchServer(w, r, rec, body)
}

func validateSystemServerPatch(name string, body patchServerRequest) error {
	if !naming.IsSystemServer(name) {
		return nil
	}
	if (body.AutostartPolicy != nil && *body.AutostartPolicy != string(v1alpha1.AutostartPublic)) ||
		(body.IdleStopSeconds != nil && *body.IdleStopSeconds != 0) || body.IdleAction != nil {
		return newError(http.StatusBadRequest, "bad_request", "system services must remain public and exempt from idle stop")
	}
	if body.setsRecovery() {
		return newError(http.StatusBadRequest, "bad_request", "system services always restart and resume, and their problems go to the platform watchdog")
	}
	if body.StartTimeoutSeconds != nil {
		return newError(http.StatusBadRequest, "bad_request", "the start time limit of system services is fixed")
	}
	if body.Software != nil {
		return newError(http.StatusBadRequest, "bad_request", "system services run their Felis image and cannot be switched to server software")
	}
	return nil
}

func isEmptyServerPatch(body patchServerRequest) bool {
	return body.DisplayName == nil && body.AutostartPolicy == nil && body.Image == nil &&
		body.Memory == nil && body.Resources == nil && body.Storage == nil &&
		body.IdleStopSeconds == nil && body.IdleAction == nil && body.Software == nil &&
		!body.setsRecovery() && body.JavaFlags == nil && body.Args == nil &&
		body.Env == nil && body.StopCommands == nil && body.ExtraPorts == nil && body.StartTimeoutSeconds == nil
}

func validateStoragePatch(raw string, info *ServerInfo) (string, error) {
	q, err := parseStorageQuantity(raw)
	if err != nil {
		return "", err
	}
	if q.String() != info.StorageSize {
		if err := checkStorageFloor(q); err != nil {
			return "", err
		}
	}
	if info.Disk != nil && info.Disk.UsedBytes >= q.Value() {
		return "", newError(http.StatusConflict, "storage_below_usage",
			"the world already uses %d bytes, so its storage must stay above that", info.Disk.UsedBytes)
	}
	return q.String(), nil
}

func buildScalarServerPatch(body patchServerRequest) (ServerSpecPatch, []string, error) {
	patch := ServerSpecPatch{
		JavaFlags: body.JavaFlags, Args: body.Args, Env: body.Env,
		StopCommands: body.StopCommands, ExtraPorts: body.ExtraPorts, Base: body.Base,
	}
	// Keep changed non-nil so no-op patches serialize as an empty array.
	changed := []string{}
	if body.ExtraPorts != nil {
		changed = append(changed, "extraPorts")
	}
	if body.JavaFlags != nil {
		changed = append(changed, "java_flags")
	}
	if body.Args != nil {
		changed = append(changed, "args")
	}
	if body.Env != nil {
		changed = append(changed, "env")
	}
	if body.StopCommands != nil {
		changed = append(changed, "stop_commands")
	}
	if body.DisplayName != nil {
		displayName, err := naming.CleanDisplayName(*body.DisplayName)
		if err != nil {
			return ServerSpecPatch{}, nil, newError(http.StatusBadRequest, "bad_display_name", "invalid display name: %v", err)
		}
		patch.DisplayName = &displayName
		changed = append(changed, "displayName")
	}
	if body.AutostartPolicy != nil {
		// Patch policies reject explicit empty values instead of applying creation defaults.
		if *body.AutostartPolicy == "" {
			return ServerSpecPatch{}, nil, newError(http.StatusBadRequest, "bad_request", "autostartPolicy cannot be empty")
		}
		policy, err := parseAutostartPolicy(*body.AutostartPolicy)
		if err != nil {
			return ServerSpecPatch{}, nil, err
		}
		patch.AutostartPolicy = &policy
		changed = append(changed, "autostartPolicy")
	}
	if body.IdleStopSeconds != nil {
		if s := *body.IdleStopSeconds; s != 0 && (s < minIdleStopSeconds || s > maxIdleStopSeconds) {
			return ServerSpecPatch{}, nil, newError(http.StatusBadRequest, "bad_idle_stop",
				"idleStopSeconds must be 0 (off) or between %d and %d", minIdleStopSeconds, maxIdleStopSeconds)
		}
		patch.IdleStopSeconds = body.IdleStopSeconds
		changed = append(changed, "idleStopSeconds")
	}
	if body.IdleAction != nil {
		action := v1alpha1.IdleAction(*body.IdleAction)
		if action != v1alpha1.IdleHibernate && action != v1alpha1.IdleStop {
			return ServerSpecPatch{}, nil, newError(http.StatusBadRequest, "bad_request", "idleAction must be hibernate or stop")
		}
		patch.IdleAction = &action
		changed = append(changed, "idleAction")
	}
	if body.ResumeAfterHostRestart != nil {
		patch.ResumeAfterHostRestart = body.ResumeAfterHostRestart
		changed = append(changed, "resumeAfterHostRestart")
	}
	if body.RestartOnCrash != nil {
		patch.RestartOnCrash = body.RestartOnCrash
		changed = append(changed, "restartOnCrash")
	}
	if body.MaxCrashRestarts != nil {
		if n := *body.MaxCrashRestarts; n < 1 || n > v1alpha1.MaxCrashRestartsLimit {
			return ServerSpecPatch{}, nil, newError(http.StatusBadRequest, "bad_crash_restarts",
				"maxCrashRestarts must be between 1 and %d", v1alpha1.MaxCrashRestartsLimit)
		}
		patch.MaxCrashRestarts = body.MaxCrashRestarts
		changed = append(changed, "maxCrashRestarts")
	}
	if body.StartTimeoutSeconds != nil {
		if s := *body.StartTimeoutSeconds; s < v1alpha1.MinStartTimeoutSeconds || s > v1alpha1.MaxStartTimeoutSeconds {
			return ServerSpecPatch{}, nil, newError(http.StatusBadRequest, "bad_start_timeout",
				"startTimeoutSeconds must be between %d and %d", v1alpha1.MinStartTimeoutSeconds, v1alpha1.MaxStartTimeoutSeconds)
		}
		patch.StartTimeoutSeconds = body.StartTimeoutSeconds
		changed = append(changed, "startTimeoutSeconds")
	}
	if n := body.Notify; n != nil && (n.Started != nil || n.Stopped != nil || n.Problems != nil) {
		patch.NotifyStarted, patch.NotifyStopped, patch.NotifyProblems = n.Started, n.Stopped, n.Problems
		changed = append(changed, "notify")
	}
	return patch, changed, nil
}

func (a *API) applyImagePatch(w http.ResponseWriter, r *http.Request, body patchServerRequest, current func() (*ServerInfo, error), patch *ServerSpecPatch, changed *[]string) (string, bool) {
	if body.Image == nil {
		return "", true
	}
	if !a.requireCustomImages(w, r) {
		return "", false
	}
	if a.Builder == nil {
		writeError(w, r, errBuildUnavailable)
		return "", false
	}
	if strings.TrimSpace(*body.Image) == "" {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "image cannot be empty"))
		return "", false
	}
	info, err := current()
	if err != nil {
		writeLookupError(w, r, err)
		return "", false
	}
	if *body.Image == info.Image {
		return "", true
	}
	admitted, err := a.Builder.ImageAdmitted(r.Context(), *body.Image)
	if err != nil {
		writeError(w, r, err)
		return "", false
	}
	if !admitted {
		writeError(w, r, newError(http.StatusBadRequest, "image_not_whitelisted", "image %q is not on the whitelist", *body.Image))
		return "", false
	}
	image, err := a.pinImage(r.Context(), *body.Image)
	if err != nil {
		writeError(w, r, err)
		return "", false
	}
	// Selecting the original tag again may resolve to a newer digest; only matching the current digest is a no-op.
	if image == info.Image {
		return "", true
	}
	if !body.ConfirmImageChange {
		writeError(w, r, newError(http.StatusConflict, "image_change_unconfirmed",
			"changing the image from %q to %q opens this world with the new image's Minecraft version, "+
				"and chunks it upgrades cannot be opened by the old one again; back the world up first, "+
				"then resend with confirmImageChange", info.Image, image))
		return "", false
	}
	patch.Image = &image
	*changed = append(*changed, "image")
	patch.ClearSoftware, patch.SoftwareBase = info.Software != nil, softwareOf(info)
	return info.Image, true
}

func (a *API) applySoftwarePatch(w http.ResponseWriter, r *http.Request, body patchServerRequest, current func() (*ServerInfo, error), patch *ServerSpecPatch, changed *[]string) bool {
	if body.Software == nil {
		return true
	}
	if body.Image != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "give either an image or server software, not both"))
		return false
	}
	info, err := current()
	if err != nil {
		writeLookupError(w, r, err)
		return false
	}
	if info.Software == nil && !body.AcceptEULA {
		writeError(w, r, errEULARequired)
		return false
	}
	sw, image, err := a.resolveSoftware(r.Context(), *body.Software, info.Image)
	if err != nil {
		writeError(w, r, err)
		return false
	}
	// Type or Minecraft-version changes may irreversibly upgrade chunks; same-version build or Java changes do not require confirmation.
	moves := info.Software == nil || info.Software.Type != sw.Type || info.Software.MinecraftVersion != sw.MinecraftVersion
	if moves && !body.ConfirmSoftwareChange {
		writeError(w, r, newError(http.StatusConflict, "software_change_unconfirmed",
			"moving this server to %s %s opens its world with that software and version, and chunks it upgrades "+
				"cannot be opened by an older version again; back the world up first, then resend with confirmSoftwareChange",
			sw.Type, sw.MinecraftVersion))
		return false
	}
	patch.Software, patch.SoftwareBase = sw, softwareOf(info)
	if image != info.Image {
		patch.Image = &image
	}
	*changed = append(*changed, "software")
	return true
}

func applyResourceAndStoragePatch(w http.ResponseWriter, r *http.Request, body patchServerRequest, current func() (*ServerInfo, error), patch *ServerSpecPatch, changed *[]string) (corev1.ResourceRequirements, bool, bool) {
	if body.Storage != nil {
		if _, err := parseStorageQuantity(*body.Storage); err != nil {
			writeError(w, r, err)
			return corev1.ResourceRequirements{}, false, false
		}
		info, err := current()
		if err != nil {
			writeLookupError(w, r, err)
			return corev1.ResourceRequirements{}, false, false
		}
		size, err := validateStoragePatch(*body.Storage, info)
		if err != nil {
			writeError(w, r, err)
			return corev1.ResourceRequirements{}, false, false
		}
		patch.StorageSize, patch.SizeBase = &size, sizeOf(info)
		*changed = append(*changed, "storage")
	}
	if body.Memory == nil && body.Resources == nil {
		return corev1.ResourceRequirements{}, false, true
	}
	info, err := current()
	if err != nil {
		writeLookupError(w, r, err)
		return corev1.ResourceRequirements{}, false, false
	}
	floor := minServerMemory
	if info.Program != nil {
		floor = minProgramMemory
	}
	javaMemory, memMoved, resources, err := mergeResources(info.Resources, body.Memory, body.Resources, floor)
	if err != nil {
		writeError(w, r, err)
		return corev1.ResourceRequirements{}, false, false
	}
	if info.Program == nil && (body.Memory != nil || memMoved) {
		patch.JavaMemory = &javaMemory
	}
	patch.Resources, patch.SizeBase = &resources, sizeOf(info)
	if body.Memory != nil {
		*changed = append(*changed, "memory")
	}
	if body.Resources != nil {
		*changed = append(*changed, "resources")
	}
	return resources, true, true
}

func (a *API) commitServerPatch(w http.ResponseWriter, r *http.Request, rec *ServerRecord, current func() (*ServerInfo, error), patch ServerSpecPatch, newResources corev1.ResourceRequirements, resUpdated bool) bool {
	name := rec.Name
	applyPatch := func() error {
		apply := func() error { return a.Cluster.PatchServerSpec(r.Context(), name, patch) }
		if naming.IsSystemServer(name) {
			return apply()
		}
		ownerID := ""
		if p := principalFromContext(r.Context()); p != nil && (!p.IsAdmin() || (!p.IsOwner() && rec.Protected)) {
			ownerID = p.UserID
		}
		if ownerID == "" && patch.ExtraPorts == nil {
			return apply()
		}
		return a.Repo.PatchServerPorts(r.Context(), name, ownerID, apply)
	}
	if (!resUpdated && patch.StorageSize == nil) || naming.IsSystemServer(name) {
		if err := applyPatch(); err != nil {
			writeLookupError(w, r, err)
			return false
		}
		return true
	}
	// Resize the quota cache under the owner's claim lock before cluster writes; shrink-only changes remain allowed above quota.
	info, err := current()
	if err != nil {
		writeLookupError(w, r, err)
		return false
	}
	limits, storage := info.Resources.Limits, info.StorageSize
	if resUpdated {
		limits = newResources.Limits
	}
	if patch.StorageSize != nil {
		storage = *patch.StorageSize
	}
	policy := ResizePolicyStandard
	if p := principalFromContext(r.Context()); p != nil && p.IsAdmin() {
		policy = ResizePolicyAdmin
	}
	prev, err := a.Repo.ResizeServer(r.Context(), name, ResourceSpec{
		CPUMilli:  quantityToMilli(limits[corev1.ResourceCPU]),
		MemoryMB:  quantityToMB(limits[corev1.ResourceMemory]),
		StorageMB: worldStorageMB(storage),
	}, policy)
	if errors.Is(err, ErrCPUQuotaRequired) {
		writeError(w, r, newError(http.StatusBadRequest, "cpu_limit_required", "%v", ErrCPUQuotaRequired))
		return false
	}
	if errors.Is(err, ErrQuotaExceeded) {
		writeError(w, r, newError(http.StatusForbidden, "quota_exceeded",
			"this change would exceed the server owner's resource quota").exceeding(err))
		return false
	}
	if errors.Is(err, ErrResizeAdminOnly) {
		writeError(w, r, newError(http.StatusForbidden, "resize_admin_only", "%v", ErrResizeAdminOnly))
		return false
	}
	if errors.Is(err, ErrResizeNoQuota) {
		writeError(w, r, newError(http.StatusForbidden, "resize_no_quota", "%v", ErrResizeNoQuota))
		return false
	}
	if err != nil {
		writeError(w, r, err)
		return false
	}
	if err := applyPatch(); err != nil {
		a.restoreResourceCache(r.Context(), name, prev)
		writeLookupError(w, r, err)
		return false
	}
	return true
}

// restoreResourceCache rereads the cluster after a refused resize, or puts back prev if the cluster is unreadable.
func (a *API) restoreResourceCache(ctx context.Context, name string, prev ResourceSpec) {
	ctx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	if a.refreshServerResources(ctx, name) == nil {
		return
	}
	if err := a.Repo.UpdateServerResources(ctx, name, prev.CPUMilli, prev.MemoryMB, prev.StorageMB); err != nil {
		log.Printf("api: resize of %s refused by the cluster, resource cache left at the new size (request_id=%s): %v",
			name, requestIDFromContext(ctx), err)
	}
}

func (a *API) patchServer(w http.ResponseWriter, r *http.Request, rec *ServerRecord, body patchServerRequest) {
	name := rec.Name
	if name == naming.SystemLoginServer && body.setsLoginExecutable() && !principalFromContext(r.Context()).IsOwner() {
		writeError(w, r, errLoginOwner)
		return
	}
	if err := validateSystemServerPatch(name, body); err != nil {
		writeError(w, r, err)
		return
	}
	if rec.Program && body.setsGame() {
		writeError(w, r, errGameSetting)
		return
	}
	if isEmptyServerPatch(body) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "patch must set at least one field"))
		return
	}

	patch, changed, err := buildScalarServerPatch(body)
	if err != nil {
		writeError(w, r, err)
		return
	}

	var cur *ServerInfo
	current := func() (*ServerInfo, error) {
		if cur != nil {
			return cur, nil
		}
		info, err := a.Cluster.GetServer(r.Context(), name)
		cur = info
		return info, err
	}

	imageFrom, ok := a.applyImagePatch(w, r, body, current, &patch, &changed)
	if !ok {
		return
	}
	if !a.applySoftwarePatch(w, r, body, current, &patch, &changed) {
		return
	}
	newResources, resUpdated, ok := applyResourceAndStoragePatch(w, r, body, current, &patch, &changed)
	if !ok {
		return
	}
	if !a.commitServerPatch(w, r, rec, current, patch, newResources, resUpdated) {
		return
	}

	action, detail := "server.patch", map[string]any{"fields": changed}
	switch {
	case patch.Software != nil:
		action, detail["type"], detail["version"] = "server.software", patch.Software.Type, patch.Software.MinecraftVersion
	case patch.Image != nil:
		detail["image_from"], detail["image_to"] = imageFrom, *patch.Image
	}
	a.auditDetail(r, action, name, detail)
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "patched": changed})
}

func (a *API) authorizeWake(ctx context.Context, p *Principal, info *ServerInfo, rec *ServerRecord) error {
	ok, err := a.wakeAdmits(ctx, p, info, rec, func() (bool, error) {
		return a.Repo.UserInAllowlist(ctx, info.Name, p.UserID)
	})
	if err != nil {
		return err
	}
	if !ok {
		return errForbidden
	}
	return nil
}

// wakeAdmits is the one rule for starting a stopped server, from the panel or by joining it; p is nil for an unlinked player.
func (a *API) wakeAdmits(ctx context.Context, p *Principal, info *ServerInfo, rec *ServerRecord, onAllowlist func() (bool, error)) (bool, error) {
	allowed, _, err := a.checkServerAccess(ctx, p, info.Name, rec, ActionOperate)
	if err != nil || allowed {
		return allowed, err
	}
	switch info.AutostartPolicy {
	case string(v1alpha1.AutostartPublic):
		return true, nil
	case string(v1alpha1.AutostartAllowlist):
		return onAllowlist()
	default:
		return false, nil
	}
}

func quantityToMilli(q resource.Quantity) int {
	if q.IsZero() {
		return 0
	}
	return int(q.MilliValue())
}

// quantityToMB rounds up in MiB, which quota columns call MB.
func quantityToMB(q resource.Quantity) int {
	const mib = 1 << 20
	return int((q.Value() + mib - 1) / mib)
}
