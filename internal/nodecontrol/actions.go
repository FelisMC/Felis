package nodecontrol

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/config"
)

// Action names the task a node or host operation runs.
type Action string

const (
	ActionFence          Action = "fence"
	ActionUnfence        Action = "unfence"
	ActionEnableHA       Action = "enable-ha"
	ActionJoin           Action = "join"
	ActionApprove        Action = "approve"
	ActionUpgrade        Action = "upgrade"
	ActionJoinController Action = "join-controller"
	ActionEnable         Action = "enable"

	ActionDBBackup  Action = "db-backup"
	ActionDBVerify  Action = "db-verify"
	ActionDBDelete  Action = "db-delete"
	ActionDBRestore Action = "db-restore"

	ActionOffsiteSync      Action = "offsite-sync"
	ActionOffsiteList      Action = "offsite-list"
	ActionOffsiteCheckKey  Action = "offsite-check-key"
	ActionOffsiteTakeOver  Action = "offsite-take-over"
	ActionOffsiteConfigure Action = "offsite-configure"
	ActionOffsiteDisable   Action = "offsite-disable"
	ActionRestoreHost      Action = "restore-host"
	ActionBackupNow        Action = "backup-now"

	ActionRotateToken         Action = "rotate-token"
	ActionDomainCheck         Action = "domain-check"
	ActionDomainSet           Action = "domain-set"
	ActionStorageConfigure    Action = "storage-configure"
	ActionConnectionConfigure Action = "connection-configure"
	ActionServerForwarding    Action = "server-forwarding"
	ActionConverge            Action = "converge"
	ActionUpdate              Action = "update"
	ActionDoctor              Action = "doctor"
	ActionSupportBundle       Action = "support-bundle"
	ActionHostSettings        Action = "host-settings"
)

type action struct {
	// Blocking actions hold server starts and world maintenance while running.
	blocking bool
	// confirm requires ConfirmMaintenance; confirmIf restricts that requirement to selected parameters.
	confirm         bool
	confirmIf       func(Request) bool
	timeout         time.Duration
	params, secrets []string
	check           func(Request) error
}

var (
	bundlePattern  = regexp.MustCompile(`^felis-db-[0-9]{8}T[0-9]{6}Z-[a-z][a-z-]*\.tar$`)
	domainPattern  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+([a-z]{2,63}|xn--[a-z0-9-]{0,58}[a-z0-9])$`)
	serverPattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	bucketPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionPattern  = regexp.MustCompile(`^[a-zA-Z0-9-]{0,64}$`)
	prefixPattern  = regexp.MustCompile(`^[A-Za-z0-9._/-]{0,256}$`)
	xmxPattern     = regexp.MustCompile(`^[1-9][0-9]{0,4}[MG]$`)
	timePattern    = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	ifacePattern   = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,15}$`)
	printable      = regexp.MustCompile(`^[\x21\x23-\x26\x28-\x5b\x5d-\x7e]+$`)
	releasePattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]{1,40})?$`)
	commitPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	accessAudRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{8,256}$`)
	rotatableKinds = []string{"velocity", "limbo", "build", "ops", "mod", "registry", "forwarding", "db"}
)

const maxServerNames = 500

func nodeAction(check func(Request) error) action {
	return action{blocking: true, confirm: true, timeout: 45 * time.Minute, check: check}
}

