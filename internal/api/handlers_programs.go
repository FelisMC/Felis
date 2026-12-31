package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
)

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
	programs := []ServerInfo{}
	for _, s := range servers {
		if s.Program == nil {
			continue
		}
		row := owners[s.Name]
		s = a.usageInfo(s)
		s.AccessRole = effectiveAccessRole(serverAccessInput{PlatformRole: principalPlatformRole(p), Program: true, Protected: row.Protected})
		s.Protected, s.Retiring, s.Tags = row.Protected, row.Retire, tags[s.Name]
		programs = append(programs, s)
	}
	writeJSON(w, http.StatusOK, map[string]any{"programs": programs})
}

type createProgramRequest struct {
	Name          string                  `json:"name"`
	DisplayName   string                  `json:"displayName,omitempty"`
	Image         string                  `json:"image"`
	CommandLine   string                  `json:"commandLine,omitempty"`
	Args          []string                `json:"args,omitempty"`
	Env           []v1alpha1.EnvVar       `json:"env,omitempty"`
	RunAs         string                  `json:"runAs,omitempty"`
	Mounts        []v1alpha1.ProgramMount `json:"mounts,omitempty"`
	OpenToServers bool                    `json:"openToServers,omitempty"`
	ExtraPorts    []v1alpha1.ExtraPort    `json:"extraPorts,omitempty"`
	Memory        string                  `json:"memory"`
	CPU           string                  `json:"cpu,omitempty"`
	Storage       string                  `json:"storage"`
	NodeName      string                  `json:"nodeName,omitempty"`
}

// checkProgram refuses in words what the resource's schema would refuse as well.
func checkProgram(program *v1alpha1.ProgramSpec, args []string) error {
	if err := v1alpha1.ValidateProgram(program); err != nil {
		return badProgram(err)
	}
	if program.CommandLine != "" && len(args) > 0 {
		return newError(http.StatusBadRequest, "bad_program", "arguments follow the image's own command; write them into the start command instead")
	}
	return nil
}

