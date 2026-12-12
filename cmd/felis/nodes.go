package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	felis "felis.lolicon.best"
	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/platform"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func cmdNode(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "felis node: list | token | join-code | join | join-controller | approve | upgrade | firewall")
		return 2
	}
	if inClusterPod() {
		return nodeInPod(args, stdout, stderr)
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(stderr, "felis node requires root/sudo")
		return 1
	}
	if args[0] == "firewall" {
		return nodeFirewall(args[1:], stdout, stderr)
	}
	fs := flag.NewFlagSet("node "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "stable worker node name")
	kubeconfig := fs.String("kubeconfig", "/etc/rancher/k3s/k3s.yaml", "A's local administrator kubeconfig")
	ns := fs.String("namespace", platform.DefaultMinecraftNamespace, "world namespace")
	controlNS := fs.String("control-namespace", platform.DefaultControlNamespace, "controller namespace")
	image := fs.String("image", "", "Felis image to re-pull and use for admission probes")
	remote := fs.String("ssh-target", "", "SSH target of the trusted worker (normal SSH host verification applies)")
	out := fs.String("out", "", "token output file; never printed to stdout")
	ttl := fs.Duration("ttl", 10*time.Minute, "bootstrap token lifetime (maximum 1h)")
	server := fs.String("server", "", "controller endpoint (IP or https://address:6443) for join")
	token := fs.String("token", "", "deprecated/disabled (use --token-file or stdin)")
	tokenFile := fs.String("token-file", "", "token file for join (pass '-' to read from stdin)")
	registry := fs.String("registry-ip", "", "registry ClusterIP for join")
	peers := fs.String("peers", "", "comma-separated exact peer CIDRs for host firewall")
	external := fs.String("external-ip", "", "this worker's fixed external IP")
	serverToken := fs.String("server-token-file", "", "the cluster's server token, for join-controller")
	agentToken := fs.String("agent-token-file", "", "the cluster's agent token, for join-controller")
	etcBundle := fs.String("etc-bundle", "", "a tar of the first controller's /etc/felis, for join-controller")
	controllerPeers := fs.String("controller-peers", "", "comma-separated exact CIDRs of every controller, for join-controller")
	tokenID := fs.String("token-id", "", "bootstrap token ID, for reap-token")
	until := fs.String("until", "", "RFC 3339 time the token expires, for reap-token")
	existing := fs.String("existing", "", "comma-separated nodes that predate the token, for reap-token")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if args[0] == "reap-token" {
		return runReapToken(*kubeconfig, *tokenID, *until, *existing, stderr)
	}
	ctx, cancel := signalTimeout(15 * time.Minute)
	defer cancel()
	switch args[0] {
	case "token":
		return runNodeToken(ctx, *kubeconfig, *name, *out, *ttl, stdout, stderr)
	case "join-code":
		return runNodeJoinCode(ctx, *kubeconfig, *controlNS, *name, *server, *registry, *peers, *ttl, stdout, stderr)
	case "join":
		if *registry != "" || *peers != "" {
			return runNodeBootstrap(ctx, "worker", []string{
				"FELIS_NODE_NAME=" + *name, "FELIS_SERVER_URL=" + *server, "FELIS_BOOTSTRAP_TOKEN_FILE=" + *tokenFile,
				"FELIS_REGISTRY_CLUSTER_IP=" + *registry, "FELIS_PEER_CIDRS=" + *peers, "FELIS_NODE_EXTERNAL_IP=" + *external,
			}, stdout, stderr)
		}
		return runNativeWorkerJoin(ctx, *name, *server, *token, *tokenFile, *controlNS, stdout, stderr)
	case "join-controller":
		return runNodeBootstrap(ctx, "controller-join", []string{
			"FELIS_NODE_NAME=" + *name, "FELIS_SERVER_URL=" + *server, "FELIS_SERVER_TOKEN_FILE=" + *serverToken,
			"FELIS_AGENT_TOKEN_FILE=" + *agentToken, "FELIS_ETC_BUNDLE=" + *etcBundle, "FELIS_REGISTRY_CLUSTER_IP=" + *registry,
			"FELIS_PEER_CIDRS=" + *peers, "FELIS_CONTROLLER_PEERS=" + *controllerPeers, "FELIS_NODE_EXTERNAL_IP=" + *external,
		}, stdout, stderr)
	case "upgrade":
		// Runs on the worker, sent there by the controller's node-control: the installer's
		// worker-upgrade mode moves felis and k3s-agent to the controller's versions.
		return runNodeBootstrap(ctx, "worker-upgrade", []string{
			"FELIS_NODE_NAME=" + *name, "FELIS_SERVER_URL=" + *server, "FELIS_PEER_CIDRS=" + *peers,
		}, stdout, stderr)
	case "list", "approve":
		return runNodeClusterOp(ctx, args[0], *kubeconfig, *ns, *controlNS, *name, *image, *remote, stdout, stderr)
	default:
		fmt.Fprintln(stderr, "unknown node operation")
		return 2
	}
}

