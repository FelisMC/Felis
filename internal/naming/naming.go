// Package naming enforces server name and hostname rules; the root domain always comes from config.
package naming

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	serverNameRE = regexp.MustCompile(`^[a-z0-9-]{3,32}$`)
)

var reserved = map[string]struct{}{
	"login":    {},
	"lobby":    {},
	"admin":    {},
	"panel":    {},
	"console":  {},
	"api":      {},
	"felis":    {},
	"velocity": {},
	"registry": {},
	"internal": {},
	"www":      {},
}

// System server names are reserved from users but still creatable by the platform.
const (
	// SystemLoginServer is the always-on login gate: the only fallback for a stopped backend, never a route past authentication.
	SystemLoginServer = "login"
	// SystemLobbyServer is the post-login hub; never use it as a fallback, which would bypass the login gate.
	SystemLobbyServer    = "lobby"
	ExperienceConfigFile = "felis-experience.json"
)

// IsSystemServer names servers staff may manage but no player-facing route may create or claim.
func IsSystemServer(name string) bool {
	return name == SystemLoginServer || name == SystemLobbyServer
}

// Names the internal API token Secret; the Helm chart provisions it and felis setup replicates it.
const (
	ServiceTokenSecretName = "felis-service-token"
	ServiceTokenSecretKey  = "token"
	// Only the login Pod receives LimboTokenSecretName.
	LimboTokenSecretName = "felis-limbo-token"
	BuildTokenSecretName = "felis-build-token"
	OpsTokenSecretName   = "felis-ops-token"
	ModTokenSecretName   = "felis-mod-token"
	// Env var carrying the internal API base URL into pods; both sides must name the same address.
	EnvAPIBaseURL = "FELIS_API_BASE_URL"
)

// Registry write Secrets, provisioned by the Helm chart.
const (
	RegistryAuthSecretName  = "felis-registry-auth"
	RegistryPushSecretName  = "felis-registry-push"
	RegistryPushUsernameKey = "username"
	RegistryPushPasswordKey = "password"
)

// Velocity modern-forwarding HMAC key that backends use to trust the player UUID; legacy forwarding has no key and fails open.
const (
	ForwardingSecretName = "felis-forwarding-secret"
	ForwardingSecretKey  = "secret"
)

// ValidateServerName applies the name format rule and the reserved-name list.
func ValidateServerName(name string) error {
	if err := ValidateSystemServerName(name); err != nil {
		return err
	}
	if _, ok := reserved[name]; ok {
		return fmt.Errorf("naming: server name %q is reserved", name)
	}
	return nil
}

// platformPrefix starts the names of the platform's own volumes, Secrets and Services.
const platformPrefix = "felis-"

// ValidateNewServerName also refuses platform names that an existing server may already hold.
func ValidateNewServerName(name string) error {
	if err := ValidateServerName(name); err != nil {
		return err
	}
	if name+"." == TunnelAdminHostPrefix || strings.HasPrefix(name, platformPrefix) {
		return fmt.Errorf("naming: server name %q is reserved", name)
	}
	return nil
}

// ValidateSystemServerName checks the format but skips the reserved-name list; only the setup provisioner calls it directly.
func ValidateSystemServerName(name string) error {
	if !serverNameRE.MatchString(name) {
		return fmt.Errorf("naming: invalid server name %q: must match ^[a-z0-9-]{3,32}$", name)
	}
	if strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
		return fmt.Errorf("naming: server name %q must not start or end with '-'", name)
	}
	if strings.HasSuffix(name, "-hl") {
		return fmt.Errorf("naming: server name %q uses reserved suffix '-hl'", name)
	}
	return nil
}

const zeroWidthJoiner = 0x200D

const MaxDisplayName = 64

// CleanDisplayName applies CleanLabel with the limit of a server's display name.
func CleanDisplayName(s string) (string, error) { return CleanLabel(s, MaxDisplayName) }

// CleanLabel trims a display name and rejects control, line-break and invisible format characters; zero-width joiners stay for emoji.
func CleanLabel(s string, limit int) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n > limit {
		return "", fmt.Errorf("naming: display name has %d characters, at most %d are allowed", n, limit)
	}
	for _, r := range s {
		if r == utf8.RuneError || !unicode.IsGraphic(r) && r != zeroWidthJoiner {
			return "", fmt.Errorf("naming: display name contains %U, which is not a visible character", r)
		}
	}
	return s, nil
}

