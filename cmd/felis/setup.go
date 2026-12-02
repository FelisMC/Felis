package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/store"
)

const defaultSetupConfigPath = "/etc/felis/felis.toml"
const hostSetupConfigPath = "/etc/felis/felis.host.toml"
const hostBootstrapDonePath = "/etc/felis/bootstrap.done"
const hostBootstrapBinPath = "/usr/local/bin/felis"
const hostBootstrapKubeconfigPath = "/etc/rancher/k3s/k3s.yaml"

var errHostBootstrapCancelled = errors.New("host bootstrap cancelled")

func cmdSetup(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", defaultSetupConfigPath, "path to felis.toml")
	newLink := fs.Bool("new-link", false, "mint a fresh one-time Web setup URL even if an Owner already exists")
	dev := fs.Bool("dev", false, "rejected: the install channel is chosen by the bootstrap installer, not by setup")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	// Setup uses the running binary; changing release channels requires rerunning the installer.
	if *dev {
		fmt.Fprintln(stderr, "felis setup: --dev is not supported here; setup re-images this host from the felis binary it is already running.")
		fmt.Fprintln(stderr, "To install a different channel, re-run the bootstrap installer with FELIS_VERSION_BOOTSTRAP=dev (see https://docs.felismc.com/en/guide/deployment#channels).")
		return 2
	}
	configFlagSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			configFlagSet = true
		}
	})

	if os.Geteuid() != 0 {
		fmt.Fprintln(stderr, "felis setup: refused — the setup console must run as root (try: sudo felis setup)")
		return 1
	}

	ctx := context.Background()
	bootstrapped := false
	if shouldRunHostBootstrapBeforeConfig(configFlagSet) {
		mode, err := runHostBootstrapForSetup(ctx)
		if err != nil {
			return reportHostBootstrapError(err, stdout, stderr)
		}
		if mode == "worker" || mode == "nano" {
			return reportNonFullBootstrapDone(mode, stdout)
		}
		bootstrapped = true
	}
	if err := repairDefaultSetupConfig(configFlagSet); err != nil {
		fmt.Fprintf(stderr, "felis setup: repair default config: %v\n", err)
		return 1
	}
	effectiveCfgPath := setupConfigPath(*cfgPath, configFlagSet)
	setup, err := openConfiguredSetup(ctx, effectiveCfgPath)
	if err != nil {
		if bootstrapped || !shouldRunHostBootstrap(effectiveCfgPath, configFlagSet, err) {
			fmt.Fprintf(stderr, "felis setup: %v\n", err)
			return 1
		}
		mode, err := runHostBootstrapForSetup(ctx)
		if err != nil {
			return reportHostBootstrapError(err, stdout, stderr)
		}
		if mode == "worker" || mode == "nano" {
			return reportNonFullBootstrapDone(mode, stdout)
		}
		bootstrapped = true
		if err := repairDefaultSetupConfig(configFlagSet); err != nil {
			fmt.Fprintf(stderr, "felis setup: repair default config: %v\n", err)
			return 1
		}
		effectiveCfgPath = setupConfigPath(*cfgPath, configFlagSet)
		setup, err = openConfiguredSetup(ctx, effectiveCfgPath)
		if err != nil {
			fmt.Fprintf(stderr, "felis setup: after bootstrap: %v\n", err)
			return 1
		}
	}
	defer setup.drv.Close()

	// Provision game services before the wizard exposes the owner's setup link.
	// A failed login or lobby must not stop the operator from opening the panel to diagnose it.
	var games bytes.Buffer
	if err := provisionSystemServers(ctx, setup.cfg, &games); err != nil {
		fmt.Fprintf(&games, "felis setup: Minecraft services need attention: %v\n", err)
	}

	stdout.Write(games.Bytes())
	panelURL := setupPanelURL(setup.cfg)
	if err := runHeadlessSetup(ctx, setup.repo, panelURL, accountableOSUser(), setup.adminExists, *newLink, stdout); err != nil {
		fmt.Fprintf(stderr, "felis setup: %v\n", err)
		return 1
	}
	return 0
}

func setupPanelURL(cfg *config.Config) string {
	host := defaultAdminHostname(cfg.Server.RootDomain, cfg.Auth.AdminHostname)
	if host == "" {
		return ""
	}
	if cfg.Auth.DirectAccess() {
		return fmt.Sprintf("https://%s:%d", host, setupPanelNodePort())
	}
	return "https://" + host
}