func validateNodeTokenTTL(ttl time.Duration) error {
	if ttl <= 0 || ttl > time.Hour {
		return errors.New("bootstrap token lifetime must be > 0 and <= 1h")
	}
	return nil
}

func runNodeToken(ctx context.Context, kubeconfig, name, out string, ttl time.Duration, stdout, stderr io.Writer) int {
	if name == "" || out == "" || validateNodeTokenTTL(ttl) != nil {
		fmt.Fprintln(stderr, "node token: name, output file and lifetime >0 and <=1h required")
		return 2
	}
	nodes, err := nodeLister(kubeconfig)(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "node token: list nodes:", err)
		return 1
	}
	cmd := exec.CommandContext(ctx, "k3s", "token", "create", "--ttl", ttl.String(), "--description", "Felis worker "+name)
	cmd.Stderr = stderr
	raw, err := cmd.Output()
	if err != nil {
		fmt.Fprintln(stderr, "node token: creation failed:", err)
		return 1
	}
	if err := startTokenReaper(kubeconfig, string(raw), ttl, nodes); err != nil {
		_ = revokeBootstrapToken(bootstrapTokenID(string(raw)))
		fmt.Fprintln(stderr, "node token: start the revoker:", err)
		return 1
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	f.Close()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintln(stdout, "single-use bootstrap token written to", out)
	return 0
}

