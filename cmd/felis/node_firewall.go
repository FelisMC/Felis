package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

// nodePeersFile records the peer list the host firewall last installed.
const nodePeersFile = "/etc/felis/node-peers"

type nodeFirewallSpec struct {
	main       bool
	pod        string
	apiIP      string
	controller string
	port       int
	v4, v6     []string
	c4, c6     []string
}

func nodeFirewall(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("node firewall", flag.ContinueOnError)
	fs.SetOutput(stderr)
	peers := fs.String("peers", "", "comma-separated exact node IP CIDRs")
	controllerPeers := fs.String("controller-peers", "", "comma-separated exact CIDRs of every controller (controller high availability): their API servers reach each node's kubelet, and on a controller their etcd and supervisor ports")
	controller := fs.String("controller-ip", "", "controller address (optionally :6443)")
	main := fs.Bool("controller", false, "A hosts the public API NodePort")
	pod := fs.String("pod-cidr", "10.42.0.0/16", "cluster Pod CIDR")
	dryRun := fs.Bool("dry-run", false, "print firewall scripts without installing")
	controlNS := fs.String("control-namespace", "felis", "controller namespace")
	minecraftNS := fs.String("namespace", "minecraft", "game namespace")
	apiIP := fs.String("api-service-ip", "10.43.0.1", "Kubernetes API Service IP")
	port := fs.Int("node-port", 30443, "API NodePort to block on workers before DNAT")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if host, _, err := net.SplitHostPort(*controller); err == nil {
		*controller = host
	}
	if net.ParseIP(*apiIP) == nil || net.ParseIP(*controller) == nil || *port < 30000 || *port > 32767 {
		fmt.Fprintln(stderr, "node firewall: controller IP and NodePort required")
		return 2
	}
	if _, _, err := net.ParseCIDR(*pod); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	v4, v6, err := exactPeers(*peers)
	if err != nil {
		fmt.Fprintln(stderr, "node firewall:", err)
		return 2
	}
	var c4, c6 []string
	if *controllerPeers != "" {
		if c4, c6, err = exactPeers(*controllerPeers); err != nil {
			fmt.Fprintln(stderr, "node firewall: controller peers:", err)
			return 2
		}
	}
	spec := nodeFirewallSpec{
		main: *main, pod: *pod, apiIP: *apiIP, controller: *controller,
		port: *port, v4: v4, v6: v6, c4: c4, c6: c6,
	}
	script := renderNodeFirewallScript(spec)
	if *dryRun {
		fmt.Fprint(stdout, script)
		if *main {
			fmt.Fprint(stdout, controlFirewallScript(*controlNS, *minecraftNS))
		}
		return 0
	}
	return installNodeFirewall(script, v4, v6, *main, *controlNS, *minecraftNS, stdout, stderr)
}

func renderNodeFirewallScript(spec nodeFirewallSpec) string {
	var sb strings.Builder
	sb.WriteString("#!/bin/bash\nset -euo pipefail\n")
	for _, f := range []struct {
		bin         string
		family      int
		peers       []string
		controllers []string
		metadata    string
	}{
		{"iptables", 4, spec.v4, spec.c4, "169.254.0.0/16"},
		{"ip6tables", 6, spec.v6, spec.c6, "fe80::/10"},
	} {
		if f.family == 6 && len(f.peers) == 0 {
			continue
		}
		renderFamilyFirewallRules(&sb, f.bin+" -w 10", f.family, f.peers, f.controllers, f.metadata, spec)
	}
	return sb.String()
}