var actions = map[Action]action{
	ActionFence:          nodeAction(func(r Request) error { return needNodeName(r) }),
	ActionUnfence:        nodeAction(func(r Request) error { return needNodeName(r) }),
	ActionEnableHA:       {blocking: true, confirm: true, timeout: 45 * time.Minute, params: []string{"vip", "vipInterface", "vrid"}, check: checkHA},
	ActionJoin:           nodeAction(func(r Request) error { return needWorker(r, true) }),
	ActionApprove:        nodeAction(needApproval),
	ActionUpgrade:        nodeAction(func(r Request) error { return needWorker(r, false) }),
	ActionJoinController: nodeAction(func(r Request) error { return needWorker(r, true) }),
	ActionEnable:         nodeAction(needFixedIP),

	ActionDBBackup: {timeout: 30 * time.Minute},
	ActionDBVerify: {timeout: 10 * time.Minute, params: []string{"bundle"}, check: needBundle},
	ActionDBDelete: {timeout: 5 * time.Minute, params: []string{"bundle"}, check: needBundle},
	ActionDBRestore: {blocking: true, confirm: true, timeout: 90 * time.Minute, params: []string{"bundle"},
		check: needBundle},

	ActionOffsiteSync:     {timeout: time.Minute},
	ActionOffsiteList:     {timeout: 5 * time.Minute},
	ActionOffsiteCheckKey: {timeout: 5 * time.Minute},
	ActionOffsiteTakeOver: {confirm: true, timeout: 5 * time.Minute},
	ActionOffsiteConfigure: {timeout: 10 * time.Minute, params: []string{"endpoint", "bucket", "region", "prefix", "dbKeep"},
		secrets: []string{"accessKey", "secretKey", "key"}, check: checkOffsite},
	ActionOffsiteDisable: {confirm: true, timeout: 5 * time.Minute},
	ActionRestoreHost: {blocking: true, confirm: true, timeout: 49 * time.Hour, params: []string{"bundle", "takeOver", "force"},
		check: checkRestoreHost},

	ActionBackupNow: {timeout: 6 * time.Hour, params: []string{"stop", "servers", "all"},
		confirmIf: func(r Request) bool { return r.Params["stop"] == "true" }, check: checkBackupNow},

	ActionRotateToken: {blocking: true, confirm: true, timeout: 30 * time.Minute, params: []string{"kind"},
		check: func(r Request) error { return oneOf(r.Params["kind"], rotatableKinds, "credential") }},

	ActionDomainCheck: {timeout: 5 * time.Minute},
	ActionDomainSet: {blocking: true, confirm: true, timeout: 30 * time.Minute, params: []string{"domain", "defaultServer"},
		check: func(r Request) error {
			if d := r.Params["domain"]; len(d) > 200 || !domainPattern.MatchString(d) {
				return errors.New("the domain must be a DNS name such as example.com")
			}
			if s := r.Params["defaultServer"]; s != "" && !serverPattern.MatchString(s) {
				return errors.New("invalid server name")
			}
			return nil
		}},
	ActionStorageConfigure: {confirm: true, timeout: 10 * time.Minute, params: []string{"mode", "endpoint", "bucket", "region"},
		secrets: []string{"accessKey", "secretKey"}, check: checkStorage},
	ActionConnectionConfigure: {confirm: true, timeout: 10 * time.Minute,
		params:  []string{"mode", "panelHost", "adminHost", "accessAud", "accessTeamDomain", "trustedProxies"},
		secrets: []string{"tunnelToken"}, check: checkConnection},

	// Legacy forwarding trusts identity from any reachable client, so enabling it requires confirmation.
	ActionServerForwarding: {timeout: 2 * time.Minute, params: []string{"server", "legacy"},
		confirmIf: func(r Request) bool { return r.Params["legacy"] == "true" },
		check: func(r Request) error {
			if !serverPattern.MatchString(r.Params["server"]) {
				return errors.New("invalid server name")
			}
			if v := r.Params["legacy"]; v != "true" && v != "false" {
				return errors.New("parameter \"legacy\" must be true or false")
			}
			return nil
		}},
	ActionConverge: {timeout: 10 * time.Minute, params: []string{"userRcon"},
		confirmIf: func(r Request) bool { return r.Params["userRcon"] == "true" },
		check:     func(r Request) error { return boolParam(r, "userRcon") }},
	ActionUpdate: {blocking: true, confirm: true, timeout: 90 * time.Minute, params: []string{"version", "commit", "now"},
		check: checkUpdate},
	ActionDoctor:        {timeout: 3 * time.Minute},
	ActionSupportBundle: {timeout: 10 * time.Minute, params: []string{"serverLogs"}, check: func(r Request) error { return boolParam(r, "serverLogs") }},
	ActionHostSettings: {timeout: 30 * time.Minute, params: []string{"dbBackupTime", "dbBackupKeep", "velocityXmx"},
		confirmIf: func(r Request) bool { return r.Params["velocityXmx"] != "" },
		check:     checkHostSettings},
}

func NodeAction(name Action) bool {
	switch name {
	case ActionFence, ActionUnfence, ActionEnableHA, ActionJoin, ActionApprove, ActionUpgrade, ActionJoinController, ActionEnable:
		return true
	}
	return false
}

