package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/naming"
	corev1 "k8s.io/api/core/v1"
)

var errEULARequired = newError(http.StatusBadRequest, "eula_required",
	"a server built from server software runs under the Minecraft EULA; accept it to continue (https://aka.ms/MinecraftEULA)")

func (a *API) admitImage(ctx context.Context, ref string) (string, error) {
	f, _, err := a.readStoredFeatures(ctx)
	if err != nil {
		return "", err
	}
	if !f.CustomImages {
		return "", errFeatureDisabled
	}
	if a.Builder == nil {
		return "", errBuildUnavailable
	}
	if strings.TrimSpace(ref) == "" {
		return "", newError(http.StatusBadRequest, "bad_request", "image is required")
	}
	admitted, err := a.Builder.ImageAdmitted(ctx, ref)
	if err != nil {
		return "", err
	}
	if !admitted {
		return "", newError(http.StatusBadRequest, "image_not_whitelisted", "image %q is not on the whitelist", ref)
	}
	return a.pinImage(ctx, ref)
}

// checkNewServerName reserves names with leftover PVCs to prevent a new owner from inheriting a deleted server's world.
func (a *API) checkNewServerName(ctx context.Context, name, subdomain string) error {
	switch _, err := a.Cluster.GetServer(ctx, name); {
	case err == nil:
		return newError(http.StatusConflict, "already_exists", "a server named %q already exists", name)
	case !errors.Is(err, ErrNotFound):
		return err
	}
	switch _, err := a.Cluster.GetBySubdomain(ctx, subdomain); {
	case err == nil:
		return newError(http.StatusConflict, "subdomain_taken", "subdomain %q is already in use", subdomain)
	case !errors.Is(err, ErrNotFound):
		return err
	}
	switch exists, err := a.Cluster.WorldVolumeExists(ctx, name); {
	case err != nil:
		return err
	case exists:
		return newError(http.StatusConflict, "world_volume_exists",
			"the world volume of an earlier server named %q still exists; delete it or choose another name", name)
	}
	return nil
}

// reserveServerName checks and seeds a name, picking the first free <prefix>-<n> for an empty one; an empty subdomain becomes the name.
func (a *API) reserveServerName(ctx context.Context, prefix, name, subdomain string, seed func(name, subdomain string) error) (string, string, error) {
	if name != "" {
		subdomain = cmp.Or(subdomain, name)
		return name, subdomain, a.seedCheckedName(ctx, name, subdomain, seed)
	}
	// A recorded server keeps its name while the cluster does not have it, as in the middle of a rebuild.
	recorded, err := a.Repo.ServerOwners(ctx)
	if err != nil {
		return "", "", err
	}
	for n := 1; ; n++ {
		name = fmt.Sprintf("%s-%d", prefix, n)
		if _, used := recorded[name]; used {
			continue
		}
		host := cmp.Or(subdomain, name)
		err := a.seedCheckedName(ctx, name, host, seed)
		if !autoNameTaken(err, subdomain != "") {
			return name, host, err
		}
	}
}

func (a *API) seedCheckedName(ctx context.Context, name, subdomain string, seed func(name, subdomain string) error) error {
	if err := a.checkNewServerName(ctx, name, subdomain); err != nil {
		return err
	}
	err := seed(name, subdomain)
	switch {
	case errors.Is(err, ErrServerExists):
		return newError(http.StatusConflict, "already_exists", "a server named %q already exists", name)
	case errors.Is(err, ErrConflict):
		return newError(http.StatusConflict, "subdomain_taken", "subdomain %q is already in use", subdomain)
	}
	return err
}

// autoNameTaken reports a refusal that the next automatic name can avoid; a typed subdomain stays taken under every name.
func autoNameTaken(err error, subdomainTyped bool) bool {
	var refused *apiError
	if !errors.As(err, &refused) {
		return false
	}
	switch refused.code {
	case "already_exists", "world_volume_exists":
		return true
	case "subdomain_taken":
		return !subdomainTyped
	}
	return false
}

const selfServiceQuotaKey = "self_service_quota"