func renderFamilyFirewallRules(sb *strings.Builder, b string, family int, peers, controllers []string, metadata string, spec nodeFirewallSpec) {
	sb.WriteString(b + " -N FELIS-HOST 2>/dev/null || true\n" + b + " -F FELIS-HOST\n")
	sb.WriteString(b + " -N FELIS-FORWARD 2>/dev/null || true\n" + b + " -F FELIS-FORWARD\n")
	sb.WriteString(b + " -t raw -N FELIS-NODEPORT 2>/dev/null || true\n" + b + " -t raw -F FELIS-NODEPORT\n")
	for _, c := range []struct{ table, parent, chain string }{
		{"filter", "INPUT", "FELIS-HOST"},
		{"filter", "FORWARD", "FELIS-FORWARD"},
		{"raw", "PREROUTING", "FELIS-NODEPORT"},
	} {
		sb.WriteString("while " + b + " -t " + c.table + " -D " + c.parent + " -j " + c.chain + " 2>/dev/null; do :; done\n" + b + " -t " + c.table + " -I " + c.parent + " 1 -j " + c.chain + "\n")
	}
	sb.WriteString(b + " -A FELIS-HOST -i lo -j RETURN\n")
	if spec.main {
		sb.WriteString(b + " -N FELIS-CONTROL 2>/dev/null || true\n" + b + " -A FELIS-HOST -j FELIS-CONTROL\n")
		sb.WriteString(b + " -t raw -N FELIS-CONTROL 2>/dev/null || true\n" + b + " -t raw -A FELIS-NODEPORT -j FELIS-CONTROL\n")
	}
	sb.WriteString(b + " -A FELIS-HOST -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN\n" + b + " -A FELIS-FORWARD -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN\n")

	if ipFamily(spec.pod) == family {
		renderPodDropRules(sb, b, family, peers, metadata, spec)
	}
	if !spec.main {
		sb.WriteString(b + " -t raw -A FELIS-NODEPORT -m addrtype --dst-type LOCAL -p tcp --dport " + strconv.Itoa(spec.port) + " -j DROP\n")
	}
	for _, p := range peers {
		sb.WriteString(b + " -A FELIS-HOST -s " + p + " -p udp --dport 51820:51821 -j RETURN\n")
	}
	sb.WriteString(b + " -A FELIS-HOST -p udp --dport 51820:51821 -j DROP\n")

	ctrlIP := net.ParseIP(spec.controller)
	if spec.main {
		for _, p := range peers {
			sb.WriteString(b + " -A FELIS-HOST -s " + p + " -p tcp --dport 6443 -j RETURN\n")
		}
	}
	if (ctrlIP.To4() != nil) == (family == 4) {
		sb.WriteString(b + " -A FELIS-HOST -s " + ctrlIP.String() + " -p tcp --dport 10250 -j RETURN\n")
	}
	// With controller high availability every controller's API server reaches the
	// kubelet, and the controllers reach each other's etcd and supervisor.
	for _, c := range controllers {
		sb.WriteString(b + " -A FELIS-HOST -s " + c + " -p tcp --dport 10250 -j RETURN\n")
		if spec.main {
			sb.WriteString(b + " -A FELIS-HOST -s " + c + " -p tcp -m multiport --dports 2379,2380,6444 -j RETURN\n")
		}
	}
	sb.WriteString(b + " -A FELIS-HOST -p tcp -m multiport --dports 6443,6444,10250,10255,2379,2380,5000,5001,15432 -j DROP\n")
}

func renderPodDropRules(sb *strings.Builder, b string, family int, peers []string, metadata string, spec nodeFirewallSpec) {
	sb.WriteString(b + " -A FELIS-HOST -s " + spec.pod + " -j DROP\n")
	// raw precedes DNAT and kube-router's filter ACCEPT rules. Block new
	// host connections while preserving established Velocity/RCON replies.
	sb.WriteString(b + " -t raw -A FELIS-NODEPORT -s " + spec.pod + " -m addrtype --dst-type LOCAL -p tcp --syn -j DROP\n")
	sb.WriteString(b + " -t raw -A FELIS-NODEPORT -s " + spec.pod + " -m addrtype --dst-type LOCAL -p udp -j DROP\n")
	if (net.ParseIP(spec.apiIP).To4() != nil) == (family == 4) {
		sb.WriteString(b + " -t raw -A FELIS-NODEPORT -s " + spec.pod + " -d " + spec.apiIP + " -p tcp --dport 443 --syn -j DROP\n")
	}
	sb.WriteString(b + " -t raw -A FELIS-NODEPORT -s " + spec.pod + " -m addrtype --dst-type LOCAL -p tcp --dport " + strconv.Itoa(spec.port) + " -j DROP\n")
	sb.WriteString(b + " -A FELIS-FORWARD -s " + spec.pod + " -d " + metadata + " -j DROP\n")
	sb.WriteString(b + " -t raw -A FELIS-NODEPORT -s " + spec.pod + " -d " + metadata + " -j DROP\n")
	for _, p := range peers {
		sb.WriteString(b + " -A FELIS-FORWARD -s " + spec.pod + " -d " + p + " -j DROP\n")
		sb.WriteString(b + " -t raw -A FELIS-NODEPORT -s " + spec.pod + " -d " + p + " -p tcp --syn -j DROP\n")
		sb.WriteString(b + " -t raw -A FELIS-NODEPORT -s " + spec.pod + " -d " + p + " -p udp -j DROP\n")
	}
}

func ipFamily(cidr string) int {
	ip, _, _ := net.ParseCIDR(cidr)
	if ip != nil && ip.To4() != nil {
		return 4
	}
	return 6
}

