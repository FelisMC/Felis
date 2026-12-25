package main

import (
	"bufio"
	"context"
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
)

func cmdNode(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "felis node: join (on a worker host) | approve -name <node> | fence [-yes] -name <node>")
		return 2
	}
	if inClusterPod() {
		return nodeInPod(args, stdout, stderr)
	}
	if args[0] != "join" {
		fmt.Fprintln(stderr, "felis node: a worker host runs only join; run the rest with the controller's felis command")
		return 2
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(stderr, "felis node join requires root/sudo")
		return 1
	}
	fs := flag.NewFlagSet("node join", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "stable worker node name")
	controlNS := fs.String("control-namespace", "", "namespace of the control plane; found in the cluster when empty")
	server := fs.String("server", "", "controller endpoint (IP or https://address:6443)")
	token := fs.String("token", "", "deprecated/disabled (use --token-file or stdin)")
	tokenFile := fs.String("token-file", "", "token file (pass '-' to read from stdin)")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	ctx, cancel := signalTimeout(15 * time.Minute)
	defer cancel()
	return runNativeWorkerJoin(ctx, *name, *server, *token, *tokenFile, *controlNS, stdout, stderr)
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
	stat, err := f.Stat()
	return err == nil && (stat.Mode()&os.ModeCharDevice) != 0
}

func readTrimmedLine(br *bufio.Reader) (string, error) {
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// readJoinToken reads stdin when tokenFile is "-" or empty.
func readJoinToken(tokenFile string, stdin *bufio.Reader, stderr io.Writer, interactive bool) (string, error) {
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
		if interactive {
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

const agentJoinWindow = 2 * time.Minute

// startAgent starts k3s-agent, which systemd counts as active only once it has joined, and reports the agent's own error when it does not join in time.
func startAgent(ctx context.Context, stdout, stderr io.Writer) error {
	since := time.Now()
	// A running agent stops first, so that it reads the new controller address.
	for _, args := range [][]string{{"stop"}, {"enable"}, {"start", "--no-block"}} {
		cmd := exec.CommandContext(ctx, "systemctl", append(args, "k3s-agent")...)
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("systemctl %s k3s-agent: %w", args[0], err)
		}
	}
	for time.Since(since) < agentJoinWindow {
		if exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", "k3s-agent").Run() == nil {
			return nil
		}
		if err := waitCtx(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("this worker has not joined after %s.\n  k3s-agent: %s\n"+
		"Check that the token has not expired (create a new one with: sudo felis node token), that this host reaches the controller on 6443/tcp, and that its name differs from every other node's (--name). Then run this command again",
		agentJoinWindow, lastAgentError(ctx, since))
}

// lastAgentError prints the last problem k3s-agent logged since the given time.
func lastAgentError(ctx context.Context, since time.Time) string {
	out, err := exec.CommandContext(ctx, "journalctl", "-u", "k3s-agent", "--since", since.Format(time.DateTime), "--no-pager", "-o", "cat").Output()
	if err != nil {
		return "its log could not be read; see: journalctl -u k3s-agent"
	}
	last := "no error in its log; see: journalctl -u k3s-agent"
	for line := range strings.Lines(string(out)) {
		if strings.Contains(line, "level=error") || strings.Contains(line, "level=fatal") || strings.Contains(line, "Waiting to retrieve") {
			last = strings.TrimSpace(line)
		}
	}
	return last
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
	tok, err := readJoinToken(tokenFile, reader, stderr, interactive)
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
	fmt.Fprintf(stderr, "Joining %s; this takes up to %s...\n", serverURL, agentJoinWindow)
	if err := startAgent(ctx, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "node join:", err)
		return 1
	}
	if err := mirrorClusterRegistry(ctx, controlNS, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "node join: the worker joined, but servers cannot start on it until it pulls from the platform registry:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Worker bound to %s and k3s-agent started. Approve this node in the Felis Web panel (Nodes -> Approve).\n", serverURL)
	return 0
}