// selfServiceQuota uses nil for unlimited and zero for none; disabled defaults block creation but do not limit claims.
type selfServiceQuota struct {
	Enabled      bool `json:"enabled"`
	MaxServers   *int `json:"max_servers"`
	MaxCPUMilli  *int `json:"max_cpu_milli"`
	MaxMemoryMB  *int `json:"max_memory_mb"`
	MaxStorageGB *int `json:"max_storage_gb"`
}

type selfServiceQuotaView struct {
	selfServiceQuota
	Revision string `json:"revision"`
}

func (q selfServiceQuota) valid() bool {
	for _, v := range []*int{q.MaxServers, q.MaxCPUMilli, q.MaxMemoryMB, q.MaxStorageGB} {
		if v != nil && (*v < 0 || *v > math.MaxInt32) {
			return false
		}
	}
	return true
}

func (a *API) readSelfServiceQuota(ctx context.Context) (selfServiceQuotaView, []byte, error) {
	var view selfServiceQuotaView
	raw, err := a.Repo.GetSetting(ctx, selfServiceQuotaKey)
	switch {
	case errors.Is(err, ErrNotFound):
		raw = nil
	case err != nil:
		return view, nil, err
	default:
		if err := json.Unmarshal(raw, &view.selfServiceQuota); err != nil {
			return view, nil, err
		}
	}
	view.Revision = revisionOf(view.selfServiceQuota)
	return view, raw, nil
}

