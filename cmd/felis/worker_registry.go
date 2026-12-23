package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	k3sRegistriesFile = "/etc/rancher/k3s/registries.yaml"
	agentKubeconfig   = "/var/lib/rancher/k3s/agent/kubelet.kubeconfig"
)

func clusterRegistryHost(ns string) string { return "registry." + ns + ".svc:5000" }

// felisRegistries matches a registries.yaml that holds nothing but the mirror a join wrote.
var felisRegistries = regexp.MustCompile(`^mirrors:\n  "[^"\n]+":\n    endpoint:\n      - "[^"\n]+"\n$`)

// planRegistryMirror returns the registries.yaml to write, or "" when the mirror is already in place.
func planRegistryMirror(existing []byte, found bool, ns, ip string) (string, error) {
	host, endpoint := clusterRegistryHost(ns), "http://"+net.JoinHostPort(ip, "5000")
	if strings.Contains(string(existing), host) && strings.Contains(string(existing), endpoint) {
		return "", nil
	}
	if !found || felisRegistries.Match(existing) {
		return fmt.Sprintf("mirrors:\n  %q:\n    endpoint:\n      - %q\n", host, endpoint), nil
	}
	return "", fmt.Errorf("%s has other mirrors; set %s -> %s in it and restart k3s-agent so servers can start on this worker", k3sRegistriesFile, host, endpoint)
}

// mirrorClusterRegistry lets this worker's containerd pull server images from the controller's registry.
func mirrorClusterRegistry(ctx context.Context, ns string, stdout, stderr io.Writer) error {
	ip, err := waitRegistryClusterIP(ctx, ns)
	if err != nil {
		return err
	}
	existing, err := os.ReadFile(k3sRegistriesFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	content, err := planRegistryMirror(existing, err == nil, ns, ip)
	if err != nil || content == "" {
		return err
	}
	if err := writeHostCredential(k3sRegistriesFile, content); err != nil {
		return fmt.Errorf("write %s: %w", k3sRegistriesFile, err)
	}
	fmt.Fprintf(stdout, "Restarting k3s-agent to pull %s through %s.\n", clusterRegistryHost(ns), ip)
	cmd := exec.CommandContext(ctx, "systemctl", "restart", "k3s-agent")
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

func waitRegistryClusterIP(ctx context.Context, ns string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	for {
		ip, err := registryClusterIP(ctx, ns)
		if err == nil {
			return ip, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("read the registry Service address through the agent: %w", err)
		case <-time.After(3 * time.Second):
		}
	}
}

func registryClusterIP(ctx context.Context, ns string) (string, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", agentKubeconfig)
	if err != nil {
		return "", err
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return "", err
	}
	svc, err := cs.CoreV1().Services(ns).Get(ctx, "registry", metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	if net.ParseIP(svc.Spec.ClusterIP) == nil {
		return "", fmt.Errorf("registry Service has no cluster address")
	}
	return svc.Spec.ClusterIP, nil
}
