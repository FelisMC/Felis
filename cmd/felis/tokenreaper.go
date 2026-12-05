package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const tokenReapPoll = 2 * time.Second

// startTokenReaper detaches `felis node reap-token`, which revokes the bootstrap token once a node outside existing is Ready, or when the token expires.
func startTokenReaper(kubeconfig, token string, ttl time.Duration, existing []corev1.Node) error {
	id := bootstrapTokenID(token)
	if id == "" {
		return errors.New("the bootstrap token has no ID")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	names := make([]string, 0, len(existing))
	for _, n := range existing {
		names = append(names, n.Name)
	}
	args := []string{"node", "reap-token", "--kubeconfig", kubeconfig, "--token-id", id,
		"--until", time.Now().Add(ttl).UTC().Format(time.RFC3339), "--existing", strings.Join(names, ",")}
	if run, err := exec.LookPath("systemd-run"); err == nil {
		if _, err := os.Stat("/run/systemd/system"); err == nil {
			return exec.Command(run, append([]string{"--quiet", "--no-block", "--collect", "--unit=felis-token-reap-" + id, exe}, args...)...).Run()
		}
	}
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func runReapToken(kubeconfig, id, until, existing string, stderr io.Writer) int {
	deadline, err := time.Parse(time.RFC3339, until)
	if id == "" || err != nil {
		fmt.Fprintln(stderr, "node reap-token: --token-id and an RFC 3339 --until are required")
		return 2
	}
	known := map[string]bool{}
	for _, name := range strings.Split(existing, ",") {
		known[name] = true
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	waitForNewReadyNode(ctx, nodeLister(kubeconfig), known, tokenReapPoll)
	cancel()
	if err := revokeBootstrapToken(id); err != nil {
		fmt.Fprintln(stderr, "node reap-token:", err)
		return 1
	}
	return 0
}

// nodeLister lists the cluster's nodes, or always fails when kubeconfig is unusable.
func nodeLister(kubeconfig string) func(context.Context) ([]corev1.Node, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	var cs *kubernetes.Clientset
	if err == nil {
		cs, err = kubernetes.NewForConfig(cfg)
	}
	if err != nil {
		return func(context.Context) ([]corev1.Node, error) { return nil, err }
	}
	return func(ctx context.Context) ([]corev1.Node, error) {
		nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, err
		}
		return nodes.Items, nil
	}
}

// waitForNewReadyNode returns once a node outside known is Ready, or when ctx ends.
func waitForNewReadyNode(ctx context.Context, list func(context.Context) ([]corev1.Node, error), known map[string]bool, poll time.Duration) {
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		nodes, _ := list(ctx)
		for _, n := range nodes {
			if !known[n.Name] && nodeReady(n) {
				return
			}
		}
	}
}

func revokeBootstrapToken(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "k3s", "token", "delete", id).CombinedOutput(); err != nil {
		return fmt.Errorf("k3s token delete %s: %w: %s", id, err, strings.TrimSpace(string(out)))
	}
	return nil
}