func (a *API) handleCreateProgram(w http.ResponseWriter, r *http.Request) {
	var body createProgramRequest
	if err := decodeJSON(w, r, &body); err != nil {
		writeError(w, r, err)
		return
	}
	in, err := a.newProgramInput(r.Context(), &body)
	if err != nil {
		writeError(w, r, err)
		return
	}
	res := ResourceSpec{
		CPUMilli:  quantityToMilli(in.Resources.Limits[corev1.ResourceCPU]),
		MemoryMB:  quantityToMB(in.Resources.Limits[corev1.ResourceMemory]),
		StorageMB: worldStorageMB(in.StorageSize),
	}

	// A client that hangs up midway must not leave a program without its row or a row without its program.
	ctx, cancel := detachedCleanupCtx(r.Context())
	defer cancel()
	r = r.WithContext(ctx)
	in.Name, in.Subdomain, err = a.reserveServerName(ctx, "program", body.Name, "", func(name, _ string) error {
		return a.Repo.SeedProgram(ctx, name, res)
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.createSeededServer(ctx, in, "", time.Time{}); err != nil {
		writeError(w, r, err)
		return
	}
	a.auditDetail(r, "program.create", in.Name, map[string]any{"image": in.Image})
	writeJSON(w, http.StatusCreated, map[string]any{"name": in.Name, "desiredState": string(v1alpha1.DesiredStopped)})
}

func (a *API) newProgramInput(ctx context.Context, body *createProgramRequest) (CreateServerInput, error) {
	var in CreateServerInput
	displayName, err := parseServerCreateIdentity(body.Name, "", body.DisplayName)
	if err != nil {
		return in, err
	}
	program := &v1alpha1.ProgramSpec{
		CommandLine: strings.TrimSpace(body.CommandLine), RunAs: body.RunAs, Mounts: body.Mounts, OpenToServers: body.OpenToServers,
	}
	if err := checkProgram(program, body.Args); err != nil {
		return in, err
	}
	spec := v1alpha1.MinecraftServerSpec{Program: program}
	if err := applyServerSpecPatch(&spec, ServerSpecPatch{Args: &body.Args, Env: &body.Env, ExtraPorts: &body.ExtraPorts}); err != nil {
		return in, err
	}
	if err := a.checkChosenNode(ctx, body.NodeName); err != nil {
		return in, err
	}
	var limits *resourceRequest
	if body.CPU != "" {
		limits = &resourceRequest{CPU: body.CPU}
	}
	_, resources, err := resolveResources(body.Memory, limits, minProgramMemory)
	if err != nil {
		return in, err
	}
	storage, err := parseStorageSize(body.Storage)
	if err != nil {
		return in, err
	}
	image, err := a.pinProgramImage(ctx, body.Image)
	if err != nil {
		return in, err
	}
	return CreateServerInput{
		NodeName: body.NodeName, DisplayName: displayName, Image: image, Resources: resources, StorageSize: storage,
		Program: program, Args: spec.Args, Env: spec.Env, ExtraPorts: spec.ExtraPorts, AutostartPolicy: v1alpha1.AutostartOwnerOnly,
	}, nil
}

type patchProgramRequest struct {
	Image         *string                  `json:"image,omitempty"`
	CommandLine   *string                  `json:"commandLine,omitempty"`
	Args          *[]string                `json:"args,omitempty"`
	RunAs         *string                  `json:"runAs,omitempty"`
	Mounts        *[]v1alpha1.ProgramMount `json:"mounts,omitempty"`
	OpenToServers *bool                    `json:"openToServers,omitempty"`
}

// programPatch works out the change against info, which is what the cluster runs now.
func (a *API) programPatch(ctx context.Context, body *patchProgramRequest, info *ServerInfo) (ServerSpecPatch, error) {
	next := info.Program.DeepCopy()
	if body.CommandLine != nil {
		next.CommandLine = strings.TrimSpace(*body.CommandLine)
	}
	if body.RunAs != nil {
		next.RunAs = *body.RunAs
	}
	if body.Mounts != nil {
		next.Mounts = *body.Mounts
	}
	if body.OpenToServers != nil {
		next.OpenToServers = *body.OpenToServers
	}
	patch, args := ServerSpecPatch{}, []string{}
	if body.Args != nil {
		args = *body.Args
	}
	if err := checkProgram(next, args); err != nil {
		return patch, err
	}
	// A command of its own ends the use of the arguments stored for the image's command.
	if body.Args != nil || next.CommandLine != "" {
		patch.Args = &args
	}
	if !equality.Semantic.DeepEqual(next, info.Program) {
		patch.Program, patch.ProgramBase = next, info.Program
	}
	if body.Image != nil {
		image, err := a.pinProgramImage(ctx, *body.Image)
		if err != nil {
			return patch, err
		}
		patch.Image, patch.SoftwareBase = &image, softwareOf(info)
	}
	return patch, nil
}

func (a *API) handlePatchProgram(w http.ResponseWriter, r *http.Request) {
	rec, _, ok := a.authorizeServer(w, r, ActionManage)
	if !ok {
		return
	}
	info, err := a.Cluster.GetServer(r.Context(), rec.Name)
	if err == nil && info.Program == nil {
		err = ErrNotFound
	}
	if err != nil {
		writeLookupError(w, r, err)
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
	patch, err := a.programPatch(r.Context(), &body, info)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if err := a.Cluster.PatchServerSpec(r.Context(), rec.Name, patch); err != nil {
		writeLookupError(w, r, err)
		return
	}
	program, image := info.Program, info.Image
	if patch.Program != nil {
		program = patch.Program
	}
	if patch.Image != nil {
		image = *patch.Image
	}
	a.auditDetail(r, "program.update", rec.Name, map[string]any{"image": image, "runAs": program.RunAs, "mounts": program.Mounts, "openToServers": program.OpenToServers})
	writeJSON(w, http.StatusOK, map[string]any{"name": rec.Name, "program": program, "image": image})
}
