package v1alpha1

import (
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
)

const (
	MaxProgramCommand = 8192
	MaxProgramMounts  = 16
	maxProgramPath    = 255
	// programDir is where the container always sees the program's directory.
	programDir = "/data"
)

// ProgramSpec turns the resource into a program: a container without players, RCON, routing or hibernation.
type ProgramSpec struct {
	// CommandLine runs through /bin/sh in the program's directory; empty runs the image's own command with spec.args.
	// +kubebuilder:validation:MaxLength=8192
	CommandLine string `json:"commandLine,omitempty"`
	// RunAs is the container's user as uid or uid:gid; empty is root.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,9}(:[0-9]{1,9})?$`
	RunAs string `json:"runAs,omitempty"`
	// Mounts show parts of the program's directory at further paths of the container.
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=path
	Mounts []ProgramMount `json:"mounts,omitempty"`
	// OpenToServers lets game servers connect to every port of the program.
	OpenToServers bool `json:"openToServers,omitempty"`
}

// ProgramMount shows Source, relative to the program's directory, at Path; a Source that does not exist becomes a folder.
type ProgramMount struct {
	// +kubebuilder:validation:MaxLength=255
	Path string `json:"path"`
	// +kubebuilder:validation:MaxLength=255
	Source string `json:"source"`
}

// IsProgram reports a resource that runs a program instead of a game server.
func (s *MinecraftServer) IsProgram() bool { return s.Spec.Program != nil }

// User returns the uid and gid of RunAs; a missing gid is the uid.
func (p *ProgramSpec) User() (uid, gid int64, err error) {
	if p.RunAs == "" {
		return 0, 0, nil
	}
	user, group, paired := strings.Cut(p.RunAs, ":")
	if !paired {
		group = user
	}
	parsed := [2]uint64{}
	for i, id := range [2]string{user, group} {
		if parsed[i], err = strconv.ParseUint(id, 10, 31); err != nil {
			return 0, 0, fmt.Errorf("the user must be a number such as 1000, or two such as 1000:1000, and %q is neither", p.RunAs)
		}
	}
	return int64(parsed[0]), int64(parsed[1]), nil
}

// ValidateProgram checks what the CRD schema cannot express.
func ValidateProgram(p *ProgramSpec) error {
	if len(p.CommandLine) > MaxProgramCommand || strings.ContainsRune(p.CommandLine, 0) {
		return fmt.Errorf("the start command has at most %d bytes", MaxProgramCommand)
	}
	if _, _, err := p.User(); err != nil {
		return err
	}
	if len(p.Mounts) > MaxProgramMounts {
		return fmt.Errorf("a program has at most %d mounts", MaxProgramMounts)
	}
	seen := make(map[string]bool, len(p.Mounts))
	for _, m := range p.Mounts {
		if err := m.validate(); err != nil {
			return err
		}
		if seen[m.Path] {
			return fmt.Errorf("two mounts share the path %q", m.Path)
		}
		seen[m.Path] = true
	}
	return nil
}

func (m ProgramMount) validate() error {
	clean := func(p string) bool {
		return p != "" && len(p) <= maxProgramPath && path.Clean(p) == p &&
			!strings.ContainsFunc(p, func(r rune) bool { return r < ' ' || r == 0x7f || r == ':' || r == '\\' })
	}
	switch {
	case !clean(m.Path) || !path.IsAbs(m.Path):
		return fmt.Errorf("the container path %q must be absolute, such as /etc/nginx/conf.d", m.Path)
	case m.Path == "/" || m.Path == programDir:
		return fmt.Errorf("nothing can be mounted at %s", m.Path)
	case !clean(m.Source) || path.IsAbs(m.Source) || m.Source == ".":
		return errors.New("a mount needs a path inside the program's files, such as conf.d")
	case m.Source == ".." || strings.HasPrefix(m.Source, "../"):
		return errors.New("a mount cannot lead out of the program's files")
	}
	return nil
}
