package v1alpha1

import (
	"errors"
	"fmt"
	"net/netip"
	"path"
	"strings"
)

// ProgramKind is how a program starts.
type ProgramKind string

const (
	// ProgramFrpc runs the frp client of the platform's frp image with frpc.toml from the volume.
	ProgramFrpc ProgramKind = "frpc"
	// ProgramJar runs a jar from the volume on a Java runtime image.
	ProgramJar ProgramKind = "jar"
	// ProgramImage runs an image by its own entrypoint or by Command.
	ProgramImage ProgramKind = "image"
)

const (
	MaxProgramServers = 16
	MaxProgramCIDRs   = 16
)

// ProgramSpec turns the resource into a program: a container without players, RCON, routing or hibernation.
// +kubebuilder:validation:XValidation:rule="self.kind == 'jar' ? has(self.jar) && has(self.java) : !has(self.jar) && !has(self.java)",message="a jar program names a jar and a Java version; other programs name neither"
// +kubebuilder:validation:XValidation:rule="self.kind == 'image' || !has(self.command)",message="only an image program sets a command"
type ProgramSpec struct {
	// +kubebuilder:validation:Enum=frpc;jar;image
	Kind ProgramKind `json:"kind"`
	// Java is the major version of the runtime image a jar program runs on.
	// +kubebuilder:validation:Enum=8;17;21;25
	Java int32 `json:"java,omitempty"`
	// Jar is the program's jar, relative to its directory.
	// +kubebuilder:validation:MaxLength=255
	Jar string `json:"jar,omitempty"`
	// Command replaces the image's entrypoint.
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=4096
	Command []string     `json:"command,omitempty"`
	Reach   ProgramReach `json:"reach,omitempty"`
}

// ProgramReach lists what a program may connect to besides the public internet.
type ProgramReach struct {
	// GameEntry admits the port players join through.
	GameEntry bool `json:"gameEntry,omitempty"`
	// Servers admits the extra ports of these servers, never their game port, which trusts the identity it is told.
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=63
	// +listType=set
	Servers []string `json:"servers,omitempty"`
	// CIDRs admits private networks; node and Pod addresses inside them stay closed.
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=43
	// +listType=set
	CIDRs []string `json:"cidrs,omitempty"`
}

// IsProgram reports a resource that runs a program instead of a game server.
func (s *MinecraftServer) IsProgram() bool { return s.Spec.Program != nil }

var lanRanges = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
}

// ParseLANPrefix accepts an address or CIDR inside a private range and returns it in canonical form.
func ParseLANPrefix(raw string) (netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	prefix, err := netip.ParsePrefix(raw)
	if err != nil {
		addr, addrErr := netip.ParseAddr(raw)
		if addrErr != nil || addr.Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("%q is not an address or CIDR", raw)
		}
		prefix = netip.PrefixFrom(addr, addr.BitLen())
	}
	prefix = prefix.Masked()
	for _, lan := range lanRanges {
		if lan.Bits() <= prefix.Bits() && lan.Contains(prefix.Addr()) {
			return prefix, nil
		}
	}
	return netip.Prefix{}, fmt.Errorf("%q is not inside a private network range", raw)
}

// ValidateProgram checks what the CRD schema cannot express.
func ValidateProgram(p *ProgramSpec) error {
	switch p.Kind {
	case ProgramFrpc, ProgramImage:
	case ProgramJar:
		if !validProgramJar(p.Jar) {
			return errors.New("the jar must be a .jar file inside the program's directory")
		}
	default:
		return fmt.Errorf("unknown program kind %q", p.Kind)
	}
	if len(p.Reach.Servers) > MaxProgramServers || len(p.Reach.CIDRs) > MaxProgramCIDRs {
		return fmt.Errorf("a program reaches at most %d servers and %d networks", MaxProgramServers, MaxProgramCIDRs)
	}
	for _, cidr := range p.Reach.CIDRs {
		if _, err := ParseLANPrefix(cidr); err != nil {
			return err
		}
	}
	return nil
}

func validProgramJar(jar string) bool {
	return jar != "" && len(jar) <= 255 && path.Clean(jar) == jar && !path.IsAbs(jar) &&
		jar != ".." && !strings.HasPrefix(jar, "../") && strings.HasSuffix(strings.ToLower(jar), ".jar") &&
		!strings.ContainsFunc(jar, func(r rune) bool { return r < ' ' || r == 0x7f })
}
