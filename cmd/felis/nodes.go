package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	felis "felis.lolicon.best"
	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/distributed"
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
	server := fs.String("server", "", "A's https://address:6443 endpoint for join")
	tokenFile := fs.String("token-file", "", "CA-pinned bootstrap token file for join")
	registry := fs.String("registry-ip", "", "registry ClusterIP for join")
	peers := fs.String("peers", "", "comma-separated exact peer CIDRs for host firewall")
	external := fs.String("external-ip", "", "this worker's fixed external IP")
	serverToken := fs.String("server-token-file", "", "the cluster's server token, for join-controller")
	agentToken := fs.String("agent-token-file", "", "the cluster's agent token, for join-controller")
	etcBundle := fs.String("etc-bundle", "", "a tar of the first controller's /etc/felis, for join-controller")
	controllerPeers := fs.String("controller-peers", "", "comma-separated exact CIDRs of every controller, for join-controller")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	switch args[0] {
	case "token":
		return runNodeToken(ctx, *name, *out, *ttl, stdout, stderr)
	case "join-code":
		return runNodeJoinCode(ctx, *kubeconfig, *controlNS, *name, *server, *registry, *peers, *ttl, stdout, stderr)
	case "join":
		return runNodeBootstrap(ctx, "worker", []string{
			"FELIS_NODE_NAME=" + *name, "FELIS_SERVER_URL=" + *server, "FELIS_BOOTSTRAP_TOKEN_FILE=" + *tokenFile,
			"FELIS_REGISTRY_CLUSTER_IP=" + *registry, "FELIS_PEER_CIDRS=" + *peers, "FELIS_NODE_EXTERNAL_IP=" + *external,
		}, stdout, stderr)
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

func runNodeToken(ctx context.Context, name, out string, ttl time.Duration, stdout, stderr io.Writer) int {
	if name == "" || out == "" || ttl <= 0 || ttl > time.Hour {
		fmt.Fprintln(stderr, "node token: name, output file and lifetime <=1h required")
		return 2
	}
	cmd := exec.CommandContext(ctx, "k3s", "token", "create", "--ttl", ttl.String(), "--description", "Felis worker "+name)
	cmd.Stderr = stderr
	raw, err := cmd.Output()
	if err != nil {
		fmt.Fprintln(stderr, "node token: creation failed:", err)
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
	fmt.Fprintln(stdout, "limited bootstrap token written to", out)
	return 0
}

func runNodeBootstrap(ctx context.Context, mode string, extraEnv []string, stdout, stderr io.Writer) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cmd := exec.CommandContext(ctx, "bash", "-s")
	cmd.Stdin = strings.NewReader(felis.BootstrapScript())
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
		json.NewEncoder(stdout).Encode(nodes)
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
	if strings.TrimSpace(name) == "" || ttl <= 0 || ttl > time.Hour {
		fmt.Fprintln(stderr, "node join-code: --name and lifetime <=1h are required")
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
		if !foundCtrl && n.Labels["felis.node-restriction.kubernetes.io/role"] == "controller" {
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
		svc, err := cs.CoreV1().Services(controlNS).Get(ctx, "felis-registry", metav1.GetOptions{})
		if err != nil || strings.TrimSpace(svc.Spec.ClusterIP) == "" || svc.Spec.ClusterIP == "None" {
			fmt.Fprintln(stderr, "node join-code: could not read felis-registry ClusterIP; pass --registry-ip")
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
	fmt.Fprintf(stderr, "\nOn the worker host, run:\n  sudo FELIS_INSTALL_MODE=worker bash deploy/bootstrap.sh\nThen paste the join code above when prompted (valid for %s).\nAfter the worker joins, approve it from this controller or in the panel.\n", ttl)
	return 0
}