func runHeadlessSetup(ctx context.Context, repo ownerStore, panelURL, osUser string, adminExists, newLink bool, stdout io.Writer) error {
	if adminExists && !newLink {
		fmt.Fprintln(stdout, "felis setup: Owner account is already configured.")
		if panelURL != "" {
			fmt.Fprintf(stdout, "Web panel: %s\n", panelURL)
		}
		fmt.Fprintln(stdout, "Manage domain, Cloudflare Tunnel, mail, storage and backups in the Web panel (Platform settings).")
		fmt.Fprintln(stdout, "Need a fresh setup link? Run: sudo felis setup-link -new-link (or sudo felis break-glass if locked out).")
		return nil
	}
	out, err := performSetupOwner(ctx, repo, panelURL, osUser)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "\nfelis setup: Owner account %q ready for Web onboarding.\n", out.ownerUsername)
	fmt.Fprintf(stdout, "Open this one-time URL within %s to configure Felis and set up Owner sign-in on the Web:\n\n    %s\n\n", setupTokenTTL, out.setupTokenURL)
	if ipURL := directIPSetupURL(out.setupTokenURL); ipURL != "" {
		fmt.Fprintf(stdout, "If DNS for that hostname is unavailable, open by IP directly:\n\n    %s\n\n", ipURL)
	}
	fmt.Fprintln(stdout, "The local HTTPS certificate is self-signed; accept the browser warning on first visit.")
	if out.auditErr != nil {
		fmt.Fprintf(stdout, "WARNING: the accountability audit row was NOT written: %v\n", out.auditErr)
	}
	return nil
}

// directIPSetupURL builds an IP-based setup URL when the link uses a non-IP hostname on direct NodePort access.
func directIPSetupURL(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return ""
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" || net.ParseIP(host) != nil {
		return ""
	}
	ip := firstNonLoopbackIPv4()
	if ip == "" {
		return ""
	}
	u.Host = net.JoinHostPort(ip, port)
	return u.String()
}

func firstNonLoopbackIPv4() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() {
			continue
		}
		if v4 := ipNet.IP.To4(); v4 != nil {
			return v4.String()
		}
	}
	return ""
}

// reportSetupResult preserves the browser handoff after the TUI closes.
func reportSetupResult(stdout io.Writer, res breakGlassResult, bootstrapped, adminExisted bool, panelURL string) {
	if !adminExisted && !res.provisioned {
		defer fmt.Fprintln(stdout, "\nOwner login is unfinished. Run sudo felis setup again to get a panel setup link; Minecraft is not required.")
	}

	if !res.provisioned && !res.connectConfigured {
		if bootstrapped {
			fmt.Fprintln(stdout, "felis setup: host bootstrap completed; panel/connection setup unfinished.")
			if panelURL != "" {
				fmt.Fprintf(stdout, "Panel: %s\n", panelURL)
				fmt.Fprintln(stdout, "The local HTTPS certificate is self-signed; your browser may ask for confirmation on first visit.")
			}
			return
		}
		// A re-run lands on the status screen, which changes nothing by design —
		// reporting that as "cancelled" reads as a failure the operator did not cause.
		msg := "felis setup: cancelled — no changes made."
		switch {
		case res.alreadySetUp:
			msg = "felis setup: already set up — nothing to change."
		}
		fmt.Fprintln(stdout, msg)
		if panelURL != "" {
			fmt.Fprintf(stdout, "Panel: %s\n", panelURL)
		}
		return
	}

	if res.provisioned {
		fmt.Fprintf(stdout, "\nfelis setup: Owner account %q provisioned (passwordless).\n", res.username)
		fmt.Fprintf(stdout, "Recorded as %q (mode: %s, os user: %s).\n", res.accountable, res.mode, res.osUser)
		if res.setupTokenURL != "" {
			fmt.Fprintf(stdout, "Open this URL to finish the Owner sign-in: verify your email with a code, or create a passkey (Minecraft is optional):\n\n    %s\n\n", res.setupTokenURL)
		}
		if res.auditWarning != "" {
			fmt.Fprintf(stdout, "WARNING: the accountability audit row was NOT written: %s\n", res.auditWarning)
		}
		if panelURL != "" {
			fmt.Fprintf(stdout, "Admin console: %s\n", panelURL)
			fmt.Fprintln(stdout, "The local HTTPS certificate is self-signed; your browser may ask for confirmation on first visit.")
		}
	}

	if res.connectConfigured {
		switch res.connectMethod {
		case connectCloudflare:
			fmt.Fprintf(stdout, "\nfelis setup: Cloudflare Tunnel + Access configured.\n")
			if len(res.edgeRoutedHosts) > 0 {
				fmt.Fprintf(stdout, "Routed web hostnames: %s\n", strings.Join(res.edgeRoutedHosts, ", "))
			}
			if res.edgeConfigPath != "" {
				fmt.Fprintf(stdout, "Wrote tunnel config: %s\n", res.edgeConfigPath)
			}
			fmt.Fprintln(stdout, "Felis config, Kubernetes Secret, API rollout and cloudflared service were updated.")
		case connectReverseProxy:
			fmt.Fprintf(stdout, "\nfelis setup: reverse-proxy front configured. Point your proxy at the origin:\n\n")
			fmt.Fprintln(stdout, res.reverseProxyGuide)
			fmt.Fprintln(stdout, "Felis config, Kubernetes Secret and API rollout were updated.")
		}
	}
}

