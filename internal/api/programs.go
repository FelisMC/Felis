package api

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/build"
	"felis.lolicon.best/internal/imagepin"
	"felis.lolicon.best/internal/naming"
	"k8s.io/apimachinery/pkg/api/resource"
)

// minProgramMemory is enough for the frp client.
var minProgramMemory = resource.MustParse("64Mi")

var (
	errNotForPrograms = newError(http.StatusConflict, "not_for_programs", "this works on game servers only, and the name belongs to a program")
	errGameSetting    = newError(http.StatusBadRequest, "not_for_programs",
		"a program has no such setting; change its image, jar or reach with PATCH /api/v1/programs/{name}")
	errProgramStaffOnly = newError(http.StatusForbidden, "program_staff_only", "only an administrator may run a program from an image or change its command")
	errReachStaffOnly   = newError(http.StatusForbidden, "reach_staff_only",
		"only an administrator may let a program connect to the game entry or a private network")
)

// The parts of a server's API that a program has too; every other part refuses programs.
var (
	programAreas = []string{
		"wake", "stop", "kill", "emergency-stop", "restart", "status", "usage", "startup-settings", "console",
		"assignment", "protection", "collaborators", "retirement", "tags", "schedules", "migrations",
		"jobs", "backup", "backups", "restore-backup", "world", "exports", "file", "files",
	}
	internalProgramAreas = []string{"status", "backup", "restore"}
)

func refusesPrograms(rt apiRoute) bool {
	areas := programAreas
	rest, ok := strings.CutPrefix(rt.Pattern, "/api/v1/servers/{name}/")
	if !ok {
		areas = internalProgramAreas
		rest, ok = strings.CutPrefix(rt.Pattern, "/api/v1/internal/servers/{name}/")
	}
	area, _, _ := strings.Cut(rest, "/")
	return ok && !slices.Contains(areas, area)
}

// gamesOnly leaves a failed lookup to next, which reports it in its own way.
func (a *API) gamesOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if info, err := a.Cluster.GetServer(r.Context(), r.PathValue("name")); err == nil && info.Program != nil {
			writeError(w, r, errNotForPrograms)
			return
		}
		next(w, r)
	}
}

func (a *API) gameServers(ctx context.Context) ([]ServerInfo, error) {
	servers, err := a.Cluster.ListServers(ctx)
	return slices.DeleteFunc(slices.Clone(servers), func(s ServerInfo) bool { return s.Program != nil }), err
}

func badProgram(err error) error {
	return newError(http.StatusBadRequest, "bad_program", "%v", err)
}

// normalizeReach sorts what a request asks for, so that equal requests compare equal.
func normalizeReach(in v1alpha1.ProgramReach) (v1alpha1.ProgramReach, error) {
	out := v1alpha1.ProgramReach{GameEntry: in.GameEntry, Servers: slices.Clone(in.Servers)}
	for _, raw := range in.CIDRs {
		lan, err := v1alpha1.ParseLANPrefix(raw)
		if err != nil {
			return out, badProgram(err)
		}
		out.CIDRs = append(out.CIDRs, lan.String())
	}
	slices.Sort(out.Servers)
	slices.Sort(out.CIDRs)
	out.Servers, out.CIDRs = slices.Compact(out.Servers), slices.Compact(out.CIDRs)
	return out, nil
}

// lanGranted reports whether one of the granted networks holds all of cidr.
func lanGranted(granted []string, cidr string) bool {
	want, err := netip.ParsePrefix(cidr)
	return err == nil && slices.ContainsFunc(granted, func(raw string) bool {
		have, err := netip.ParsePrefix(raw)
		return err == nil && have.Bits() <= want.Bits() && have.Contains(want.Addr())
	})
}

// authorizeReach lets anyone who manages the program keep what it already reaches, and checks everything else against the caller.
func (a *API) authorizeReach(ctx context.Context, p *Principal, current, want v1alpha1.ProgramReach) error {
	for _, server := range want.Servers {
		if slices.Contains(current.Servers, server) {
			continue
		}
		if err := a.authorizeReachServer(ctx, p, server); err != nil {
			return err
		}
	}
	if p.IsAdmin() {
		return nil
	}
	if want.GameEntry && !current.GameEntry {
		return errReachStaffOnly
	}
	for _, cidr := range want.CIDRs {
		if !lanGranted(current.CIDRs, cidr) {
			return errReachStaffOnly
		}
	}
	return nil
}

func (a *API) authorizeReachServer(ctx context.Context, p *Principal, server string) error {
	if err := naming.ValidateServerName(server); err != nil {
		return newError(http.StatusBadRequest, "bad_name", "invalid server name: %v", err)
	}
	rec, err := a.Repo.ServerByName(ctx, server)
	if errors.Is(err, ErrNotFound) {
		return newError(http.StatusBadRequest, "reach_unknown_server", "there is no server named %q", server)
	}
	if err != nil {
		return err
	}
	allowed, _, err := a.checkServerAccess(ctx, p, server, rec, ActionManage)
	switch {
	case err != nil:
		return err
	case !allowed:
		return newError(http.StatusForbidden, "reach_foreign_server", "a program may connect only to servers you manage; %q is not one of them", server)
	case rec.Program:
		return errNotForPrograms
	}
	return nil
}

// programImage resolves what the program runs on; requested is the image of an image program, and current what it runs now.
func (a *API) programImage(ctx context.Context, program *v1alpha1.ProgramSpec, requested, current string) (string, error) {
	switch program.Kind {
	case v1alpha1.ProgramFrpc:
		if a.RuntimeRegistry == "" {
			return "", errSoftwareUnavailable
		}
		return a.pinMirrored(ctx, build.FrpcImageRef(a.RuntimeRegistry), "the frp client", current)
	case v1alpha1.ProgramJar:
		return a.pinRuntime(ctx, int(program.Java), current)
	case v1alpha1.ProgramImage:
		if requested = cmp.Or(strings.TrimSpace(requested), current); requested == current && current != "" {
			return current, nil
		}
		return a.pinProgramImage(ctx, requested)
	default:
		return "", newError(http.StatusBadRequest, "bad_program", "unknown program kind %q", program.Kind)
	}
}

// pinProgramImage needs no whitelist, because only administrators choose these images.
func (a *API) pinProgramImage(ctx context.Context, ref string) (string, error) {
	if err := build.ValidateImageRef(ref); err != nil {
		return "", badProgram(err)
	}
	if strings.HasSuffix(ref, ":*") {
		return "", newError(http.StatusBadRequest, "bad_program", "name one tag of the image instead of all of them")
	}
	if a.Images == nil {
		return ref, nil
	}
	pinned, err := a.Images.Pin(ctx, ref)
	switch {
	case errors.Is(err, imagepin.ErrNotFound):
		return "", newError(http.StatusBadRequest, "image_not_in_registry", "the registry does not hold the image %q", ref)
	case err != nil:
		return "", newError(http.StatusServiceUnavailable, "registry_unavailable", "could not look up the image %q: %v", ref, err)
	}
	return pinned, nil
}
