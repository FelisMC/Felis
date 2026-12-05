package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/cfsetup"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/platform"

	"github.com/BurntSushi/toml"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

const podSetupConfigPath = "/etc/felis/felis.pod.toml"
const cloudflaredFelisUnit = "/etc/systemd/system/cloudflared-felis.service"

// Use a dedicated nftables table to replace or remove the fence without touching unrelated rules.
const (
	felisEdgeTable     = "felis_edge"
	edgeFenceRulesPath = "/etc/felis/edge-fence.nft"
	edgeFenceUnitName  = "felis-edge-fence.service"
	edgeFenceUnitPath  = "/etc/systemd/system/" + edgeFenceUnitName
)

// Close the felis-api NodePort only after cloudflared reports ready to prevent admin lockout.
func applyCloudflareTunnel(ctx context.Context, tunnelToken, panelHost, adminHost string, adjust func(*config.AuthConfig), out io.Writer) error {
	if err := nodecontrol.ValidateCloudflareTunnelToken(tunnelToken); err != nil {
		return err
	}
	if adminHost == "" {
		return fmt.Errorf("admin hostname is required")
	}
	if err := deployCloudflareTunnelWorkloads(ctx, tunnelToken, out); err != nil {
		return err
	}
	if err := writeConnectionConfig(ctx, panelHost, adminHost, "cloudflare-tunnel", "CF-Connecting-IP", adjust); err != nil {
		return err
	}
	if err := restartAPIWithConfig(ctx); err != nil {
		return err
	}
	if err := setAPIServiceClusterIP(ctx); err != nil {
		return fmt.Errorf("close felis-api NodePort: %w", err)
	}
	if err := cleanupLegacyCloudflaredHost(ctx, out); err != nil {
		fmt.Fprintf(out, "warning: cleanup legacy host cloudflared: %v\n", err)
	}
	fmt.Fprintln(out, "Cloudflare Tunnel is active in k3s; felis-api switched to ClusterIP (origin NodePort closed)")
	return nil
}

func deployCloudflareTunnelWorkloads(ctx context.Context, tunnelToken string, out io.Writer) error {
	secretObj := &corev1.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      platform.CloudflaredSecretName,
			Namespace: platform.DefaultControlNamespace,
		},
		Type: corev1.SecretTypeOpaque,
		StringData: map[string]string{
			platform.CloudflaredTokenKey: tunnelToken,
		},
	}
	secretYAML, err := yaml.Marshal(secretObj)
	if err != nil {
		return fmt.Errorf("marshal cloudflared secret: %w", err)
	}
	if err := kubectlWithInput(ctx, secretYAML, "apply", "-f", "-"); err != nil {
		return fmt.Errorf("apply cloudflared secret: %w", err)
	}
	manifestsYAML, err := platform.RenderObjects(platform.CloudflaredObjects(platform.Params{
		ControlNamespace: platform.DefaultControlNamespace,
	}))
	if err != nil {
		return fmt.Errorf("render cloudflared manifests: %w", err)
	}
	if err := kubectlWithInput(ctx, manifestsYAML, "apply", "-f", "-"); err != nil {
		return fmt.Errorf("apply cloudflared manifests: %w", err)
	}
	fmt.Fprintln(out, "waiting for felis-cloudflared Deployment to connect to Cloudflare Edge...")
	if err := kubectl(ctx, "-n", platform.DefaultControlNamespace, "rollout", "status", "deployment/"+platform.CloudflaredName, "--timeout=120s"); err != nil {
		return fmt.Errorf("felis-cloudflared did not become ready (NodePort kept open to prevent lockout): %w", err)
	}
	return nil
}

func cleanupLegacyCloudflaredHost(ctx context.Context, out io.Writer) error {
	if _, err := os.Stat(cloudflaredFelisUnit); err == nil {
		if err := systemctl(ctx, "disable", "--now", "cloudflared-felis.service"); err != nil {
			return err
		}
		if err := os.Remove(cloudflaredFelisUnit); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := systemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
		fmt.Fprintln(out, "legacy cloudflared-felis.service stopped and removed")
	}
	if err := removeEdgeFence(ctx, edgeFenceRulesPath, edgeFenceUnitPath, systemctl); err != nil {
		return err
	}
	if _, err := exec.LookPath("nft"); err == nil {
		if err := unfenceOriginNodePort(ctx); err != nil {
			return err
		}
	}
	return nil
}