func provisionSystemServers(ctx context.Context, cfg *config.Config, out io.Writer) error {
	fail := func(format string, args ...any) error {
		fmt.Fprintf(out, "\nfelis setup: "+format+"\n", args...)
		return nil
	}
	if cfg.Velocity.LoginImage == "" && cfg.Velocity.LobbyImage == "" {
		return fail("login/lobby system servers NOT provisioned — set [velocity] login_image " +
			"and lobby_image in felis.toml (build them from deploy/limbo and deploy/lobby), then re-run `sudo felis setup`")
	}
	cl, err := buildSystemServerClient()
	if err != nil {
		return fail("could not reach the cluster to provision the login/lobby system servers: %v\n"+
			"Re-run `sudo felis setup` on the control-plane host once the cluster is reachable", err)
	}
	// Inject the login token by Secret reference; URL and domain are plain environment values.
	// Secret references are namespace-local, so replicate the token before starting workload Pods.
	controlNS := platform.DefaultControlNamespace
	apiBaseURL := platform.InternalAPIBaseURL(controlNS)
	// Create namespace-local Secrets before workloads; an empty build namespace selects the compiled default.
	buildNS := cfg.Registry.BuildNamespace
	if buildNS == "" {
		buildNS = platform.DefaultBuildNamespace
	}
	secretOutcomes := provisionSecretReplicas(ctx, cl, controlNS, cfg.K8s.Namespace, buildNS)
	outcomes := ensureSystemServers(ctx, cl, cfg.K8s.Namespace, systemImagesFrom(cfg.Velocity), apiBaseURL, cfg.Server.RootDomain, defaultPanelHostname(cfg.Server.RootDomain, cfg.Auth.PanelHostname))
	outcomes = append(secretOutcomes, outcomes...)
	fmt.Fprintln(out, "\nfelis setup: login/lobby system servers (always-on, reaper-exempt):")
	for _, o := range outcomes {
		switch {
		case o.err != nil:
			fmt.Fprintf(out, "  - %s: ERROR %v\n", o.name, o.err)
		case o.created && o.desiredState != "":
			fmt.Fprintf(out, "  - %s: created (DesiredState=%s)\n", o.name, o.desiredState)
		case o.created:
			fmt.Fprintf(out, "  - %s: created\n", o.name)
		case o.updated:
			fmt.Fprintf(out, "  - %s: refreshed from the control namespace\n", o.name)
		default:
			fmt.Fprintf(out, "  - %s: skipped (%s)\n", o.name, o.skipped)
		}
	}
	printVelocityWiringGuidance(out, cfg.Server.RootDomain, cfg.Velocity.LobbyImage == "", !cfg.Velocity.DefaultUseLobby())
	return nil
}

// The static proxy fallback names only login; login and lobby register dynamically.
// Every fresh connection authenticates at login before lobby or backend routing.
func printVelocityWiringGuidance(out io.Writer, rootDomain string, noLobby, lobbyDisabled bool) {
	fmt.Fprintln(out, "\nfelis setup: Velocity login topology (bootstrap configured the host proxy automatically):")
	fmt.Fprintln(out, "  If Velocity runs on another host, mirror these settings there:")
	fmt.Fprintln(out, "  1. Set the DEFAULT landing server to \"login\" so every fresh connection hits the")
	fmt.Fprintln(out, "     auth gate first (try = [\"login\"] under [servers], and the default forced-host).")
	fmt.Fprintln(out, "  2. Keep the gate and post-auth lobby distinct:")
	fmt.Fprintln(out, "     set FELIS_LOGIN_SERVER=login and FELIS_LOBBY_SERVER=lobby")
	fmt.Fprintln(out, "     (or login-server=login / lobby-server=lobby).")
	fmt.Fprintln(out, "  3. Leave the Paper \"lobby\" OUT of every default/fallback path. The proxy accepts")
	fmt.Fprintln(out, "     it only as login's authenticated release target, then restores the requested route.")
	fmt.Fprintln(out, "  Rationale: rather refuse a connection when login is down than route a player past")
	fmt.Fprintln(out, "  the gate. Felis already refuses to give any server a fallback of \"lobby\".")
	if noLobby {
		fmt.Fprintln(out, "  This install has no lobby: set FELIS_LOBBY_SERVER= (empty) or lobby-server= so the proxy")
		fmt.Fprintln(out, "  sends linked players from login straight to their server and keeps them in login while it wakes.")
	}
	waits := "lobby"
	if noLobby || lobbyDisabled {
		waits = "login"
	}
	if rootDomain != "" {
		fmt.Fprintf(out, "  (login is the front door for %s; linked players wait in %s while a target wakes.)\n", rootDomain, waits)
	}
}

