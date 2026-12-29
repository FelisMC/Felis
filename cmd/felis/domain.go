package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/netguard"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/platform"

	"github.com/BurntSushi/toml"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	domainUsage = "Usage: felis domain set [-yes] [-default-server <name>] <new-root-domain> | felis domain check"
	// dnsProbeLabel is looked up under the root domain to test the wildcard record; no real server has this name.
	dnsProbeLabel   = "felis-dns-probe"
	noDomainToCheck = "No root domain or console hostname is set: the panel is reached at the host address and port, so there is no domain to check."
)

var domainLabelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type domainNames struct {
	root, panel, admin string
}

func effectiveDomainNames(root, panel, admin string) domainNames {
	return domainNames{root: root, panel: defaultPanelHostname(root, panel), admin: defaultAdminHostname(root, admin)}
}

func configuredNames(cfg *config.Config) domainNames {
	return effectiveDomainNames(cfg.Server.RootDomain, cfg.Auth.PanelHostname, cfg.Auth.AdminHostname)
}

// movePasskeyDomain keeps the passkey domain covering both console hosts once cfg holds names other than before; an install whose names stay keeps its passkeys.
func movePasskeyDomain(cfg *config.Config, before domainNames) error {
	names := configuredNames(cfg)
	if names.panel == before.panel && names.admin == before.admin {
		return nil
	}
	domain, err := naming.PasskeyDomain(cmp.Or(cfg.Auth.PasskeyDomain, before.panel), names.root, names.panel, names.admin)
	if domain == names.panel {
		domain = ""
	}
	cfg.Auth.PasskeyDomain = domain
	return err
}

// normalizeRootDomain lowercases a root domain and refuses anything that is not a DNS name.
func normalizeRootDomain(s string) (string, error) {
	d := strings.ToLower(strings.Trim(strings.TrimSpace(s), "."))
	switch {
	case d == "":
		return "", errors.New("the new root domain is empty")
	case strings.Contains(d, "://") || strings.ContainsAny(d, "/:@ \t"):
		return "", fmt.Errorf("%q is not a bare domain: give the name alone, without a scheme, port or path", s)
	case net.ParseIP(d) != nil:
		return "", fmt.Errorf("%q is an IP address: the panel and the game subdomains need a DNS name (for a test install, <ip>.nip.io)", s)
	case len(naming.AdminHostPrefix)+len(d) > 253:
		return "", fmt.Errorf("%q is too long: op.console.<domain> must fit in 253 characters", s)
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return "", fmt.Errorf("%q needs at least two labels, e.g. example.com", s)
	}
	for _, l := range labels {
		if !domainLabelRE.MatchString(l) {
			return "", fmt.Errorf("%q is not a valid domain: label %q may hold only a-z, 0-9 and inner hyphens, 63 characters at most", s, l)
		}
	}
	return d, nil
}

func tomlDomainNames(raw []byte) (domainNames, error) {
	var doc struct {
		Server struct {
			RootDomain string `toml:"root_domain"`
		} `toml:"server"`
		Auth struct {
			PanelHostname string `toml:"panel_hostname"`
			AdminHostname string `toml:"admin_hostname"`
		} `toml:"auth"`
	}
	if _, err := toml.Decode(string(raw), &doc); err != nil {
		return domainNames{}, err
	}
	return effectiveDomainNames(doc.Server.RootDomain, doc.Auth.PanelHostname, doc.Auth.AdminHostname), nil
}

func selfSigned(c *x509.Certificate) bool {
	return bytes.Equal(c.RawIssuer, c.RawSubject) && c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) == nil
}

func certCovers(c *x509.Certificate, hosts ...string) bool {
	for _, h := range hosts {
		if c.VerifyHostname(h) != nil {
			return false
		}
	}
	return true
}

func parseCertPEM(raw []byte) (*x509.Certificate, error) {
	for {
		var block *pem.Block
		block, raw = pem.Decode(raw)
		if block == nil {
			return nil, errors.New("no certificate in the PEM data")
		}
		if block.Type == "CERTIFICATE" {
			return x509.ParseCertificate(block.Bytes)
		}
	}
}

// selfSignedCert issues a server certificate naming each of names once.
func selfSignedCert(cn string, names []string, addrs []net.IP, days int, now time.Time) (certPEM, keyPEM []byte, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	var dns []string
	for _, h := range names {
		if h != "" && !slices.Contains(dns, h) {
			dns = append(dns, h)
		}
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.AddDate(0, 0, days),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dns,
		IPAddresses:           addrs,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), nil
}