// worldVolumeName must match operator.dataVolumeName: the world PVC is "world-<name>-0"; keep the two in sync.
const worldVolumeName = "world"

// GameUID and GameGID own every world file; 1000 is the uid the eclipse-temurin images reserve for their unprivileged user.
const (
	GameUID int64 = 1000
	GameGID int64 = 1000
)

// WorldPVCName returns the world PVC name for a server: "world-<name>-0" for the sole replica.
func WorldPVCName(server string) string {
	return worldVolumeName + "-" + server + "-0"
}

const RconSecretKey = "password"

// RconSecretName returns the per-server RCON Secret name; each server has its own password because RCON grants full command authority.
func RconSecretName(server string) string {
	return server + "-rcon"
}

func Hostname(subdomain, rootDomain string) (string, error) {
	if err := ValidateServerName(subdomain); err != nil {
		return "", err
	}
	if rootDomain == "" {
		return "", fmt.Errorf("naming: root domain is empty")
	}
	return subdomain + "." + rootDomain, nil
}

// PasskeyDomain returns the domain passkeys belong to: current while it covers both hosts, then panel, then rootDomain; empty without a panel host.
func PasskeyDomain(current, rootDomain, panel, admin string) (string, error) {
	if panel == "" {
		return "", nil
	}
	for _, domain := range []string{current, panel, rootDomain} {
		if domain != "" && isOrUnder(panel, domain) && isOrUnder(admin, domain) {
			return domain, nil
		}
	}
	return "", fmt.Errorf("the admin console hostname %s must be the player console hostname %s, a name under it such as op.%s, or a name that shares the root domain with it: passkeys cannot be registered or used on any other name", admin, panel, panel)
}

func isOrUnder(host, domain string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	d := strings.ToLower(strings.TrimSuffix(domain, "."))
	return h == d || strings.HasSuffix(h, "."+d)
}

// The default player and admin console hostnames under the root domain; the panel offers TunnelAdminHostPrefix behind a Cloudflare Tunnel, whose free certificate covers one subdomain level.
const (
	PanelHostPrefix       = "console."
	AdminHostPrefix       = "op.console."
	TunnelAdminHostPrefix = "op-console."
)

// ConsoleHosts fills unset player and admin console hostnames with their defaults under rootDomain.
func ConsoleHosts(rootDomain, panel, admin string) (string, string) {
	if panel == "" && rootDomain != "" {
		panel = PanelHostPrefix + rootDomain
	}
	if admin == "" && rootDomain != "" {
		admin = AdminHostPrefix + rootDomain
	}
	return panel, admin
}

// MovedConsoleHosts returns the console hostnames once the root domain becomes newRoot: unset and default names follow it, hand-set names stay.
func MovedConsoleHosts(rootDomain, panel, admin, newRoot string) (string, string) {
	panel, admin = ConsoleHosts(rootDomain, panel, admin)
	if panel == "" || panel == PanelHostPrefix+rootDomain {
		panel = PanelHostPrefix + newRoot
	}
	switch admin {
	case "", AdminHostPrefix + rootDomain:
		admin = AdminHostPrefix + newRoot
	case TunnelAdminHostPrefix + rootDomain:
		admin = TunnelAdminHostPrefix + newRoot
	}
	return panel, admin
}

// CallerToken ties an internal caller to its token Secret, the env var that holds the token, and the namespace the Secret must be replicated into.
type CallerToken struct {
	Caller string
	Secret string
	APIEnv string
	// Replica names where the caller's pods run: "minecraft" or "build".
	Replica string
}

// CallerTokens lists every internal caller with its own token; felis-api refuses to start when two share a value.
var CallerTokens = []CallerToken{
	{Caller: "velocity", Secret: ServiceTokenSecretName, APIEnv: "FELIS_SERVICE_TOKEN"},
	{Caller: "limbo", Secret: LimboTokenSecretName, APIEnv: "FELIS_LIMBO_TOKEN", Replica: "minecraft"},
	{Caller: "build", Secret: BuildTokenSecretName, APIEnv: "FELIS_BUILD_TOKEN", Replica: "build"},
	{Caller: "ops", Secret: OpsTokenSecretName, APIEnv: "FELIS_OPS_TOKEN"},
	{Caller: "mod", Secret: ModTokenSecretName, APIEnv: "FELIS_MOD_TOKEN"},
}
