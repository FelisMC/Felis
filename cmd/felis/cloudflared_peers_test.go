package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/platform"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type countingPodReader struct {
	client.Reader
	listCalls atomic.Int32
	listErr   error
}

func (r *countingPodReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	r.listCalls.Add(1)
	if r.listErr != nil {
		return r.listErr
	}
	return r.Reader.List(ctx, list, opts...)
}

func TestCloudflaredPeerCache(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)

	runningCF := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cf-1",
			Namespace: "felis",
			Labels:    map[string]string{platform.LabelName: "felis", platform.LabelComponent: platform.ComponentCloudflared},
		},
		Status: corev1.PodStatus{
			Phase:  corev1.PodRunning,
			PodIP:  "10.42.0.12",
			PodIPs: []corev1.PodIP{{IP: "10.42.0.12"}, {IP: "fd00::12"}},
		},
	}
	pendingCF := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "cf-pending",
			Namespace: "felis",
			Labels:    map[string]string{platform.LabelName: "felis", platform.LabelComponent: platform.ComponentCloudflared},
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending, PodIP: "10.42.0.13"},
	}
	otherPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "api-1",
			Namespace: "felis",
			Labels:    map[string]string{platform.LabelName: "felis", platform.LabelComponent: platform.ComponentAPI},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.42.0.99"},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(runningCF, pendingCF, otherPod).Build()
	reader := &countingPodReader{Reader: cl}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	cache := newCloudflaredPeerCache(reader, "felis")
	cache.now = func() time.Time { return now }

	if !cache.Contains(netip.MustParseAddr("10.42.0.12")) || !cache.Contains(netip.MustParseAddr("fd00::12")) {
		t.Fatal("expected running cloudflared v4 and v6 IPs to be trusted")
	}
	if cache.Contains(netip.MustParseAddr("10.42.0.13")) {
		t.Fatal("pending cloudflared pod IP must not be trusted")
	}
	if cache.Contains(netip.MustParseAddr("10.42.0.99")) {
		t.Fatal("non-cloudflared pod IP must not be trusted")
	}
	if reader.listCalls.Load() != 1 {
		t.Fatalf("expected 1 K8s List call inside miss cooldown, got %d", reader.listCalls.Load())
	}

	// After 1s miss cooldown, an unknown IP triggers a refresh, whereas after 5s TTL expired pods fail closed on list outage.
	now = now.Add(cloudflaredPeerMissCooldown + 100*time.Millisecond)
	if cache.Contains(netip.MustParseAddr("10.42.0.99")) {
		t.Fatal("non-cloudflared pod IP trusted after refresh")
	}
	if reader.listCalls.Load() != 2 {
		t.Fatalf("expected 2nd List call after miss cooldown, got %d", reader.listCalls.Load())
	}

	reader.listErr = errors.New("apiserver unreachable")
	now = now.Add(cloudflaredPeerCacheTTL + time.Second)
	if cache.Contains(netip.MustParseAddr("10.42.0.12")) {
		t.Fatal("expected expired cache to fail closed when apiserver is unreachable")
	}
}

func TestTunnelModeDropsLegacyPodNetworkTrust(t *testing.T) {
	legacy := config.AuthConfig{AccessJWTAud: "cloudflare-tunnel", ClientIPHeader: "CF-Connecting-IP", TrustedProxies: []string{"10.42.0.0/16", "127.0.0.1/32"}}
	dropManagedProxyTrustInTunnelMode(&legacy, true)
	if legacy.HasNonLoopbackTrustedProxy() {
		t.Fatalf("legacy cloudflare trust %v survived; any pod could set CF-Connecting-IP", legacy.TrustedProxies)
	}
	custom := config.AuthConfig{AccessJWTAud: "cloudflare-tunnel", TrustedProxies: []string{"203.0.113.0/24"}}
	dropManagedProxyTrustInTunnelMode(&custom, true)
	if len(custom.TrustedProxies) != 1 || custom.TrustedProxies[0] != "203.0.113.0/24" {
		t.Fatalf("operator-chosen trust = %v, want it kept", custom.TrustedProxies)
	}
}

func TestCheckTrustedProxyConfig(t *testing.T) {
	var buf bytes.Buffer
	if err := checkTrustedProxyConfig(config.AuthConfig{ClientIPHeader: "X-Forwarded-For"}, false, true, &buf, "felis api"); err == nil {
		t.Fatal("expected error in k8s when client_ip_header is set without non-loopback trusted proxies")
	}
	if err := checkTrustedProxyConfig(config.AuthConfig{ClientIPHeader: "CF-Connecting-IP", AccessJWTAud: "cloudflare-tunnel"}, true, true, &buf, "felis api"); err != nil {
		t.Fatalf("cloudflare mode with dynamic peer check failed: %v", err)
	}
	if err := checkTrustedProxyConfig(config.AuthConfig{ClientIPHeader: "X-Forwarded-For", TrustedProxies: []string{"10.42.0.1/32"}}, false, true, &buf, "felis api"); err != nil {
		t.Fatalf("reverse proxy with CNI gateway failed: %v", err)
	}
	buf.Reset()
	if err := checkTrustedProxyConfig(config.AuthConfig{ClientIPHeader: "X-Forwarded-For"}, false, false, &buf, "felis nano"); err != nil {
		t.Fatalf("non-k8s should warn rather than fail: %v", err)
	}
	if !strings.Contains(buf.String(), "WARNING:") {
		t.Fatalf("expected WARNING on stderr outside k8s, got %q", buf.String())
	}
}
