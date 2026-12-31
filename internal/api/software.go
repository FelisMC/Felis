package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/build"
	"felis.lolicon.best/internal/software"
)

type SoftwareCatalog interface {
	Versions(ctx context.Context, t software.Type) ([]software.Version, error)
	Builds(ctx context.Context, t software.Type, mc string) ([]software.Build, error)
	RequiredJava(ctx context.Context, t software.Type, mc string) (int, error)
	ForwardingFor(ctx context.Context, s software.Spec) (string, error)
}

var errSoftwareUnavailable = newError(http.StatusServiceUnavailable, "software_unavailable",
	"server software is not configured on this install")

type softwareRequest struct {
	Type             string `json:"type"`
	MinecraftVersion string `json:"minecraftVersion,omitempty"`
	// empty selects the recommended build
	Build string `json:"build,omitempty"`
	// zero selects the required Java runtime
	Java int    `json:"java,omitempty"`
	Jar  string `json:"jar,omitempty"`
}

func softwareError(err error) error {
	var nf *software.NotFoundError
	switch {
	case errors.As(err, &nf):
		return newError(http.StatusBadRequest, "software_not_found", "%v", err)
	case errors.Is(err, software.ErrInvalid):
		return newError(http.StatusBadRequest, "bad_software", "%v", err)
	default:
		return newError(http.StatusBadGateway, "software_metadata_unavailable",
			"the server software's download site could not be reached: %v", err)
	}
}

func selectJavaRuntime(reqJava, required int, mcVersion string) (int, error) {
	runtime, err := software.RuntimeFor(required)
	if err != nil {
		return 0, newError(http.StatusBadRequest, "java_unavailable", "%v", err)
	}
	if reqJava == 0 {
		return runtime, nil
	}
	if !software.ValidRuntime(reqJava) {
		return 0, newError(http.StatusBadRequest, "bad_software", "java must be one of %v", software.Runtimes)
	}
	if reqJava < required {
		return 0, newError(http.StatusBadRequest, "java_too_old", "Minecraft %s needs Java %d or newer", mcVersion, required)
	}
	return reqJava, nil
}

func (a *API) resolveManagedSoftware(ctx context.Context, req softwareRequest, s software.Spec) (software.Spec, error) {
	vs, err := a.Software.Versions(ctx, s.Type)
	if err != nil {
		return software.Spec{}, softwareError(err)
	}
	if !slices.ContainsFunc(vs, func(v software.Version) bool { return v.ID == s.MinecraftVersion }) {
		return software.Spec{}, newError(http.StatusBadRequest, "software_not_found", "%s does not offer Minecraft %q", s.Type, s.MinecraftVersion)
	}
	if s.Type.HasBuilds() {
		builds, err := a.Software.Builds(ctx, s.Type, s.MinecraftVersion)
		if err != nil {
			return software.Spec{}, softwareError(err)
		}
		if s.Build == "" {
			s.Build = recommendedBuild(builds)
		} else if !slices.ContainsFunc(builds, func(b software.Build) bool { return b.ID == s.Build }) {
			return software.Spec{}, newError(http.StatusBadRequest, "software_not_found",
				"%s has no build %q for Minecraft %s", s.Type, s.Build, s.MinecraftVersion)
		}
	}
	required, err := a.Software.RequiredJava(ctx, s.Type, s.MinecraftVersion)
	if err != nil {
		return software.Spec{}, softwareError(err)
	}
	if s.Java, err = selectJavaRuntime(req.Java, required, s.MinecraftVersion); err != nil {
		return software.Spec{}, err
	}
	if s.Forwarding, err = a.Software.ForwardingFor(ctx, s); err != nil {
		return software.Spec{}, softwareError(err)
	}
	if err := s.Validate(); err != nil {
		return software.Spec{}, softwareError(err)
	}
	return s, nil
}

func (a *API) pinRuntime(ctx context.Context, java int, currentImage string) (string, error) {
	ref := build.RuntimeImageRef(a.RuntimeRegistry, java)
	if ref == "" {
		return "", errSoftwareUnavailable
	}
	return a.pinMirrored(ctx, ref, fmt.Sprintf("the Java %d runtime", java), currentImage)
}

// pinMirrored keeps currentImage when it is the same image and the registry cannot be asked for a newer one.
func (a *API) pinMirrored(ctx context.Context, ref, what, currentImage string) (string, error) {
	image, err := a.pinImage(ctx, ref)
	var apiErr *apiError
	if !errors.As(err, &apiErr) {
		return image, err
	}
	switch {
	case apiErr.code == "registry_unavailable" && strings.HasPrefix(currentImage, ref+"@"):
		return currentImage, nil
	case apiErr.code == "image_not_in_registry":
		return "", newError(http.StatusServiceUnavailable, "runtime_unavailable",
			"%s has not been copied into the platform registry yet; the first copy after installation takes a few minutes, and if it persists, run `sudo felis mirror-build-tools` on the host", what)
	}
	return "", err
}