func runNodeBootstrap(ctx context.Context, mode string, extraEnv []string, stdout, stderr io.Writer) int {
	script, err := felis.LegacyBootstrapScript()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cmd := exec.CommandContext(ctx, "bash", "-s")
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = append(os.Environ(), "FELIS_INSTALL_MODE="+mode, "FELIS_BOOTSTRAP_FROM_TUI=1", "FELIS_BOOTSTRAP_BINARY="+exe)
	cmd.Env = append(cmd.Env, extraEnv...)
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func runNodeClusterOp(ctx context.Context, op, kubeconfig, ns, controlNS, name, image, remote string, stdout, stderr io.Writer) int {
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	scheme := runtime.NewScheme()
	clientgoscheme.AddToScheme(scheme)
	v1alpha1.AddToScheme(scheme)
	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if op == "list" {
		m := &distributed.Manager{Client: cl, Namespace: ns}
		nodes, err := m.Nodes(ctx)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err := json.NewEncoder(stdout).Encode(nodes); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if name == "" || image == "" || remote == "" || strings.HasPrefix(remote, "-") {
		fmt.Fprintln(stderr, "node approve requires name, image and SSH target")
		return 2
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err = approveNode(ctx, cl, cs, ns, controlNS, name, image, remote, stdout); err != nil {
		fmt.Fprintln(stderr, "node remains quarantined:", err)
		return 1
	}
	return 0
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func exactCIDR(ip string) (string, error) {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return "", fmt.Errorf("invalid node address %q", ip)
	}
	if parsed.To4() != nil {
		return parsed.String() + "/32", nil
	}
	return parsed.String() + "/128", nil
}

const workerJoinCodePrefix = "felis-worker-v1:"

type workerJoinBundle struct {
	Name       string
	Server     string
	RegistryIP string
	Peers      string
	K3sVersion string
	Token      string
}

func encodeWorkerJoinCode(b workerJoinBundle) (string, error) {
	fields := [][2]string{
		{"NAME", strings.TrimSpace(b.Name)},
		{"SERVER", strings.TrimSpace(b.Server)},
		{"REGISTRY_IP", strings.TrimSpace(b.RegistryIP)},
		{"PEERS", strings.TrimSpace(b.Peers)},
		{"K3S_VERSION", strings.TrimSpace(b.K3sVersion)},
		{"TOKEN", strings.TrimSpace(b.Token)},
	}
	var sb strings.Builder
	for _, kv := range fields {
		if kv[1] == "" {
			return "", fmt.Errorf("worker join code missing %s", kv[0])
		}
		if strings.ContainsAny(kv[1], "\r\n") {
			return "", fmt.Errorf("worker join code field %s contains newline", kv[0])
		}
		sb.WriteString(kv[0])
		sb.WriteByte('=')
		sb.WriteString(kv[1])
		sb.WriteByte('\n')
	}
	return workerJoinCodePrefix + base64.StdEncoding.EncodeToString([]byte(sb.String())), nil
}

func parseWorkerJoinCode(code string) (workerJoinBundle, error) {
	code = strings.TrimSpace(code)
	if !strings.HasPrefix(code, workerJoinCodePrefix) {
		return workerJoinBundle{}, fmt.Errorf("join code must start with %q", workerJoinCodePrefix)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(code, workerJoinCodePrefix))
	if err != nil {
		return workerJoinBundle{}, fmt.Errorf("decode join code: %w", err)
	}
	var out workerJoinBundle
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return workerJoinBundle{}, fmt.Errorf("malformed join code line")
		}
		switch k {
		case "NAME":
			out.Name = v
		case "SERVER":
			out.Server = v
		case "REGISTRY_IP":
			out.RegistryIP = v
		case "PEERS":
			out.Peers = v
		case "K3S_VERSION":
			out.K3sVersion = v
		case "TOKEN":
			out.Token = v
		default:
			return workerJoinBundle{}, fmt.Errorf("unknown join code key %q", k)
		}
	}
	if out.Name == "" || out.Server == "" || out.RegistryIP == "" || out.Peers == "" || out.K3sVersion == "" || out.Token == "" {
		return workerJoinBundle{}, fmt.Errorf("incomplete join code")
	}
	return out, nil
}

func nodePrimaryIP(n corev1.Node) string {
	for _, kind := range []corev1.NodeAddressType{corev1.NodeExternalIP, corev1.NodeInternalIP} {
		for _, addr := range n.Status.Addresses {
			if addr.Type == kind && strings.TrimSpace(addr.Address) != "" {
				return strings.TrimSpace(addr.Address)
			}
		}
	}
	return ""
}

func runNodeJoinCode(ctx context.Context, kubeconfig, controlNS, name, serverOverride, registryOverride, peersOverride string, ttl time.Duration, stdout, stderr io.Writer) int {
	if strings.TrimSpace(name) == "" || validateNodeTokenTTL(ttl) != nil {
		fmt.Fprintln(stderr, "node join-code: --name and lifetime >0 and <=1h are required")
		return 2
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		fmt.Fprintln(stderr, "node join-code:", err)
		return 1
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "node join-code:", err)
		return 1
	}
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		fmt.Fprintln(stderr, "node join-code: list nodes:", err)
		return 1
	}
	if len(nodes.Items) == 0 {
		fmt.Fprintln(stderr, "node join-code: no nodes found in cluster")
		return 1
	}
	var ctrl corev1.Node
	foundCtrl := false
	var peerCIDRs []string
	seenPeer := map[string]bool{}
	for _, n := range nodes.Items {
		if ip := nodePrimaryIP(n); ip != "" {
			if cidr, err := exactCIDR(ip); err == nil && !seenPeer[cidr] {
				seenPeer[cidr] = true
				peerCIDRs = append(peerCIDRs, cidr)
			}
		}
		if !foundCtrl && n.Labels[placement.LabelRole] == placement.RoleController {
			ctrl = n
			foundCtrl = true
		}
	}
	if !foundCtrl {
		ctrl = nodes.Items[0]
	}
	server := strings.TrimSpace(serverOverride)
	if server == "" {
		ip := nodePrimaryIP(ctrl)
		if ip == "" {
			fmt.Fprintln(stderr, "node join-code: could not determine controller IP; pass --server")
			return 1
		}
		server = "https://" + net.JoinHostPort(ip, "6443")
	}
	registryIP := strings.TrimSpace(registryOverride)
	if registryIP == "" {
		svc, err := cs.CoreV1().Services(controlNS).Get(ctx, "registry", metav1.GetOptions{})
		if err != nil || strings.TrimSpace(svc.Spec.ClusterIP) == "" || svc.Spec.ClusterIP == "None" {
			fmt.Fprintln(stderr, "node join-code: could not read registry ClusterIP; pass --registry-ip")
			return 1
		}
		registryIP = strings.TrimSpace(svc.Spec.ClusterIP)
	}
	peers := strings.TrimSpace(peersOverride)
	if peers == "" {
		peers = strings.Join(peerCIDRs, ",")
	}
	k3sVersion := strings.TrimSpace(ctrl.Status.NodeInfo.KubeletVersion)
	if k3sVersion == "" {
		fmt.Fprintln(stderr, "node join-code: could not determine controller k3s version")
		return 1
	}
	cmd := exec.CommandContext(ctx, "k3s", "token", "create", "--ttl", ttl.String(), "--description", "Felis worker "+name)
	cmd.Stderr = stderr
	rawTok, err := cmd.Output()
	if err != nil {
		fmt.Fprintln(stderr, "node join-code: k3s token create failed:", err)
		return 1
	}
	if err := startTokenReaper(kubeconfig, string(rawTok), ttl, nodes.Items); err != nil {
		_ = revokeBootstrapToken(bootstrapTokenID(string(rawTok)))
		fmt.Fprintln(stderr, "node join-code: start the revoker:", err)
		return 1
	}
	code, err := encodeWorkerJoinCode(workerJoinBundle{
		Name:       name,
		Server:     server,
		RegistryIP: registryIP,
		Peers:      peers,
		K3sVersion: k3sVersion,
		Token:      strings.TrimSpace(string(rawTok)),
	})
	if err != nil {
		fmt.Fprintln(stderr, "node join-code:", err)
		return 1
	}
	fmt.Fprintln(stdout, code)
	fmt.Fprintf(stderr, "\nOn the worker host, install worker software and bind to this controller:\n  curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --worker\n  sudo felis node join\nJoin token valid for %s and revoked once the worker joins. Then approve the worker in the panel.\n", ttl)
	return 0
}

func normalizeControllerURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("controller address is required")
	}
	if !strings.Contains(s, "://") {
		if strings.Contains(s, ":") && !strings.HasPrefix(s, "[") {
			s = "https://" + s
		} else {
			s = "https://" + net.JoinHostPort(strings.Trim(s, "[]"), "6443")
		}
	}
	if !strings.HasPrefix(s, "https://") {
		return "", fmt.Errorf("controller address must use https:// (got %q)", s)
	}
	return s, nil
}

func writeWorkerAgentConfig(configDir, tokenPath, nodeName, serverURL, token string) error {
	if err := os.MkdirAll(configDir, 0o750); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(tokenPath), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(tokenPath, []byte(strings.TrimSpace(token)+"\n"), 0o600); err != nil {
		return err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "server: %q\n", serverURL)
	if nodeName != "" {
		fmt.Fprintf(&sb, "node-name: %q\n", nodeName)
	}
	fmt.Fprintf(&sb, "token-file: %q\n", tokenPath)
	sb.WriteString("node-taint:\n  - \"felis.lolicon.best/unapproved=true:NoSchedule\"\n")
	return os.WriteFile(filepath.Join(configDir, "10-felis-worker.yaml"), []byte(sb.String()), 0o600)
}

func isInteractiveInput(f *os.File) bool {
	if f == nil {
		return false
	}
	stat, err := f.Stat()
	return err == nil && (stat.Mode()&os.ModeCharDevice) != 0
}