func setAPIServiceClusterIP(ctx context.Context) error {
	patch := `{"spec":{"type":"ClusterIP","externalTrafficPolicy":null,"ports":[{"name":"https","port":443,"targetPort":"https","protocol":"TCP","nodePort":null}]}}`
	return kubectl(ctx, "-n", platform.DefaultControlNamespace, "patch", "service", platform.SAAPI, "--type=merge", "-p", patch)
}

func restoreAPIServiceNodePort(ctx context.Context, nodePort int32) error {
	if nodePort < 30000 || nodePort > 32767 {
		nodePort = platform.DefaultPanelNodePort
	}
	patch := fmt.Sprintf(`{"spec":{"type":"NodePort","externalTrafficPolicy":"Local","ports":[{"name":"https","port":443,"targetPort":"https","protocol":"TCP","nodePort":%d}]}}`, nodePort)
	return kubectl(ctx, "-n", platform.DefaultControlNamespace, "patch", "service", platform.SAAPI, "--type=merge", "-p", patch)
}

func applyCloudflareEdge(ctx context.Context, result *cfsetup.Result, panelHost, adminHost, cloudflaredBin string) error {
	if result == nil || result.AccessAud == "" {
		return fmt.Errorf("edge result did not include an Access audience")
	}
	if adminHost == "" {
		return fmt.Errorf("admin hostname is required")
	}
	// cloudflared is the only way in once the NodePort is fenced, so the
	// visitor address it writes can key the sign-in rate limit.
	if err := writeConnectionConfig(ctx, panelHost, adminHost, result.AccessAud, "CF-Connecting-IP"); err != nil {
		return err
	}
	if err := applyFelisConfigSecret(ctx); err != nil {
		return err
	}
	if err := kubectl(ctx, "-n", "felis", "rollout", "restart", "deployment/felis-api"); err != nil {
		return err
	}
	if err := installCloudflaredService(ctx, cloudflaredBin, result.ConfigPath); err != nil {
		return err
	}
	if err := kubectl(ctx, "-n", "felis", "rollout", "status", "deployment/felis-api", "--timeout=180s"); err != nil {
		return err
	}
	// Fence the public NodePort only after the connector and origin are serving to prevent Access bypass.
	// Leave the port open if the tunnel cannot be verified; host recovery can remove the fence.
	nodePort := int32(setupPanelNodePort())
	if err := verifyConnectorServing(ctx, cloudflaredBin, result.TunnelID); err != nil {
		return fmt.Errorf("edge origin NOT fenced: tunnel connector not confirmed serving, so NodePort %d stays publicly reachable; verify the tunnel then re-run: %w", nodePort, err)
	}
	if err := fenceOriginNodePort(ctx, nodePort); err != nil {
		return fmt.Errorf("edge fence origin NodePort %d: %w", nodePort, err)
	}
	return nil
}

// Reverse-proxy mode takes down any Cloudflare edge, clears the Access audience and uses the owner's local session.
func applyReverseProxy(ctx context.Context, panelHost, adminHost string, adjust func(*config.AuthConfig), out io.Writer) error {
	if adminHost == "" {
		return fmt.Errorf("admin hostname is required")
	}
	if err := takeDownCloudflareEdge(ctx, out); err != nil {
		return err
	}
	var current config.AuthConfig
	if cfg, err := config.Load(hostSetupConfigPath); err == nil {
		current = cfg.Auth
	}
	if len(current.TrustedProxies) == 0 {
		if err := fenceOriginNodePort(ctx, int32(livePanelNodePort(ctx))); err != nil {
			return err
		}
	}
	if err := writeConnectionConfig(ctx, panelHost, adminHost, "", reverseProxyHeader(current), adjust); err != nil {
		return err
	}
	return restartAPIWithConfig(ctx)
}

// applyLocalAccess takes down any Cloudflare edge and serves the panel directly on its NodePort again.
func applyLocalAccess(ctx context.Context, panelHost, adminHost string, out io.Writer) error {
	if err := takeDownCloudflareEdge(ctx, out); err != nil {
		return err
	}
	if err := writeConnectionConfig(ctx, panelHost, adminHost, "", ""); err != nil {
		return err
	}
	return restartAPIWithConfig(ctx)
}

// localAccessSwitch returns the switch back to direct access, or nil when the host already serves the panel directly.
func localAccessSwitch(ctx context.Context) func(panelHost, adminHost string) error {
	cfg, err := config.Load(hostSetupConfigPath)
	if err == nil && cfg.Auth.DirectAccess() && !edgeRunning(ctx) {
		return nil
	}
	return func(panelHost, adminHost string) error {
		return applyLocalAccess(ctx, panelHost, adminHost, io.Discard)
	}
}