// Blocking treats unknown actions as holding the gate.
func Blocking(name Action) bool {
	a, ok := actions[name]
	return !ok || a.blocking
}

func Timeout(name Action) time.Duration {
	if a, ok := actions[name]; ok && a.timeout > 0 {
		return a.timeout
	}
	return 45 * time.Minute
}

func (r Request) Validate() error {
	a, ok := actions[r.Action]
	if !ok {
		return errors.New("unsupported node operation")
	}
	if (a.confirm || (a.confirmIf != nil && a.confirmIf(r))) && !r.ConfirmMaintenance {
		return errors.New("maintenance impact confirmation is required")
	}
	for k, v := range r.Params {
		if !slices.Contains(a.params, k) {
			return fmt.Errorf("unsupported parameter %q", k)
		}
		limit := 4096
		if k == "servers" {
			limit = maxServerNames * 33
		}
		if len(v) > limit {
			return fmt.Errorf("parameter %q must not exceed %d bytes", k, limit)
		}
	}
	for k, v := range r.Secrets {
		if !slices.Contains(a.secrets, k) {
			return fmt.Errorf("unsupported secret %q", k)
		}
		if v != "" && (len(v) > 1024 || !printable.MatchString(v)) {
			return fmt.Errorf("secret %q must be 1 to 1024 printable characters without spaces, quotes or backslashes", k)
		}
	}
	if a.check != nil {
		if err := a.check(r); err != nil {
			return err
		}
	}
	for _, peer := range r.Peers {
		p, err := netip.ParsePrefix(peer)
		if err != nil || p.Bits() != p.Addr().BitLen() || p.Addr().IsLoopback() || p.Addr().IsMulticast() || p.Addr().IsUnspecified() {
			return errors.New("peer addresses must use exact /32 or /128 prefixes")
		}
	}
	if len(r.Peers) > 100 {
		return errors.New("too many peer addresses")
	}
	return nil
}

func needNodeName(r Request) error {
	if !validNodeName(r.Name) {
		return errors.New("invalid node name")
	}
	return nil
}

func needWorker(r Request, fixedIP bool) error {
	if !validNodeName(r.Name) || !targetPattern.MatchString(r.SSHTarget) {
		return errors.New("invalid worker name or SSH target")
	}
	if fixedIP {
		return needFixedIP(r)
	}
	return nil
}

// needApproval accepts a bare node name, which approval inside the cluster needs; the host also needs the SSH target.
func needApproval(r Request) error {
	if r.SSHTarget == "" {
		return needNodeName(r)
	}
	return needWorker(r, false)
}

func needFixedIP(r Request) error {
	if a, err := netip.ParseAddr(r.ExternalIP); err != nil || a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a.Zone() != "" {
		return errors.New("a fixed node IP is required")
	}
	return nil
}

func checkHA(r Request) error {
	vip, iface, vrid := r.Params["vip"], r.Params["vipInterface"], r.Params["vrid"]
	if vip == "" {
		if iface != "" || vrid != "" {
			return errors.New("the interface and router ID belong to a floating address")
		}
		return nil
	}
	if a, err := netip.ParseAddr(vip); err != nil || !a.Is4() || a.IsLoopback() || a.IsMulticast() || a.IsUnspecified() {
		return errors.New("the floating address must be an IPv4 address")
	}
	if iface != "" && !ifacePattern.MatchString(iface) {
		return errors.New("invalid network interface name")
	}
	if vrid != "" {
		if n, err := strconv.Atoi(vrid); err != nil || n < 1 || n > 255 {
			return errors.New("the router ID must be 1 to 255")
		}
	}
	return nil
}

func needBundle(r Request) error {
	if !bundlePattern.MatchString(r.Params["bundle"]) {
		return errors.New("name a database backup such as felis-db-20261001T033000Z-daily.tar")
	}
	return nil
}

func boolParam(r Request, keys ...string) error {
	for _, k := range keys {
		if v, ok := r.Params[k]; ok && v != "true" && v != "false" {
			return fmt.Errorf("parameter %q must be true or false", k)
		}
	}
	return nil
}