type domainHost struct {
	cl         client.Client
	controlNS  string
	lookupHost func(ctx context.Context, host string) ([]string, error)
	// direct reports that browsers reach the panel on the host's own port.
	direct   bool
	publicIP netip.Addr
}

func consoleURL(auth config.AuthConfig, host string) string {
	if port := panelLinkPort(auth); port != 0 {
		host = net.JoinHostPort(host, strconv.Itoa(port))
	}
	return "https://" + host
}

// domainPlan is what `felis domain set` prints before it changes anything.
func domainPlan(cfg *config.Config, root, defaultServer string) string {
	target := "the default server or the lobby; with several servers, no lobby and no default server, they are refused. " +
		"Add -default-server <name> to choose the server they reach."
	apply := "sudo felis domain set -yes " + root
	if defaultServer != "" {
		target = defaultServer + ", which becomes the default server."
		apply = "sudo felis domain set -yes -default-server " + defaultServer + " " + root
	}
	panel, admin := naming.MovedConsoleHosts(cfg.Server.RootDomain, cfg.Auth.PanelHostname, cfg.Auth.AdminHostname, root)
	ipNote := "; the host's IP address no longer opens the admin console"
	if strings.HasSuffix(root, ".nip.io") || strings.HasSuffix(root, ".sslip.io") {
		ipNote = ""
	}
	return strings.Join([]string{
		"Moving the installation to " + root + " restarts felis-api and then the game proxy, which disconnects every player. " +
			"Every user signs in again, and passkeys registered for the old panel hostname stop working.",
		"Servers move to <subdomain>." + root + " and their old addresses stop working. Players who join by IP address or by " + root +
			" reach " + target,
		"Afterwards the panel is at " + consoleURL(cfg.Auth, panel) + " and the admin console at " + consoleURL(cfg.Auth, admin) + ipNote + ".",
		"Before applying: add DNS records (or tunnel hostnames) for " + strings.Join([]string{root, "*." + root, panel, admin}, ", ") +
			", and make sure you can sign in with TOTP, a password or an email code. This command checks neither.",
		"If you cannot get in afterwards: sudo felis domain set -yes " + cmp.Or(cfg.Server.RootDomain, "<public IP>.nip.io") + ", or sudo felis break-glass.",
		"Nothing was changed. To apply: " + apply,
	}, "\n")
}

func domainInPod(sub, root, defaultServer string, yes bool, stdout, stderr io.Writer) int {
	if sub == "check" {
		return runInPod("felis domain check", nodecontrol.Request{Action: nodecontrol.ActionDomainCheck}, stdout, stderr)
	}
	cfg, err := config.Load(defaultSetupConfigPath)
	if err != nil {
		cfg = &config.Config{}
	}
	if !yes {
		fmt.Fprintln(stdout, domainPlan(cfg, root, defaultServer))
		return 0
	}
	_, admin := naming.MovedConsoleHosts(cfg.Server.RootDomain, cfg.Auth.PanelHostname, cfg.Auth.AdminHostname, root)
	fmt.Fprintf(stdout, "felis domain set: the admin console moves to %s. felis-api restarts once the change is saved, "+
		"which can end this command early; run sudo felis domain check a minute later.\n", consoleURL(cfg.Auth, admin))
	params := map[string]string{"domain": root}
	if defaultServer != "" {
		params["defaultServer"] = defaultServer
	}
	return runInPod("felis domain set", nodecontrol.Request{Action: nodecontrol.ActionDomainSet, ConfirmMaintenance: true,
		Params: params}, stdout, stderr)
}