// edgeRunning reports an active in-cluster felis-cloudflared Deployment or legacy host service.
func edgeRunning(ctx context.Context) bool {
	if out, err := kubectlOutput(ctx, "-n", platform.DefaultControlNamespace, "get", "deployment", platform.CloudflaredName, "-o", "jsonpath={.status.readyReplicas}"); err == nil {
		if n, convErr := strconv.Atoi(strings.TrimSpace(string(out))); convErr == nil && n > 0 {
			return true
		}
	}
	const unit = "cloudflared-felis.service"
	return systemctl(ctx, "is-enabled", "--quiet", unit) == nil || systemctl(ctx, "is-active", "--quiet", unit) == nil
}

func restartAPIWithConfig(ctx context.Context) error {
	if err := applyFelisConfigSecret(ctx); err != nil {
		return err
	}
	if err := kubectl(ctx, "-n", "felis", "rollout", "restart", "deployment/felis-api"); err != nil {
		return err
	}
	return kubectl(ctx, "-n", "felis", "rollout", "status", "deployment/felis-api", "--timeout=180s")
}

// reverseProxyHeader keeps a client address header set by hand, else X-Forwarded-For, which Caddy, nginx and Traefik all append to.
func reverseProxyHeader(current config.AuthConfig) string {
	if current.AccessJWTAud == "" && current.ClientIPHeader != "" {
		return current.ClientIPHeader
	}
	return "X-Forwarded-For"
}

// An empty audience clears the old Cloudflare configuration in both host and Pod files; the host proxy's panel links follow the new access method.
func writeConnectionConfig(ctx context.Context, panelHost, adminHost, aud, clientIPHeader string, adjust ...func(*config.AuthConfig)) error {
	for _, path := range []string{hostSetupConfigPath, podSetupConfigPath} {
		if err := updateAuthConfig(path, panelHost, adminHost, aud, clientIPHeader, adjust...); err != nil {
			return err
		}
	}
	auth := config.AuthConfig{AccessJWTAud: aud, ClientIPHeader: clientIPHeader}
	return syncProxyPanelPort(defaultLinkPropsPath, panelLinkPort(auth, func() int { return livePanelNodePort(ctx) }))
}

// livePanelNodePort reads the NodePort from the felis-api Service, because node-control does not inherit the installer's setting.
func livePanelNodePort(ctx context.Context) int {
	out, err := kubectlOutput(ctx, "-n", "felis", "get", "service", "felis-api", "-o", "jsonpath={.spec.ports[0].nodePort}")
	if port, convErr := strconv.Atoi(strings.TrimSpace(string(out))); err == nil && convErr == nil && port > 0 {
		return port
	}
	return setupPanelNodePort()
}

const linkPropsPanelPort = "panel-port"

// syncProxyPanelPort records the port in the host proxy's felis-link.properties, which the proxy rereads per command; a proxy elsewhere is skipped.
func syncProxyPanelPort(path string, port int) error {
	want := ""
	if port != 0 {
		want = strconv.Itoa(port)
	}
	have, err := readKeyValues(path, linkPropsPanelPort)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil || have[linkPropsPanelPort] == want {
		return err
	}
	return setKeyValueLines(path, "=", [][2]string{{linkPropsPanelPort, want}})
}

// updateAuthConfig applies adjust last, so the panel's Access application and proxy ranges override the mode defaults.
func updateAuthConfig(path, panelHost, adminHost, aud, clientIPHeader string, adjust ...func(*config.AuthConfig)) error {
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if panelHost != "" {
		cfg.Auth.PanelHostname = panelHost
	}
	cfg.Auth.AdminHostname = adminHost
	cfg.Auth.AccessJWTAud = aud
	if aud == "" {
		cfg.Auth.AccessTeamDomain = ""
	}
	cfg.Auth.ClientIPHeader = clientIPHeader
	switch {
	case clientIPHeader == "CF-Connecting-IP":
		cfg.Auth.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	case aud != "" || clientIPHeader != "":
		if len(cfg.Auth.TrustedProxies) == 0 || isManagedDefaultTrustedProxies(cfg.Auth.TrustedProxies) {
			cfg.Auth.TrustedProxies = defaultReverseProxyCIDRs(nil, os.Getenv("FELIS_HOST_IP"))
		}
	default:
		if isManagedDefaultTrustedProxies(cfg.Auth.TrustedProxies) {
			cfg.Auth.TrustedProxies = nil
		}
	}
	for _, f := range adjust {
		if f != nil {
			f(&cfg.Auth)
		}
	}
	return writeConfig(path, cfg)
}

