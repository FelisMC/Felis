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
	"regexp"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/platform"

	"github.com/BurntSushi/toml"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	domainUsage = "Usage: felis domain set [-yes] <new-root-domain> | felis domain check"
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
}

func domainInPod(sub, root string, yes bool, stdout, stderr io.Writer) int {
	switch {
	case sub == "check":
		return runInPod("felis domain check", nodecontrol.Request{Action: nodecontrol.ActionDomainCheck}, stdout, stderr)
	case !yes:
		fmt.Fprintf(stdout, "Moving the installation to %s restarts felis-api and then the game proxy, which disconnects every player. Every user signs in again, and passkeys registered for the old panel hostname stop working.\nNothing was changed. To apply: sudo felis domain set -yes %s\n", root, root)
		return 0
	}
	fmt.Fprintln(stdout, "felis domain set: felis-api restarts once the change is saved, which can end this command early; run sudo felis domain check when it is back.")
	return runInPod("felis domain set", nodecontrol.Request{Action: nodecontrol.ActionDomainSet, ConfirmMaintenance: true,
		Params: map[string]string{"domain": root}}, stdout, stderr)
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
	yes := false
	if sub == "set" {
		fs.BoolVar(&yes, "yes", false, "apply the change; without it the plan is printed and nothing changes")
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
	return domainInPod(sub, root, yes, stdout, stderr)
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

func writeDomainChecks(out io.Writer, checks []domainCheck) (failed int) {
	for _, c := range checks {
		fmt.Fprintf(out, "  %-4s %s: %s\n", c.status, c.surface, c.detail)
		if c.status == checkFail {
			failed++
		}
	}
	return failed
}

func namesDetail(n domainNames) string {
	return fmt.Sprintf("root %s, panel %s, admin %s", n.root, n.panel, n.admin)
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
			add(checkFail, "login gate", "the MinecraftServer env has %s=%q, %s=%q", envRootDomain, env[envRootDomain], envPanelHostname, env[envPanelHostname])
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

func (h domainHost) checkDNS(ctx context.Context, want domainNames, add addCheck) {
	hosts := []string{want.root, want.panel, want.admin, dnsProbeLabel + "." + want.root}
	if want.root == "" {
		hosts = slices.DeleteFunc([]string{want.panel, want.admin}, func(h string) bool { return h == "" })
	}
	var missing []string
	for _, host := range hosts {
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := h.lookupHost(lctx, host)
		cancel()
		if err != nil {
			if strings.HasPrefix(host, dnsProbeLabel+".") {
				host = "*." + want.root
			}
			missing = append(missing, host)
		}
	}
	if len(missing) > 0 {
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
		return
	}
	if want.root == "" {
		add(checkOK, "DNS", "each name resolves: %s", strings.Join(hosts, ", "))
		return
	}
	add(checkOK, "DNS", "the root, both hostnames and *.%s resolve", want.root)
}