func installNodeFirewall(script string, v4, v6 []string, main bool, controlNS, minecraftNS string, stdout, stderr io.Writer) int {
	if err := os.MkdirAll("/etc/felis", 0700); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := os.WriteFile("/etc/felis/node-firewall.sh", []byte(script), 0700); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	// The installer reads this back on a rerun that passes no peers (bootstrap.sh
	// recall_distributed_settings), so updating a controller keeps its workers reachable.
	if err := os.WriteFile(nodePeersFile, []byte(strings.Join(append(v4, v6...), ",")+"\n"), 0600); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	unit := "[Unit]\nDescription=Felis host and NodePort isolation\nAfter=network-online.target firewalld.service ufw.service\nBefore=k3s.service k3s-agent.service\n[Service]\nType=oneshot\nExecStart=/etc/felis/node-firewall.sh\nRemainAfterExit=yes\n[Install]\nWantedBy=multi-user.target\n"
	if err := os.WriteFile("/etc/systemd/system/felis-node-firewall.service", []byte(unit), 0644); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if main {
		refresh := controlFirewallScript(controlNS, minecraftNS)
		if err := os.WriteFile("/etc/felis/control-firewall.sh", []byte(refresh), 0700); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		svc := "[Unit]\nDescription=Refresh exact controller Pod access to the apiserver\nAfter=k3s.service\n[Service]\nType=oneshot\nExecStart=/etc/felis/control-firewall.sh\n"
		timer := "[Unit]\nDescription=Track trusted controller Pods after rescheduling\n[Timer]\nOnBootSec=5s\nOnUnitActiveSec=5s\n[Install]\nWantedBy=timers.target\n"
		if err := os.WriteFile("/etc/systemd/system/felis-control-firewall.service", []byte(svc), 0644); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err := os.WriteFile("/etc/systemd/system/felis-control-firewall.timer", []byte(timer), 0644); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmds := []*exec.Cmd{
		exec.CommandContext(ctx, "systemctl", "daemon-reload"),
		exec.CommandContext(ctx, "systemctl", "enable", "felis-node-firewall.service"),
		exec.CommandContext(ctx, "bash", "/etc/felis/node-firewall.sh"),
	}
	if main {
		cmds = append(cmds, exec.CommandContext(ctx, "systemctl", "enable", "--now", "felis-control-firewall.timer"))
	}
	for _, cmd := range cmds {
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	return 0
}

// exactPeers splits a comma-separated list of exact host CIDRs by family.
func exactPeers(list string) (v4, v6 []string, err error) {
	for _, p := range strings.Split(list, ",") {
		ip, n, err := net.ParseCIDR(p)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid peer CIDR")
		}
		if ones, bits := n.Mask.Size(); ones != bits {
			return nil, nil, fmt.Errorf("only exact peer addresses accepted")
		}
		if ip.To4() != nil {
			v4 = append(v4, n.String())
		} else {
			v6 = append(v6, n.String())
		}
	}
	return v4, v6, nil
}

func controlFirewallScript(controlNS, minecraftNS string) string {
	return "#!/bin/bash\nset -euo pipefail\niptables -w 10 -F FELIS-CONTROL\niptables -w 10 -t raw -F FELIS-CONTROL\n/usr/local/bin/k3s kubectl --kubeconfig /etc/rancher/k3s/k3s.yaml get pods -A -o jsonpath='{range .items[*]}{.metadata.namespace}{\" \"}{.spec.serviceAccountName}{\" \"}{.status.podIP}{\"\\n\"}{end}' | while read -r ns sa ip; do\ncase \"$ns/$sa\" in " + shellQuote(controlNS+"/felis-api") + "|" + shellQuote(controlNS+"/felis-operator") + "|" + shellQuote(minecraftNS+"/felis-reaper") + "|kube-system/*) ;; *) continue;; esac\n[[ $ip =~ ^[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+$ ]] || continue\niptables -w 10 -A FELIS-CONTROL -s \"$ip/32\" -p tcp --dport 6443 -j ACCEPT\niptables -w 10 -t raw -A FELIS-CONTROL -s \"$ip/32\" -p tcp -m multiport --dports 443,6443 -j ACCEPT\niptables -w 10 -t raw -A FELIS-CONTROL -s \"$ip/32\" -p udp --dport 53 -j ACCEPT\niptables -w 10 -A FELIS-CONTROL -s \"$ip/32\" -p udp --dport 53 -j ACCEPT\ndone\n"
}