func (a *API) handleGetSelfServiceQuota(w http.ResponseWriter, r *http.Request) {
	view, _, err := a.readSelfServiceQuota(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *API) handleSetSelfServiceQuota(w http.ResponseWriter, r *http.Request) {
	if err := requireJSONContentType(r); err != nil {
		writeError(w, r, err)
		return
	}
	var body struct {
		selfServiceQuota
		Revision string `json:"revision"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if !body.selfServiceQuota.valid() {
		writeError(w, r, newError(http.StatusBadRequest, "invalid_quota",
			"each cap must be a whole number from 0 to 2147483647, or null for unlimited"))
		return
	}
	current, expected, err := a.readSelfServiceQuota(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	if body.Revision != current.Revision {
		writeError(w, r, newError(http.StatusConflict, "conflict", "the default quota changed; reload before saving"))
		return
	}
	raw, _ := json.Marshal(body.selfServiceQuota)
	if err := a.Repo.CompareAndSetSetting(r.Context(), selfServiceQuotaKey, expected, raw); err != nil {
		writeError(w, r, err)
		return
	}
	a.audit(r, "platform.self_service_quota", "platform")
	view, _, err := a.readSelfServiceQuota(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

type serverQuotaView struct {
	QuotaState
	CanCreate bool   `json:"canCreate"`
	Reason    string `json:"reason,omitempty"`
	// SuggestedMemoryMB is the default memory of a new server; exact free memory is reported to admins only.
	SuggestedMemoryMB int64 `json:"suggestedMemoryMb,omitempty"`
}

// suggestedMemoryMB rounds free memory down to 512 MB steps between 1 and 4 GB.
func suggestedMemoryMB(freeBytes int64) int64 {
	return min(4096, max(1024, freeBytes>>20/512*512))
}

// suggestServerMemory reads the node that would take the next self-created server and returns zero when its free memory is unknown.
func (a *API) suggestServerMemory(ctx context.Context) int64 {
	if a.FreeMemory == nil {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var target string
	if a.Distribution != nil {
		node, err := a.Distribution.FailoverTarget(ctx)
		if err != nil {
			return 0
		}
		target = node
	}
	nodes, err := a.FreeMemory(ctx)
	if err != nil {
		log.Printf("server-quota: reading the nodes' free memory: %v", err)
		return 0
	}
	for _, n := range nodes {
		if target == "" || n.Node == target {
			return suggestedMemoryMB(n.Bytes)
		}
	}
	return 0
}

func (a *API) handleMyServerQuota(w http.ResponseWriter, r *http.Request) {
	if !a.requireCommunityMode(w, r) {
		return
	}
	p := principalFromContext(r.Context())
	st, err := a.Repo.SelfServiceState(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	view := serverQuotaView{QuotaState: st}
	linked, err := a.Repo.IsLinked(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	switch {
	case !linked:
		view.Reason = "not_linked"
	case a.Software == nil:
		view.Reason = "software_unavailable"
	case st.Source == "":
		view.Reason = "self_service_disabled"
	case st.Limits.MaxServers != nil && st.Usage.Servers >= *st.Limits.MaxServers:
		view.Reason = "quota_full"
	default:
		view.CanCreate = true
		view.SuggestedMemoryMB = a.suggestServerMemory(r.Context())
	}
	writeJSON(w, http.StatusOK, view)
}

type selfCreateRequest struct {
	Name            string          `json:"name"`
	Subdomain       string          `json:"subdomain"`
	DisplayName     string          `json:"displayName,omitempty"`
	Software        softwareRequest `json:"software"`
	Memory          string          `json:"memory"`
	CPU             string          `json:"cpu,omitempty"`
	Storage         string          `json:"storage"`
	AutostartPolicy string          `json:"autostartPolicy,omitempty"`
	AcceptEULA      bool            `json:"acceptEula"`
	Seed            string          `json:"seed,omitempty"`
}

// selfServiceError words what the caller's quota refused and returns any other error unchanged.
func selfServiceError(err error) error {
	switch {
	case errors.Is(err, ErrSelfServiceDisabled):
		return newError(http.StatusForbidden, "self_service_disabled",
			"creating servers is not enabled for your account; ask the platform owner for a quota")
	case errors.Is(err, ErrCPUQuotaRequired):
		return newError(http.StatusBadRequest, "cpu_limit_required", "%v", ErrCPUQuotaRequired)
	case errors.Is(err, ErrQuotaExceeded):
		return newError(http.StatusForbidden, "quota_exceeded", "this server does not fit in your quota").exceeding(err)
	}
	return err
}

func (a *API) selfServiceNode(ctx context.Context) (string, error) {
	if a.Distribution == nil {
		return "", nil
	}
	node, err := a.Distribution.FailoverTarget(ctx)
	if err != nil {
		return "", newError(http.StatusServiceUnavailable, "no_node", "no node can take a new server right now: %v", err)
	}
	return node, nil
}

func (a *API) requireLinked(ctx context.Context, p *Principal) error {
	linked, err := a.Repo.IsLinked(ctx, p.UserID)
	if err == nil && !linked {
		err = newError(http.StatusPreconditionFailed, "not_linked",
			"link your Minecraft account before creating a server (see /api/v1/account/link/start)")
	}
	return err
}

// handleSelfCreateServer checks quota and inserts ownership in one transaction to prevent concurrent quota overshoot.
func (a *API) handleSelfCreateServer(w http.ResponseWriter, r *http.Request) {
	if !a.requireCommunityMode(w, r) {
		return
	}
	p := principalFromContext(r.Context())
	ctx := r.Context()
	var body selfCreateRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.requireLinked(ctx, p); err != nil {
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
	policy, err := parseAutostartPolicy(body.AutostartPolicy)
	if err != nil {
		writeError(w, r, err)
		return
	}
	var rr *resourceRequest
	if body.CPU != "" {
		rr = &resourceRequest{CPU: body.CPU}
	}
	javaMemory, resources, err := resolveResources(body.Memory, rr, minServerMemory)
	if err != nil {
		writeError(w, r, err)
		return
	}
	storage, err := parseStorageSize(body.Storage)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.checkGameHost(ctx); err != nil {
		writeError(w, r, err)
		return
	}
	if !body.AcceptEULA {
		writeError(w, r, errEULARequired)
		return
	}
	sw, image, err := a.resolveSoftware(ctx, body.Software, "")
	if err != nil {
		writeError(w, r, err)
		return
	}
	node, err := a.selfServiceNode(ctx)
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
	ctx, cancel := detachedCleanupCtx(ctx)
	defer cancel()
	r = r.WithContext(ctx)
	var seededAt time.Time
	body.Name, body.Subdomain, err = a.reserveServerName(ctx, "server", body.Name, body.Subdomain, func(name, subdomain string) (err error) {
		seededAt, err = a.Repo.SeedOwnedServer(ctx, name, subdomain, p.UserID, res)
		return selfServiceError(err)
	})
	if err != nil {
		writeError(w, r, err)
		return
	}

	in := CreateServerInput{
		NodeName: node, Name: body.Name, Subdomain: body.Subdomain,
		DisplayName: displayName, Image: image, JavaMemory: javaMemory,
		StorageSize: storage, AutostartPolicy: policy, Resources: resources, Software: sw, WorldSeed: seed,
	}
	if err := a.createSeededServer(ctx, in, p.UserID, seededAt); err != nil {
		writeError(w, r, err)
		return
	}
	a.audit(r, "server.self_create", body.Name)
	writeJSON(w, http.StatusCreated, map[string]any{
		"name":         body.Name,
		"subdomain":    body.Subdomain,
		"desiredState": string(v1alpha1.DesiredStopped),
	})
}

type ownerPatchRequest struct {
	DisplayName           *string               `json:"displayName,omitempty"`
	AutostartPolicy       *string               `json:"autostartPolicy,omitempty"`
	IdleStopSeconds       *int32                `json:"idleStopSeconds,omitempty"`
	IdleAction            *string               `json:"idleAction,omitempty"`
	Memory                *string               `json:"memory,omitempty"`
	Storage               *string               `json:"storage,omitempty"`
	CPU                   *string               `json:"cpu,omitempty"`
	Software              *softwareRequest      `json:"software,omitempty"`
	ConfirmSoftwareChange bool                  `json:"confirmSoftwareChange,omitempty"`
	AcceptEULA            bool                  `json:"acceptEula,omitempty"`
	JavaFlags             *[]string             `json:"java_flags,omitempty"`
	Args                  *[]string             `json:"args,omitempty"`
	Env                   *[]v1alpha1.EnvVar    `json:"env,omitempty"`
	StopCommands          *[]string             `json:"stop_commands,omitempty"`
	ExtraPorts            *[]v1alpha1.ExtraPort `json:"extraPorts,omitempty"`
	Base                  *settingsBase         `json:"base,omitempty"`

	ResumeAfterHostRestart *bool               `json:"resumeAfterHostRestart,omitempty"`
	RestartOnCrash         *bool               `json:"restartOnCrash,omitempty"`
	MaxCrashRestarts       *int32              `json:"maxCrashRestarts,omitempty"`
	Notify                 *notifyPatchRequest `json:"notify,omitempty"`
	StartTimeoutSeconds    *int32              `json:"startTimeoutSeconds,omitempty"`
}

func (a *API) handleOwnerPatchServer(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := naming.ValidateServerName(name); err != nil {
		writeError(w, r, newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err))
		return
	}
	rec, _, ok := a.authorizeServerName(w, r, name, ActionManage)
	if !ok {
		return
	}
	var body ownerPatchRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	patch := patchServerRequest{
		DisplayName:           body.DisplayName,
		AutostartPolicy:       body.AutostartPolicy,
		IdleStopSeconds:       body.IdleStopSeconds,
		IdleAction:            body.IdleAction,
		Memory:                body.Memory,
		Storage:               body.Storage,
		Software:              body.Software,
		ConfirmSoftwareChange: body.ConfirmSoftwareChange,
		AcceptEULA:            body.AcceptEULA,
		JavaFlags:             body.JavaFlags,
		Args:                  body.Args,
		Env:                   body.Env,
		StopCommands:          body.StopCommands,
		ExtraPorts:            body.ExtraPorts,
		Base:                  body.Base,

		ResumeAfterHostRestart: body.ResumeAfterHostRestart,
		RestartOnCrash:         body.RestartOnCrash,
		MaxCrashRestarts:       body.MaxCrashRestarts,
		Notify:                 body.Notify,
		StartTimeoutSeconds:    body.StartTimeoutSeconds,
	}
	if body.CPU != nil {
		patch.Resources = &patchResourceRequest{CPU: body.CPU}
	}
	a.patchServer(w, r, rec, patch)
}