type configuredSetup struct {
	cfg         *config.Config
	drv         *store.PostgresDriver
	repo        *api.PGRepo
	adminExists bool
}

type setupOpenError struct {
	stage string
	err   error
}

func (e *setupOpenError) Error() string {
	return e.stage + ": " + e.err.Error()
}

func (e *setupOpenError) Unwrap() error {
	return e.err
}

func openConfiguredSetup(ctx context.Context, cfgPath string) (*configuredSetup, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil, &setupOpenError{stage: "load config", err: err}
	}
	// Pending migrations are the preflight's to apply; a newer schema is a rolled-back
	// binary, and nothing this console writes would match it.
	drv, err := openStore(ctx, cfg.Database.URL, true)
	if err != nil {
		return nil, &setupOpenError{stage: "open database", err: err}
	}
	repo := api.NewPGRepo(drv.DB())
	adminExists, err := repo.AdminExists(ctx)
	if err != nil {
		drv.Close()
		return nil, &setupOpenError{stage: "detect existing admin", err: err}
	}
	return &configuredSetup{cfg: cfg, drv: drv, repo: repo, adminExists: adminExists}, nil
}

func setupConfigPath(requested string, configFlagSet bool) string {
	return setupConfigPathFor(requested, hostSetupConfigPath, configFlagSet)
}

func setupConfigPathFor(requested, host string, configFlagSet bool) string {
	if configFlagSet {
		return requested
	}
	if _, err := os.Stat(host); err == nil {
		return host
	}
	return requested
}

func repairDefaultSetupConfig(configFlagSet bool) error {
	if configFlagSet {
		return nil
	}
	if _, err := os.Stat(hostSetupConfigPath); err != nil {
		return nil
	}
	return ensureDefaultConfigLink(defaultSetupConfigPath, hostSetupConfigPath)
}

func ensureDefaultConfigLink(target, host string) error {
	if link, err := os.Readlink(target); err == nil && link == host {
		return nil
	}
	if _, err := os.Lstat(target); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return os.Symlink(host, target)
		}
		return err
	}
	backup := fmt.Sprintf("%s.bak.%s.%d", target, time.Now().UTC().Format("20060102150405"), os.Getpid())
	if err := os.Rename(target, backup); err != nil {
		return err
	}
	return os.Symlink(host, target)
}

func shouldRunHostBootstrap(cfgPath string, configFlagSet bool, err error) bool {
	if configFlagSet {
		return false
	}
	var setupErr *setupOpenError
	if !errors.As(err, &setupErr) {
		return false
	}
	if setupErr.stage == "open database" {
		return true
	}
	if setupErr.stage != "load config" {
		return false
	}
	_, statErr := os.Stat(cfgPath)
	return errors.Is(statErr, os.ErrNotExist)
}

func shouldRunHostBootstrapBeforeConfig(configFlagSet bool) bool {
	if configFlagSet {
		return false
	}
	return !hostBootstrapReady(hostBootstrapDonePath, hostSetupConfigPath, hostBootstrapBinPath, hostBootstrapKubeconfigPath)
}

func hostBootstrapReady(marker, hostConfig, hostBin, kubeconfig string) bool {
	return fileExists(marker) && fileExists(hostConfig) && executableExists(hostBin) && fileExists(kubeconfig)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func executableExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
}

func runHostBootstrapForSetup(ctx context.Context) (string, error) {
	mode, completed, err := runHostBootstrapTUI(ctx)
	if err != nil {
		return "", err
	}
	if !completed {
		return "", errHostBootstrapCancelled
	}
	return mode, nil
}

func reportNonFullBootstrapDone(mode string, stdout io.Writer) int {
	switch mode {
	case "worker":
		fmt.Fprintln(stdout, "felis setup: worker node joined under quarantine; approve it from the controller or the Web panel.")
	case "nano":
		fmt.Fprintln(stdout, "felis setup: Felis-nano installed. Run 'sudo felis nano setup' to configure accounts.")
	}
	return 0
}

func reportHostBootstrapError(err error, stdout, stderr io.Writer) int {
	if errors.Is(err, errHostBootstrapCancelled) {
		fmt.Fprintln(stdout, "felis setup: cancelled — bootstrap not run.")
		return 0
	}
	fmt.Fprintf(stderr, "felis setup: bootstrap: %v\n", err)
	return 1
}