func cmdDomain(args []string, stdout, stderr io.Writer) int {
	const about = "Moves the install to a new root domain on every surface that carries it, or checks each of them."
	if len(args) > 0 && wantsHelp(args[:1]) {
		fmt.Fprintln(stdout, domainUsage)
		fmt.Fprintln(stdout, about)
		return 0
	}
	if len(args) == 0 || (args[0] != "set" && args[0] != "check") {
		fmt.Fprintln(stderr, domainUsage)
		fmt.Fprintln(stderr, about)
		return 2
	}
	sub := args[0]
	fs := flag.NewFlagSet("domain "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	yes, defaultServer := false, ""
	if sub == "set" {
		fs.BoolVar(&yes, "yes", false, "apply the change; without it the plan is printed and nothing changes")
		fs.StringVar(&defaultServer, "default-server", "",
			"the `server` that players reach by IP address or by the root domain; without it the player entry policy stays as it is")
	}
	fs.Usage = func() {
		fmt.Fprintln(stderr, domainUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if (sub == "set" && fs.NArg() != 1) || (sub == "check" && fs.NArg() != 0) {
		fs.Usage()
		return 2
	}
	root := fs.Arg(0)
	if sub == "set" {
		var err error
		if root, err = normalizeRootDomain(root); err != nil {
			fmt.Fprintf(stderr, "felis domain set: %v\n", err)
			return 2
		}
	}
	return domainInPod(sub, root, defaultServer, yes, stdout, stderr)
}

type checkStatus string

const (
	checkOK     checkStatus = "ok"
	checkFail   checkStatus = "FAIL"
	checkWarn   checkStatus = "warn"
	checkAbsent checkStatus = "-"
)

// domainCheck is one surface's line in `felis domain check`.
type domainCheck struct {
	status  checkStatus
	surface string
	detail  string
}

type addCheck func(status checkStatus, surface, format string, a ...any)

func writeDomainChecks(out io.Writer, checks []domainCheck) (failed, warned int) {
	for _, c := range checks {
		fmt.Fprintf(out, "  %-4s %s: %s\n", c.status, c.surface, c.detail)
		switch c.status {
		case checkFail:
			failed++
		case checkWarn:
			warned++
		}
	}
	return failed, warned
}

const namesPending = "felis-api updates it within a minute of its restart; if this stays, run sudo felis converge"

func namesDetail(n domainNames) string {
	return fmt.Sprintf("root %s, panel %s, admin %s", cmp.Or(n.root, "(none)"), cmp.Or(n.panel, "(none)"), cmp.Or(n.admin, "(none)"))
}

func recordDomainMatch(want domainNames, surface string, got domainNames, add addCheck) {
	if got == want {
		add(checkOK, surface, "on the names")
	} else {
		add(checkFail, surface, "has %s", namesDetail(got))
	}
}

func (h domainHost) configNamespaces(minecraftNS string) []string {
	ns := []string{h.controlNS}
	if minecraftNS != "" && minecraftNS != h.controlNS {
		ns = append(ns, minecraftNS)
	}
	return ns
}

func (h domainHost) checkConfigSecrets(ctx context.Context, minecraftNS string, want domainNames, add addCheck) {
	for _, ns := range h.configNamespaces(minecraftNS) {
		surface := "Secret " + ns + "/" + platform.ConfigSecretName
		var sec corev1.Secret
		if err := h.cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.ConfigSecretName}, &sec); err != nil {
			add(checkFail, surface, "%v", err)
			continue
		}
		got, err := tomlDomainNames(sec.Data[platform.ConfigSecretKey])
		if err != nil {
			add(checkFail, surface, "%v", err)
			continue
		}
		recordDomainMatch(want, surface, got, add)
	}
}

func (h domainHost) loginPodState(ctx context.Context, ns string, n domainNames) (envOK, ready bool, err error) {
	var pod corev1.Pod
	if err := h.cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: naming.SystemLoginServer + "-0"}, &pod); err != nil {
		return false, false, err
	}
	env := map[string]string{}
	for _, c := range pod.Spec.Containers {
		if c.Name == "minecraft" {
			for _, e := range c.Env {
				env[e.Name] = e.Value
			}
		}
	}
	envOK = env[envRootDomain] == n.root && env[envPanelHostname] == n.panel
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady {
			ready = c.Status == corev1.ConditionTrue
		}
	}
	return envOK, ready, nil
}

func (h domainHost) checkLoginGate(ctx context.Context, minecraftNS string, want domainNames, add addCheck) {
	var ms v1alpha1.MinecraftServer
	switch err := h.cl.Get(ctx, client.ObjectKey{Namespace: minecraftNS, Name: naming.SystemLoginServer}, &ms); {
	case apierrors.IsNotFound(err):
		add(checkAbsent, "login gate", "not installed")
	case err != nil:
		add(checkFail, "login gate", "%v", err)
	default:
		env := map[string]string{}
		for _, e := range ms.Spec.Env {
			env[e.Name] = e.Value
		}
		if env[envRootDomain] != want.root || env[envPanelHostname] != want.panel {
			add(checkFail, "login gate", "it has %s=%q, %s=%q: %s", envRootDomain, env[envRootDomain], envPanelHostname, env[envPanelHostname], namesPending)
			return
		}
		switch envOK, ready, err := h.loginPodState(ctx, minecraftNS, want); {
		case err != nil:
			add(checkFail, "login gate", "env is right; its pod: %v", err)
		case !envOK:
			add(checkFail, "login gate", "env is right but the pod still runs the old one (the operator has not restarted it yet)")
		case !ready:
			add(checkWarn, "login gate", "the pod has the new env and is not Ready yet")
		default:
			add(checkOK, "login gate", "env and running pod on the names")
		}
	}
}

