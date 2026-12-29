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

	"felis.lolicon.best/internal/platform"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	k3sRegistriesFile = "/etc/rancher/k3s/registries.yaml"
	agentKubeconfig   = "/var/lib/rancher/k3s/agent/kubelet.kubeconfig"
)

func clusterRegistryHost(ns string) string { return "registry." + ns + ".svc:5000" }

// felisRegistries matches a registries.yaml as the installer and a join write it: a mirror of Docker Hub, the platform's registry or both.
var felisRegistries = regexp.MustCompile(`^mirrors:\n(  "?docker\.io"?:\n    endpoint:\n(?:      - "?https?://[^"\s]+"?\n)+)?(?:  "registry\.[^"\n]+":\n    endpoint:\n      - "[^"\n]+"\n)?$`)

// planRegistryMirror returns the registries.yaml to write, or "" when the mirror is already in place.
func planRegistryMirror(existing []byte, found bool, ns, ip string) (string, error) {
	host, endpoint := clusterRegistryHost(ns), "http://"+net.JoinHostPort(ip, "5000")
	if strings.Contains(string(existing), host) && strings.Contains(string(existing), endpoint) {
		return "", nil
	}
	hub := ""
	if found {
		parts := felisRegistries.FindSubmatch(existing)
		if parts == nil {
			return "", fmt.Errorf("%s has other settings; set %s -> %s in it and restart k3s-agent so servers can start on this worker", k3sRegistriesFile, host, endpoint)
		}
		hub = string(parts[1])
	}
	return fmt.Sprintf("mirrors:\n%s  %q:\n    endpoint:\n      - %q\n", hub, host, endpoint), nil
}

// mirrorClusterRegistry lets this worker's containerd pull server images from the controller's registry.
func mirrorClusterRegistry(ctx context.Context, controlNS string, stdout, stderr io.Writer) error {
	registry, err := waitRegistryService(ctx, controlNS)
	if err != nil {
		return err
	}
	ns, ip := registry.Namespace, registry.Spec.ClusterIP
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

func waitRegistryService(ctx context.Context, controlNS string) (*corev1.Service, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	for {
		svc, err := registryService(ctx, controlNS)
		if err == nil {
			return svc, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("read the registry Service address through the agent: %w", err)
		case <-time.After(3 * time.Second):
		}
	}
}

// registryService finds the platform registry in controlNS, or in the whole cluster when controlNS is empty.
func registryService(ctx context.Context, controlNS string) (*corev1.Service, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", agentKubeconfig)
	if err != nil {
		return nil, err
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	registry := labels.Set{platform.LabelName: "felis", platform.LabelComponent: "registry"}
	found, err := cs.CoreV1().Services(controlNS).List(ctx, metav1.ListOptions{LabelSelector: registry.String()})
	if err != nil {
		return nil, err
	}
	if len(found.Items) != 1 {
		return nil, fmt.Errorf("the cluster has %d Felis registry Services, want one; name the installation with --control-namespace", len(found.Items))
	}
	svc := &found.Items[0]
	if net.ParseIP(svc.Spec.ClusterIP) == nil {
		return nil, fmt.Errorf("registry Service has no cluster address")
	}
	return svc, nil
}
