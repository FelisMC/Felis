package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"felis.lolicon.best/internal/build"
	"felis.lolicon.best/internal/imagepin"
	"k8s.io/apimachinery/pkg/api/resource"
)

// minProgramMemory is enough for the frp client.
var minProgramMemory = resource.MustParse("64Mi")

var (
	errNotForPrograms = newError(http.StatusConflict, "not_for_programs", "this works on game servers only, and the name belongs to a program")
	errGameSetting    = newError(http.StatusBadRequest, "not_for_programs",
		"a program has no such setting; change its image, command, arguments, user or mounts with PATCH /api/v1/programs/{name}")
)

// The parts of a server's API that a program has too; every other part refuses programs.
var (
	programAreas = []string{
		"wake", "stop", "kill", "emergency-stop", "restart", "status", "usage", "startup-settings", "console",
		"protection", "retirement", "tags", "schedules", "migrations",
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

// gamesOnly tells only staff and the platform itself that a name belongs to a program, and leaves reporting a failed lookup to next.
func (a *API) gamesOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		info, err := a.Cluster.GetServer(r.Context(), r.PathValue("name"))
		p := principalFromContext(r.Context())
		switch {
		case err != nil || info.Program == nil:
			next(w, r)
		case p != nil && !p.IsAdmin():
			writeLookupError(w, r, ErrNotFound)
		default:
			writeError(w, r, errNotForPrograms)
		}
	}
}

func (a *API) gameServers(ctx context.Context) ([]ServerInfo, error) {
	servers, err := a.Cluster.ListServers(ctx)
	return slices.DeleteFunc(slices.Clone(servers), func(s ServerInfo) bool { return s.Program != nil }), err
}

func badProgram(err error) error {
	return newError(http.StatusBadRequest, "bad_program", "%v", err)
}

// fullImageName completes a short name such as nginx:1.29 or grafana/grafana the way docker pull does.
func fullImageName(ref string) string {
	host, _, hasPath := strings.Cut(ref, "/")
	switch {
	case ref == "":
		return ""
	case !hasPath:
		return "docker.io/library/" + ref
	case !strings.ContainsAny(host, ".:") && host != "localhost":
		return "docker.io/" + ref
	}
	return ref
}

// pinProgramImage needs no whitelist, because only administrators choose these images.
func (a *API) pinProgramImage(ctx context.Context, ref string) (string, error) {
	ref = fullImageName(strings.TrimSpace(ref))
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
