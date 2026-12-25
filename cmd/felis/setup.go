package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/store"
)

const defaultSetupConfigPath = "/etc/felis/felis.toml"
const hostBootstrapKubeconfigPath = "/etc/rancher/k3s/k3s.yaml"

func cmdSetup(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", defaultSetupConfigPath, "path to felis.toml")
	newLink := fs.Bool("new-link", false, "mint a fresh one-time Web setup URL even if an Owner already exists")
	publicHost := fs.String("public-host", "", "fallback IP or hostname for the printed setup link when root_domain is unset")
	osUser := fs.String("os-user", accountableOSUser(), "host account the audit log names; the felis command on the host passes the account that ran sudo")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	setup, err := openConfiguredSetup(ctx, *cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis setup: %v\n", err)
		return 1
	}
	defer setup.drv.Close()

	provisionSystemServers(ctx, setup.cfg, stdout)
	panelURL := setupPanelURL(setup.cfg, *publicHost)
	if err := runHeadlessSetup(ctx, setup.repo, panelURL, *osUser, setup.adminExists, *newLink, stdout); err != nil {
		fmt.Fprintf(stderr, "felis setup: %v\n", err)
		return 1
	}
	return 0
}

func setupPanelURL(cfg *config.Config, fallbackHost string) string {
	host := cmp.Or(defaultAdminHostname(cfg.Server.RootDomain, cfg.Auth.AdminHostname), strings.TrimSpace(fallbackHost), consoleAddress())
	if host == "" {
		return ""
	}
	if cfg.Auth.DirectAccess() {
		return "https://" + net.JoinHostPort(host, strconv.Itoa(setupPanelNodePort()))
	}
	return "https://" + host
}

var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")

// privateHost returns the host of a link when it is an address the internet cannot reach.
func privateHost(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	addr, err := netip.ParseAddr(u.Hostname())
	if err != nil || !addr.IsPrivate() && !sharedAddressSpace.Contains(addr) {
		return ""
	}
	return addr.String()
}

func runHeadlessSetup(ctx context.Context, repo ownerStore, panelURL, osUser string, adminExists, newLink bool, stdout io.Writer) error {
	if adminExists && !newLink {
		fmt.Fprintln(stdout, "felis setup: Owner account is already configured.")
		if panelURL != "" {
			fmt.Fprintf(stdout, "Web panel: %s\n", panelURL)
		}
		if host := privateHost(panelURL); host != "" {
			fmt.Fprintf(stdout, "The address %s is private. If the panel must be reachable from outside this network, rerun the installer with --public-ip <public IP>.\n", host)
		}
		fmt.Fprintln(stdout, "Manage domain, Cloudflare Tunnel, mail, storage and backups in the Web panel (Platform settings).")
		fmt.Fprintln(stdout, "Need a fresh setup link? Run: sudo felis setup-link -new-link (or sudo felis break-glass if locked out).")
		return nil
	}
	out, err := performSetupOwner(ctx, repo, panelURL, osUser)
	if errors.Is(err, api.ErrConflict) {
		return fmt.Errorf("the Owner %q already has a sign-in method, so no setup link was created; if it no longer works, run sudo felis break-glass and reset the Owner", out.ownerUsername)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "\nfelis setup: Owner account %q ready for Web onboarding.\n", out.ownerUsername)
	fmt.Fprintf(stdout, "Open this one-time URL within %s to configure Felis and set up Owner sign-in on the Web:\n\n    %s\n\n", setupTokenTTL, out.setupTokenURL)
	if ipURL := directIPSetupURL(out.setupTokenURL); ipURL != "" {
		fmt.Fprintf(stdout, "If DNS for that hostname is unavailable, open by IP directly:\n\n    %s\n\n", ipURL)
	}
	if host := privateHost(out.setupTokenURL); host != "" {
		fmt.Fprintf(stdout, "The address %s is private. From outside this network, open the link with this host's public IP address instead, or run: sudo felis setup-link -new-link -public-host <public IP>\n", host)
		fmt.Fprintln(stdout, "To use that address in every link, rerun the installer with --public-ip <public IP>.")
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
	ip := consoleAddress()
	if ip == "" {
		return ""
	}
	u.Host = net.JoinHostPort(ip, port)
	return u.String()
}

// provisionSystemServers prints its failures, so setup still reaches the panel link.
func provisionSystemServers(ctx context.Context, cfg *config.Config, out io.Writer) {
	if cfg.Velocity.LoginImage == "" && cfg.Velocity.LobbyImage == "" {
		return
	}
	cl, err := buildSystemServerClient()
	if err != nil {
		fmt.Fprintf(out, "\nfelis setup: could not reach the cluster to provision the login/lobby system servers: %v\n"+
			"Re-run `sudo felis setup` on the control-plane host once the cluster is reachable\n", err)
		return
	}
	// Secret references are namespace-local, so the login token is replicated before any workload Pod starts.
	controlNS := platform.ControlNamespace()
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
}

// The static proxy fallback names only login; login and lobby register dynamically, so every connection authenticates first.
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
	// Pending migrations are the preflight's to apply; a newer schema means a rolled-back binary.
	drv, err := openStoreBeforeMigration(ctx, cfg.Database.URL)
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