func readTrimmedLine(r io.Reader) (string, error) {
	if r == nil {
		return "", nil
	}
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReader(r)
	}
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// readJoinToken enforces file/stdin secret delivery and rejects argv --token.
func readJoinToken(tokenArg, tokenFile string, stdin io.Reader, stderr io.Writer, interactive bool) (string, error) {
	if strings.TrimSpace(tokenArg) != "" {
		return "", errors.New("--token is disabled because command arguments expose secrets in process lists; use --token-file or stdin")
	}
	var tok string
	switch tf := strings.TrimSpace(tokenFile); {
	case tf == "-":
		line, err := readTrimmedLine(stdin)
		if err != nil {
			return "", fmt.Errorf("read token from stdin: %w", err)
		}
		tok = line
	case tf != "":
		raw, err := os.ReadFile(tf)
		if err != nil {
			return "", fmt.Errorf("read token-file: %w", err)
		}
		tok = strings.TrimSpace(string(raw))
	default:
		if interactive && stderr != nil {
			fmt.Fprint(stderr, "Controller join token: ")
		}
		line, err := readTrimmedLine(stdin)
		if err != nil {
			return "", fmt.Errorf("read token: %w", err)
		}
		tok = line
	}
	if tok == "" {
		return "", errors.New("token is required (pass --token-file <path>, --token-file -, or provide via stdin)")
	}
	return tok, nil
}

func runNativeWorkerJoin(ctx context.Context, name, server, token, tokenFile, controlNS string, stdout, stderr io.Writer) int {
	if strings.TrimSpace(token) != "" {
		fmt.Fprintln(stderr, "node join: --token is disabled because command arguments expose secrets in process lists; use --token-file or stdin")
		return 2
	}
	reader := bufio.NewReader(os.Stdin)
	interactive := isInteractiveInput(os.Stdin)
	if strings.TrimSpace(server) == "" {
		if interactive {
			fmt.Fprint(stderr, "Controller address (IP or https://host:6443): ")
		}
		line, err := readTrimmedLine(reader)
		if err != nil {
			fmt.Fprintln(stderr, "node join: read server address:", err)
			return 1
		}
		server = line
	}
	serverURL, err := normalizeControllerURL(server)
	if err != nil {
		fmt.Fprintln(stderr, "node join:", err)
		return 2
	}
	tok, err := readJoinToken(token, tokenFile, reader, stderr, interactive)
	if err != nil {
		fmt.Fprintln(stderr, "node join:", err)
		return 2
	}
	if err := writeWorkerAgentConfig("/etc/rancher/k3s/config.yaml.d", "/etc/rancher/k3s/felis-worker-token", strings.TrimSpace(name), serverURL, tok); err != nil {
		fmt.Fprintln(stderr, "node join: write k3s-agent config:", err)
		return 1
	}
	if err := allowControllerVXLAN(ctx, serverURL, stderr); err != nil {
		fmt.Fprintln(stderr, "node join:", err)
		return 1
	}
	// A restart makes a running agent read the new controller address.
	for _, verb := range []string{"enable", "restart"} {
		cmd := exec.CommandContext(ctx, "systemctl", verb, "k3s-agent")
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(stderr, "node join: start k3s-agent:", err)
			return 1
		}
	}
	if err := mirrorClusterRegistry(ctx, controlNS, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "node join: the worker joined, but servers cannot start on it until it pulls from the platform registry:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Worker bound to %s and k3s-agent started. Approve this node in the Felis Web panel (Nodes -> Approve).\n", serverURL)
	return 0
}