func (a *API) resolveSoftware(ctx context.Context, req softwareRequest, currentImage string) (*v1alpha1.SoftwareSpec, string, error) {
	if a.Software == nil || a.RuntimeRegistry == "" {
		return nil, "", errSoftwareUnavailable
	}
	t := software.Type(req.Type)
	if !t.Valid() {
		return nil, "", newError(http.StatusBadRequest, "bad_software", "unknown server software %q", req.Type)
	}
	s := software.Spec{Type: t, MinecraftVersion: req.MinecraftVersion, Build: req.Build, Jar: req.Jar}
	if t == software.Custom {
		s.Java = req.Java
		if s.Java == 0 {
			s.Java = 21
		}
		s.Forwarding = software.ForwardingNone
		if err := s.Validate(); err != nil {
			return nil, "", softwareError(err)
		}
	} else {
		var err error
		if s, err = a.resolveManagedSoftware(ctx, req, s); err != nil {
			return nil, "", err
		}
	}
	image, err := a.pinRuntime(ctx, s.Java, currentImage)
	if err != nil {
		return nil, "", err
	}
	return &v1alpha1.SoftwareSpec{
		Type: string(s.Type), MinecraftVersion: s.MinecraftVersion, Build: s.Build,
		Java: int32(s.Java), Jar: s.Jar, Forwarding: s.Forwarding,
	}, image, nil
}

func recommendedBuild(builds []software.Build) string {
	for _, b := range builds {
		if b.Recommended {
			return b.ID
		}
	}
	if len(builds) > 0 {
		return builds[0].ID
	}
	return ""
}

type softwareTypeView struct {
	Type   software.Type `json:"type"`
	Builds bool          `json:"builds"`
}

func (a *API) handleSoftwareCatalog(w http.ResponseWriter, r *http.Request) {
	if a.Software == nil {
		writeError(w, r, errSoftwareUnavailable)
		return
	}
	types := make([]softwareTypeView, 0, len(software.Types))
	for _, t := range software.Types {
		types = append(types, softwareTypeView{Type: t, Builds: t.HasBuilds()})
	}
	writeJSON(w, http.StatusOK, map[string]any{"types": types, "runtimes": software.Runtimes})
}

func (a *API) handleSoftwareVersions(w http.ResponseWriter, r *http.Request) {
	if a.Software == nil {
		writeError(w, r, errSoftwareUnavailable)
		return
	}
	t := software.Type(r.PathValue("type"))
	if !t.Valid() || t == software.Custom {
		writeError(w, r, newError(http.StatusNotFound, "not_found", "no versions for %q", t))
		return
	}
	vs, err := a.Software.Versions(r.Context(), t)
	if err != nil {
		writeError(w, r, softwareError(err))
		return
	}
	if vs == nil {
		vs = []software.Version{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": vs})
}

func (a *API) handleSoftwareVersion(w http.ResponseWriter, r *http.Request) {
	if a.Software == nil {
		writeError(w, r, errSoftwareUnavailable)
		return
	}
	t := software.Type(r.PathValue("type"))
	mc := r.PathValue("version")
	if !t.Valid() || t == software.Custom {
		writeError(w, r, newError(http.StatusNotFound, "not_found", "no versions for %q", t))
		return
	}
	ctx := r.Context()
	vs, err := a.Software.Versions(ctx, t)
	if err != nil {
		writeError(w, r, softwareError(err))
		return
	}
	if !slices.ContainsFunc(vs, func(v software.Version) bool { return v.ID == mc }) {
		writeError(w, r, newError(http.StatusNotFound, "software_not_found", "%s does not offer Minecraft %q", t, mc))
		return
	}
	builds := []software.Build{}
	if t.HasBuilds() {
		if builds, err = a.Software.Builds(ctx, t, mc); err != nil {
			writeError(w, r, softwareError(err))
			return
		}
	}
	required, err := a.Software.RequiredJava(ctx, t, mc)
	if err != nil {
		writeError(w, r, softwareError(err))
		return
	}
	runtime, rerr := software.RuntimeFor(required)
	fwd, err := a.Software.ForwardingFor(ctx, software.Spec{Type: t, MinecraftVersion: mc})
	if err != nil {
		writeError(w, r, softwareError(err))
		return
	}
	view := map[string]any{
		"version":      mc,
		"requiredJava": required,
		"builds":       builds,
		"forwarding":   fwd,
	}
	if rerr == nil {
		view["java"] = runtime
	}
	writeJSON(w, http.StatusOK, view)
}