// checkUpdate takes a published release, or on a development build the full SHA of a main commit.
func checkUpdate(r Request) error {
	version, commit := r.Params["version"], r.Params["commit"]
	switch {
	case version != "" && commit != "":
		return errors.New("name a release version or a commit, not both")
	case commit != "" && !commitPattern.MatchString(commit):
		return errors.New("the commit must be a full 40-character commit SHA")
	case commit == "" && !releasePattern.MatchString(version):
		return errors.New("the version must be a published Felis release such as v0.3.0")
	}
	return boolParam(r, "now")
}

func oneOf(v string, allowed []string, what string) error {
	if !slices.Contains(allowed, v) {
		return fmt.Errorf("unsupported %s %q, expected one of: %s", what, v, strings.Join(allowed, ", "))
	}
	return nil
}

func checkEndpoint(raw string) error {
	if !strings.HasPrefix(raw, "https://") && !strings.HasPrefix(raw, "http://") || len(raw) > 512 || strings.ContainsAny(raw, " \"'\\\n") {
		return errors.New("the endpoint must be an http(s) URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("the endpoint must be an http(s) URL")
	}
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("the endpoint is http(s)://host[:port] with no path; the bucket goes in its own field")
	}
	return nil
}

func checkOffsite(r Request) error {
	p := r.Params
	if err := checkEndpoint(p["endpoint"]); err != nil {
		return err
	}
	if !bucketPattern.MatchString(p["bucket"]) {
		return errors.New("invalid bucket name")
	}
	if !regionPattern.MatchString(p["region"]) || !prefixPattern.MatchString(p["prefix"]) || strings.Contains(p["prefix"], "..") {
		return errors.New("invalid region or key prefix")
	}
	if v := p["dbKeep"]; v != "" {
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 1000 {
			return errors.New("the number of database bundles kept must be 1 to 1000")
		}
	}
	return nil
}

func checkRestoreHost(r Request) error {
	if b := r.Params["bundle"]; b != "" && !bundlePattern.MatchString(b) {
		return errors.New("name a database backup such as felis-db-20261001T033000Z-daily.tar")
	}
	return boolParam(r, "takeOver", "force")
}

func checkBackupNow(r Request) error {
	if err := boolParam(r, "stop", "all"); err != nil {
		return err
	}
	servers, all := r.Params["servers"], r.Params["all"] == "true"
	if (servers != "") == all {
		return errors.New(`name the servers to back up in "servers", or set "all" to "true"`)
	}
	if all {
		return nil
	}
	names := strings.Split(servers, ",")
	if len(names) > maxServerNames {
		return fmt.Errorf("name at most %d servers, or set \"all\" to \"true\"", maxServerNames)
	}
	for _, n := range names {
		if !serverPattern.MatchString(n) {
			return fmt.Errorf("invalid server name %q", n)
		}
	}
	return nil
}

func checkStorage(r Request) error {
	switch r.Params["mode"] {
	case "local":
		if len(r.Params) > 1 || len(r.Secrets) > 0 {
			return errors.New("local storage takes no bucket")
		}
		return nil
	case "s3":
		if err := checkEndpoint(r.Params["endpoint"]); err != nil {
			return err
		}
		if !bucketPattern.MatchString(r.Params["bucket"]) || !regionPattern.MatchString(r.Params["region"]) {
			return errors.New("invalid bucket or region")
		}
		if r.Secrets["accessKey"] == "" || r.Secrets["secretKey"] == "" {
			return errors.New("the bucket's access key and secret key are required")
		}
		return nil
	default:
		return errors.New("storage mode must be local or s3")
	}
}

func checkConnection(r Request) error {
	host := func(k string) error {
		if v := r.Params[k]; v != "" && (len(v) > 253 || !domainPattern.MatchString(v)) {
			return fmt.Errorf("parameter %q must be a DNS name", k)
		}
		return nil
	}
	if err := host("panelHost"); err != nil {
		return err
	}
	if err := host("adminHost"); err != nil {
		return err
	}
	mode, aud, team := r.Params["mode"], r.Params["accessAud"], r.Params["accessTeamDomain"]
	if mode != "cloudflare" && (aud != "" || team != "") {
		return errors.New("only a Cloudflare Tunnel connection takes a Cloudflare Access application")
	}
	if mode != "reverse-proxy" && r.Params["trustedProxies"] != "" {
		return errors.New("only a reverse proxy connection takes trusted proxy addresses")
	}
	switch mode {
	case "local", "reverse-proxy":
		if len(r.Secrets) > 0 {
			return errors.New("only a Cloudflare Tunnel connection takes a tunnel token")
		}
		if mode == "reverse-proxy" && r.Params["adminHost"] == "" {
			return errors.New("a reverse proxy needs the admin hostname")
		}
		_, err := ParseTrustedProxies(r.Params["trustedProxies"])
		return err
	case "cloudflare":
		if r.Params["adminHost"] == "" {
			return errors.New("the admin hostname is required behind Cloudflare Tunnel")
		}
		if err := checkAccessApp(aud, team); err != nil {
			return err
		}
		return ValidateCloudflareTunnelToken(r.Secrets["tunnelToken"])
	default:
		return errors.New("connection mode must be local, reverse-proxy or cloudflare")
	}
}