type resolvedName struct {
	name  string
	addrs []string
}

func (h domainHost) resolveNames(ctx context.Context, want domainNames) (found []resolvedName, missing []string) {
	names := []string{want.root, want.panel, want.admin, "*." + want.root}
	if want.root == "" {
		names = slices.DeleteFunc([]string{want.panel, want.admin}, func(n string) bool { return n == "" })
	}
	for _, name := range names {
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		addrs, err := h.lookupHost(lctx, strings.Replace(name, "*", dnsProbeLabel, 1))
		cancel()
		if err != nil {
			missing = append(missing, name)
			continue
		}
		found = append(found, resolvedName{name, addrs})
	}
	return found, missing
}

func (h domainHost) checkDNS(ctx context.Context, want domainNames, add addCheck) {
	found, missing := h.resolveNames(ctx, want)
	if len(found) > 0 {
		h.checkTargets(want, found, add)
	}
	if len(missing) == 0 {
		return
	}
	verb := "does not resolve"
	if len(missing) > 1 {
		verb = "do not resolve"
	}
	// The admin name is the one a wildcard-only zone misses; say why only then.
	note := ""
	if want.root != "" && slices.Contains(missing, want.admin) && !slices.Contains(missing, "*."+want.root) {
		note = fmt.Sprintf(": the *.%s wildcard does not cover %s, which needs its own record", want.root, want.admin)
	}
	add(checkWarn, "DNS", "%s %s from this host%s", strings.Join(missing, ", "), verb, note)
}

// checkTargets lists where each name leads and warns about names that cannot reach this host's ports.
func (h domainHost) checkTargets(want domainNames, found []resolvedName, add addCheck) {
	var targets, proxied, elsewhere []string
	for _, n := range found {
		targets = append(targets, n.name+" -> "+strings.Join(n.addrs, " "))
		carriesGame := want.root != "" && (n.name == want.root || n.name == "*."+want.root)
		switch {
		case (carriesGame || h.direct) && naming.BehindCloudflareProxy(n.addrs):
			proxied = append(proxied, n.name)
		case carriesGame && h.pointsElsewhere(n.addrs):
			elsewhere = append(elsewhere, n.name)
		}
	}
	note := ""
	if want.root != "" {
		note = fmt.Sprintf("; players connect only when %s and *.%s lead to this host", want.root, want.root)
	}
	add(checkOK, "DNS", "%s%s", strings.Join(targets, ", "), note)
	if len(proxied) > 0 {
		add(checkWarn, "DNS", "the Cloudflare proxy is on for %s and forwards neither the game port nor the panel port; set these records to DNS only", strings.Join(proxied, ", "))
	}
	if len(elsewhere) > 0 {
		add(checkWarn, "DNS", "this host's public address is %s, which is not among the addresses of %s; players connect only if that traffic is forwarded here",
			h.publicIP, strings.Join(elsewhere, ", "))
	}
}

// pointsElsewhere reports that addrs are all public and leave out this host's public address.
func (h domainHost) pointsElsewhere(addrs []string) bool {
	return h.publicIP.IsValid() && !slices.ContainsFunc(addrs, func(s string) bool {
		addr := publicAddr(s)
		return !addr.IsValid() || addr == h.publicIP || addr.Is4() != h.publicIP.Is4()
	})
}

// publicAddr parses an address the internet can reach; anything else gives the zero Addr.
func publicAddr(s string) netip.Addr {
	addr, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || netguard.RefusePrivate("", net.JoinHostPort(addr.String(), "0"), nil) != nil {
		return netip.Addr{}
	}
	return addr.Unmap()
}

// controllerPublicIP is the zero Addr when the address is unknown or private, and with several controllers, where names may lead to any of them.
func controllerPublicIP() netip.Addr {
	if os.Getenv("FELIS_CONTROLLER_HA") == "true" {
		return netip.Addr{}
	}
	return publicAddr(os.Getenv("FELIS_PUBLIC_ADDRESS"))
}