func writeConfig(path string, cfg *config.Config) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".felis-*.toml")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if err := toml.NewEncoder(tmp).Encode(cfg); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// Refresh workload configuration replicas after updating the control-plane Secret.
func applyFelisConfigSecret(ctx context.Context) error {
	out, err := kubectlOutput(ctx,
		"-n", "felis", "create", "secret", "generic", "felis-config",
		"--from-file=felis.toml="+podSetupConfigPath,
		"--dry-run=client", "-o", "yaml",
	)
	if err != nil {
		return err
	}
	if err := kubectlWithInput(ctx, out, "apply", "-f", "-"); err != nil {
		return err
	}
	if err := replicateFelisConfigToWorkloadNamespace(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "felis setup: warning: the control-plane config is applied, but the workload-namespace mirror could not be refreshed (%v); re-run felis setup once that is fixed\n", err)
	}
	return nil
}

// Replace the workload Secret rather than retaining stale settings; skip identical or unset namespaces.
func replicateFelisConfigToWorkloadNamespace(ctx context.Context) error {
	cfg, err := config.Load(hostSetupConfigPath)
	if err != nil {
		return err
	}
	ns := cfg.K8s.Namespace
	if ns == "" || ns == "felis" {
		return nil
	}
	manifest, err := kubectlOutput(ctx,
		"-n", ns, "create", "secret", "generic", "felis-config",
		"--from-file=felis.toml="+podSetupConfigPath,
		"--dry-run=client", "-o", "yaml",
	)
	if err != nil {
		return fmt.Errorf("render felis-config for %s: %w", ns, err)
	}
	if err := kubectlWithInput(ctx, manifest, "-n", ns, "apply", "-f", "-"); err != nil {
		return fmt.Errorf("replicate felis-config to %s: %w", ns, err)
	}
	return nil
}

func installCloudflaredService(ctx context.Context, cloudflaredBin, configPath string) error {
	if cloudflaredBin == "" {
		return fmt.Errorf("cloudflared binary path is empty")
	}
	if configPath == "" {
		return fmt.Errorf("cloudflared config path is empty")
	}
	unit := fmt.Sprintf(`[Unit]
Description=Felis Cloudflare Tunnel
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s --config %s tunnel run
Restart=on-failure
RestartSec=5s

[Install]
WantedBy=multi-user.target
`, cloudflaredBin, configPath)
	if err := os.WriteFile(cloudflaredFelisUnit, []byte(unit), 0o644); err != nil {
		return err
	}
	if err := systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	return systemctl(ctx, "enable", "--now", "cloudflared-felis.service")
}

func kubectl(ctx context.Context, args ...string) error {
	_, err := kubectlOutput(ctx, args...)
	return err
}

func kubectlWithInput(ctx context.Context, input []byte, args ...string) error {
	_, err := runK3sKubectl(ctx, input, args...)
	return err
}

func kubectlOutput(ctx context.Context, args ...string) ([]byte, error) {
	return runK3sKubectl(ctx, nil, args...)
}

func runK3sKubectl(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	fullArgs := append([]string{"kubectl"}, args...)
	cmd := exec.CommandContext(ctx, "k3s", fullArgs...)
	cmd.Env = append(os.Environ(), "KUBECONFIG="+hostBootstrapKubeconfigPath)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("k3s %v: %w: %s", fullArgs, err, string(out))
	}
	return out, nil
}

func systemctl(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %v: %w: %s", args, err, string(out))
	}
	return nil
}

// Filter the NodePort before kube-proxy DNAT; declare-then-delete keeps nft -f idempotent.
func originFenceRuleset(nodePort int32) string {
	return fmt.Sprintf(`table inet %s
delete table inet %s
table inet %s {
	chain prerouting {
		type filter hook prerouting priority -300; policy accept;
		iif "lo" accept
		tcp dport %d drop
	}
}
`, felisEdgeTable, felisEdgeTable, felisEdgeTable, nodePort)
}

func edgeFenceUnit(nftBin, rulesPath string) string {
	return fmt.Sprintf(`[Unit]
Description=Felis Cloudflare edge origin NodePort fence
After=network-pre.target firewalld.service nftables.service
Before=k3s.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=%s -f %s

[Install]
WantedBy=multi-user.target
`, nftBin, rulesPath)
}