// checkAccessApp accepts no Access application, or an audience tag together with its <team>.cloudflareaccess.com domain.
func checkAccessApp(aud, team string) error {
	switch {
	case aud == "" && team == "":
		return nil
	case aud == "" || team == "":
		return errors.New("set both the Access application audience tag and the team domain, or neither")
	case !accessAudRe.MatchString(aud) || aud == config.TunnelAccessMarker:
		return errors.New("the Access audience tag is the application's AUD value from Cloudflare Zero Trust")
	case len(team) > 253 || !domainPattern.MatchString(team) || !strings.HasSuffix(team, ".cloudflareaccess.com"):
		return errors.New("the team domain must look like your-team.cloudflareaccess.com")
	}
	return nil
}

// ParseTrustedProxies reads comma- or space-separated IPs and CIDR ranges, each at least /8 for IPv4 or /16 for IPv6.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	fields := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\r' || r == '\n' })
	if len(fields) > 64 {
		return nil, errors.New("list at most 64 trusted proxy addresses")
	}
	out := make([]netip.Prefix, 0, len(fields))
	for _, f := range fields {
		pfx, err := netip.ParsePrefix(f)
		if err != nil {
			addr, addrErr := netip.ParseAddr(f)
			if addrErr != nil || addr.Zone() != "" {
				return nil, fmt.Errorf("trusted proxy %q is not an IP address or CIDR range", f)
			}
			addr = addr.Unmap()
			pfx = netip.PrefixFrom(addr, addr.BitLen())
		}
		pfx = pfx.Masked()
		widest := 8
		if pfx.Addr().Is6() {
			widest = 16
		}
		if pfx.Bits() < widest || pfx.Addr().IsMulticast() {
			return nil, fmt.Errorf("trusted proxy range %q is too wide or not a unicast range", f)
		}
		out = append(out, pfx)
	}
	return out, nil
}

// ValidateCloudflareTunnelToken requires base64-encoded JSON with non-empty "a", "t", and "s" fields.
func ValidateCloudflareTunnelToken(raw string) error {
	if raw == "" {
		return errors.New("a Cloudflare Tunnel token is required")
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return errors.New("the Cloudflare Tunnel token must not contain whitespace")
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(raw)
		if err != nil {
			return errors.New("the Cloudflare Tunnel token is not valid base64")
		}
	}
	var payload struct {
		Account string `json:"a"`
		Tunnel  string `json:"t"`
		Secret  string `json:"s"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil || payload.Account == "" || payload.Tunnel == "" || payload.Secret == "" {
		return errors.New("the Cloudflare Tunnel token is malformed; copy the full token from the tunnel's page in Cloudflare")
	}
	return nil
}

func checkHostSettings(r Request) error {
	p := r.Params
	if len(p) == 0 {
		return errors.New("no setting to change")
	}
	if v := p["dbBackupTime"]; v != "" && !timePattern.MatchString(v) {
		return errors.New("the backup time must be HH:MM")
	}
	if v := p["dbBackupKeep"]; v != "" {
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 365 {
			return errors.New("the number of daily backups kept must be 1 to 365")
		}
	}
	if v := p["velocityXmx"]; v != "" {
		n, err := strconv.Atoi(strings.TrimRight(v, "MG"))
		if !xmxPattern.MatchString(v) || err != nil || (strings.HasSuffix(v, "M") && (n < 256 || n > 4096)) || (strings.HasSuffix(v, "G") && n > 4) {
			return errors.New("the proxy heap must be 256M to 4G, written like 1G or 768M")
		}
	}
	return nil
}
