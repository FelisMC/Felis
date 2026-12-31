package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/software"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
)

type programView struct {
	ServerInfo
	// Owner is display text, empty for a program without an owner.
	Owner string `json:"owner,omitempty"`
	Owned bool   `json:"owned"`
}

// handleListPrograms lists every program for staff, and for others those they own or collaborate on.
func (a *API) handleListPrograms(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	servers, err := a.Cluster.ListServers(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	owners, err := a.Repo.ServerOwners(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	tags, err := a.Repo.ServerTags(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	collabRoles, err := a.Repo.UserCollaboratorRoles(r.Context(), p.UserID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	views := []programView{}
	for _, s := range servers {
		if s.Program == nil {
			continue
		}
		o := owners[s.Name]
		s = a.usageInfo(s)
		s.AccessRole = effectiveAccessRole(serverAccessInput{
			UserID: p.UserID, PlatformRole: principalPlatformRole(p), ServerOwner: o.OwnerID,
			Protected: o.Protected, CollabRole: collabRoles[s.Name],
		})
		if s.AccessRole == AccessRoleNone {
			continue
		}
		s.Protected, s.Retiring, s.Tags = o.Protected, o.Retire, tags[s.Name]
		views = append(views, programView{ServerInfo: s, Owner: o.OwnerFor(p), Owned: o.OwnerID != "" && o.OwnerID == p.UserID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"programs": views})
}

type createProgramRequest struct {
	Name        string                `json:"name"`
	DisplayName string                `json:"displayName,omitempty"`
	Kind        v1alpha1.ProgramKind  `json:"kind"`
	Image       string                `json:"image,omitempty"`
	Command     []string              `json:"command,omitempty"`
	Java        int32                 `json:"java,omitempty"`
	Jar         string                `json:"jar,omitempty"`
	Reach       v1alpha1.ProgramReach `json:"reach,omitempty"`
	Memory      string                `json:"memory"`
	CPU         string                `json:"cpu,omitempty"`
	Storage     string                `json:"storage"`
	NodeName    string                `json:"nodeName,omitempty"`
}

func (b *createProgramRequest) program() (*v1alpha1.ProgramSpec, error) {
	reach, err := normalizeReach(b.Reach)
	if err != nil {
		return nil, err
	}
	program := &v1alpha1.ProgramSpec{Kind: b.Kind, Java: b.Java, Jar: b.Jar, Command: b.Command, Reach: reach}
	return program, checkProgram(program)
}

// checkProgram refuses in words what the resource's schema would refuse as well.
func checkProgram(program *v1alpha1.ProgramSpec) error {
	if err := v1alpha1.ValidateProgram(program); err != nil {
		return badProgram(err)
	}
	jar, image := program.Kind == v1alpha1.ProgramJar, program.Kind == v1alpha1.ProgramImage
	switch {
	case jar && !slices.Contains(software.Runtimes, int(program.Java)):
		return newError(http.StatusBadRequest, "bad_program", "java must be one of %v", software.Runtimes)
	case !jar && (program.Java != 0 || program.Jar != ""):
		return newError(http.StatusBadRequest, "bad_program", "only a jar program takes java and jar")
	case !image && len(program.Command) > 0:
		return newError(http.StatusBadRequest, "bad_program", "only an image program takes a command")
	case len(program.Command) > maxProgramCommand || slices.ContainsFunc(program.Command, func(arg string) bool { return len(arg) > maxProgramArgument }):
		return newError(http.StatusBadRequest, "bad_program", "a command has at most %d parts of %d bytes each", maxProgramCommand, maxProgramArgument)
	}
	return nil
}

const (
	maxProgramCommand  = 64
	maxProgramArgument = 4096
)

// programPlacement says who owns the new program and where it runs; a program of the staff has no owner and no quota.
func (a *API) programPlacement(w http.ResponseWriter, r *http.Request, body *createProgramRequest) (owner, node string, ok bool) {
	p := principalFromContext(r.Context())
	if p.IsAdmin() {
		if err := a.checkChosenNode(r.Context(), body.NodeName); err != nil {
			writeError(w, r, err)
			return "", "", false
		}
		return "", body.NodeName, true
	}
	if !a.requireCommunityMode(w, r) {
		return "", "", false
	}
	if body.Kind == v1alpha1.ProgramImage {
		writeError(w, r, errProgramStaffOnly)
		return "", "", false
	}
	if body.NodeName != "" {
		writeError(w, r, newError(http.StatusForbidden, "forbidden", "only an administrator can choose the node"))
		return "", "", false
	}
	if err := a.requireLinked(r.Context(), p); err != nil {
		writeError(w, r, err)
		return "", "", false
	}
	node, err := a.selfServiceNode(r.Context())
	if err != nil {
		writeError(w, r, err)
		return "", "", false
	}
	return p.UserID, node, true
}

func (a *API) handleCreateProgram(w http.ResponseWriter, r *http.Request) {
	var body createProgramRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	owner, node, ok := a.programPlacement(w, r, &body)
	if !ok {
		return
	}
	in, err := a.newProgramInput(r.Context(), &body)
	if err != nil {
		writeError(w, r, err)
		return
	}
	in.NodeName = node
	res := ResourceSpec{
		CPUMilli:  quantityToMilli(in.Resources.Limits[corev1.ResourceCPU]),
		MemoryMB:  quantityToMB(in.Resources.Limits[corev1.ResourceMemory]),
		StorageMB: worldStorageMB(in.StorageSize),
	}

	// A client that hangs up midway must not leave a program without its row or a row without its program.
	ctx, cancel := detachedCleanupCtx(r.Context())
	defer cancel()
	r = r.WithContext(ctx)
	var seededAt time.Time
	in.Name, in.Subdomain, err = a.reserveServerName(ctx, "program", body.Name, "", func(name, _ string) (err error) {
		seededAt, err = a.Repo.SeedProgram(ctx, name, owner, res)
		return selfServiceError(err)
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.createSeededServer(ctx, in, owner, seededAt); err != nil {
		writeError(w, r, err)
		return
	}
	a.auditDetail(r, "program.create", in.Name, map[string]any{"kind": in.Program.Kind, "image": in.Image, "reach": in.Program.Reach})
	writeJSON(w, http.StatusCreated, map[string]any{"name": in.Name, "desiredState": string(v1alpha1.DesiredStopped)})
}

func (a *API) newProgramInput(ctx context.Context, body *createProgramRequest) (CreateServerInput, error) {
	var in CreateServerInput
	displayName, err := parseServerCreateIdentity(body.Name, "", body.DisplayName)
	if err != nil {
		return in, err
	}
	program, err := body.program()
	if err != nil {
		return in, err
	}
	if body.Image != "" && program.Kind != v1alpha1.ProgramImage {
		return in, newError(http.StatusBadRequest, "bad_program", "only an image program takes an image")
	}
	var limits *resourceRequest
	if body.CPU != "" {
		limits = &resourceRequest{CPU: body.CPU}
	}
	javaMemory, resources, err := resolveResources(body.Memory, limits, minProgramMemory)
	if err != nil {
		return in, err
	}
	storage, err := parseStorageSize(body.Storage)
	if err != nil {
		return in, err
	}
	if err := a.authorizeReach(ctx, principalFromContext(ctx), v1alpha1.ProgramReach{}, program.Reach); err != nil {
		return in, err
	}
	image, err := a.programImage(ctx, program, body.Image, "")
	if err != nil {
		return in, err
	}
	return CreateServerInput{
		DisplayName: displayName, Image: image, Program: program, JavaMemory: javaMemory, Resources: resources,
		StorageSize: storage, AutostartPolicy: v1alpha1.AutostartOwnerOnly,
	}, nil
}

type patchProgramRequest struct {
	Image   *string                `json:"image,omitempty"`
	Command *[]string              `json:"command,omitempty"`
	Java    *int32                 `json:"java,omitempty"`
	Jar     *string                `json:"jar,omitempty"`
	Reach   *v1alpha1.ProgramReach `json:"reach,omitempty"`
}

// applyTo returns the program as patched and leaves current as it is.
func (b *patchProgramRequest) applyTo(current *v1alpha1.ProgramSpec) (*v1alpha1.ProgramSpec, error) {
	next := current.DeepCopy()
	if b.Command != nil {
		next.Command = *b.Command
	}
	if b.Java != nil {
		next.Java = *b.Java
	}
	if b.Jar != nil {
		next.Jar = *b.Jar
	}
	if b.Reach != nil {
		reach, err := normalizeReach(*b.Reach)
		if err != nil {
			return nil, err
		}
		next.Reach = reach
	}
	return next, checkProgram(next)
}

// authorizeProgram returns a program the caller may change, with what the cluster runs of it.
func (a *API) authorizeProgram(w http.ResponseWriter, r *http.Request) (*ServerRecord, *ServerInfo, bool) {
	rec, _, ok := a.authorizeServer(w, r, ActionManage)
	if !ok {
		return nil, nil, false
	}
	info, err := a.Cluster.GetServer(r.Context(), rec.Name)
	if err != nil {
		writeLookupError(w, r, err)
		return nil, nil, false
	}
	if info.Program == nil {
		writeLookupError(w, r, ErrNotFound)
		return nil, nil, false
	}
	return rec, info, true
}

func (a *API) handlePatchProgram(w http.ResponseWriter, r *http.Request) {
	rec, info, ok := a.authorizeProgram(w, r)
	if !ok {
		return
	}
	var body patchProgramRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	if body == (patchProgramRequest{}) {
		writeError(w, r, newError(http.StatusBadRequest, "bad_request", "patch must set at least one field"))
		return
	}
	p := principalFromContext(r.Context())
	if (body.Image != nil || body.Command != nil) && !p.IsAdmin() {
		writeError(w, r, errProgramStaffOnly)
		return
	}
	if body.Image != nil && info.Program.Kind != v1alpha1.ProgramImage {
		writeError(w, r, newError(http.StatusBadRequest, "bad_program", "only an image program takes an image"))
		return
	}
	next, err := body.applyTo(info.Program)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.authorizeReach(r.Context(), p, info.Program.Reach, next.Reach); err != nil {
		writeError(w, r, err)
		return
	}
	requested := ""
	if body.Image != nil {
		requested = *body.Image
	}
	image, err := a.programImage(r.Context(), next, requested, info.Image)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.saveProgram(r.Context(), rec.Name, info, next, image); err != nil {
		writeLookupError(w, r, err)
		return
	}
	a.auditDetail(r, "program.update", rec.Name, map[string]any{"image": image, "java": next.Java, "jar": next.Jar, "command": next.Command, "reach": next.Reach})
	writeJSON(w, http.StatusOK, map[string]any{"name": rec.Name, "program": next, "image": image})
}

func (a *API) saveProgram(ctx context.Context, name string, info *ServerInfo, next *v1alpha1.ProgramSpec, image string) error {
	patch := ServerSpecPatch{}
	if !equality.Semantic.DeepEqual(next, info.Program) {
		patch.Program, patch.ProgramBase = next, info.Program
	}
	if image != info.Image {
		patch.Image, patch.SoftwareBase = &image, softwareOf(info)
	}
	if patch.Program == nil && patch.Image == nil {
		return nil
	}
	return a.Cluster.PatchServerSpec(ctx, name, patch)
}