func installEdgeFence(ctx context.Context, nodePort int32, nftBin, rulesPath, unitPath string, runSystemctl func(context.Context, ...string) error) error {
	if nodePort <= 0 {
		return fmt.Errorf("fence origin: invalid node port %d", nodePort)
	}
	if strings.TrimSpace(nftBin) == "" {
		return fmt.Errorf("fence origin: nft binary path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(rulesPath), 0o755); err != nil {
		return fmt.Errorf("fence origin: create rules directory: %w", err)
	}
	if err := os.WriteFile(rulesPath, []byte(originFenceRuleset(nodePort)), 0o600); err != nil {
		return fmt.Errorf("fence origin: write %s: %w", rulesPath, err)
	}
	if err := os.Chmod(rulesPath, 0o600); err != nil {
		return fmt.Errorf("fence origin: chmod %s: %w", rulesPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
		return fmt.Errorf("fence origin: create unit directory: %w", err)
	}
	if err := os.WriteFile(unitPath, []byte(edgeFenceUnit(nftBin, rulesPath)), 0o644); err != nil {
		return fmt.Errorf("fence origin: write %s: %w", unitPath, err)
	}
	if err := runSystemctl(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("fence origin: %w", err)
	}
	if err := runSystemctl(ctx, "enable", edgeFenceUnitName); err != nil {
		return fmt.Errorf("fence origin: %w", err)
	}
	if err := runSystemctl(ctx, "restart", edgeFenceUnitName); err != nil {
		return fmt.Errorf("fence origin: %w", err)
	}
	return nil
}

func removeEdgeFence(ctx context.Context, rulesPath, unitPath string, runSystemctl func(context.Context, ...string) error) error {
	if _, err := os.Stat(unitPath); err == nil {
		if err := runSystemctl(ctx, "disable", "--now", edgeFenceUnitName); err != nil {
			return err
		}
		if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := runSystemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
	}
	if err := os.Remove(rulesPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func fenceOriginNodePort(ctx context.Context, nodePort int32) error {
	if nodePort <= 0 {
		return fmt.Errorf("fence origin: invalid node port %d", nodePort)
	}
	nftBin, err := exec.LookPath("nft")
	if err != nil {
		return fmt.Errorf("fence origin: `nft` not found — cannot close public access to NodePort %d; install nftables or restrict the port manually: %w", nodePort, err)
	}
	return installEdgeFence(ctx, nodePort, nftBin, edgeFenceRulesPath, edgeFenceUnitPath, systemctl)
}

// unfenceOriginNodePort removes the fence, reopening the NodePort on all interfaces. It is the on-host break-glass if the tunnel dies, and it is idempotent. Integration-only.
func unfenceOriginNodePort(ctx context.Context) error {
	if _, err := exec.LookPath("nft"); err != nil {
		return fmt.Errorf("unfence origin: `nft` not found: %w", err)
	}
	cmd := exec.CommandContext(ctx, "nft", "delete", "table", "inet", felisEdgeTable)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.ToLower(string(out))
		// An absent table is the already-open state, not a failure.
		if strings.Contains(msg, "no such file") || strings.Contains(msg, "does not exist") {
			return nil
		}
		return fmt.Errorf("unfence origin: nft delete table inet %s: %w: %s", felisEdgeTable, err, string(out))
	}
	return nil
}

// Verify active edge connections before fencing the direct NodePort.
// Zero connections is retried, then surfaced, so a real failure is loud rather than silently skipping the fence.
func verifyConnectorServing(ctx context.Context, cloudflaredBin, tunnelID string) error {
	if strings.TrimSpace(tunnelID) == "" {
		return fmt.Errorf("tunnel id is required to verify the connector")
	}
	if cloudflaredBin == "" {
		cloudflaredBin = "cloudflared"
	}
	var lastErr error
	for attempt := range 10 {
		if attempt > 0 {
			if err := waitCtx(ctx, 3*time.Second); err != nil {
				return err
			}
		}
		cmd := exec.CommandContext(ctx, cloudflaredBin, "tunnel", "info", "--output", "json", tunnelID)
		out, err := cmd.CombinedOutput()
		if err != nil {
			lastErr = fmt.Errorf("cloudflared tunnel info: %w: %s", err, string(out))
			continue
		}
		if connectorConnCount(out) > 0 {
			return nil
		}
		lastErr = fmt.Errorf("tunnel %s reports no active connector connections yet", tunnelID)
	}
	return lastErr
}

// Accept both top-level conns and per-connector arrays; invalid JSON counts as zero connections.
func connectorConnCount(jsonOut []byte) int {
	var info struct {
		Conns      []json.RawMessage `json:"conns"`
		Connectors []struct {
			Conns []json.RawMessage `json:"conns"`
		} `json:"connectors"`
	}
	if err := json.Unmarshal(jsonOut, &info); err != nil {
		return 0
	}
	n := len(info.Conns)
	for _, c := range info.Connectors {
		n += len(c.Conns)
	}
	return n
}
