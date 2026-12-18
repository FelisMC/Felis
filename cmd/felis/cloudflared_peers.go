package main

import (
	"context"
	"net/netip"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/platform"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	cloudflaredPeerCacheTTL     = 5 * time.Second
	cloudflaredPeerMissCooldown = time.Second
	cloudflaredPeerQueryTimeout = 2 * time.Second
)

type cloudflaredPeerCache struct {
	cl        client.Reader
	namespace string

	fetchMu     sync.Mutex
	mu          sync.Mutex
	peers       map[netip.Addr]struct{}
	fetchedAt   time.Time
	lastAttempt time.Time
}

func newCloudflaredPeerCache(cl client.Reader, controlNS string) *cloudflaredPeerCache {
	return &cloudflaredPeerCache{cl: cl, namespace: controlNS}
}

func (c *cloudflaredPeerCache) Contains(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	target := addr.Unmap()
	if hit, cooling := c.lookup(target); hit || cooling {
		return hit
	}

	c.fetchMu.Lock()
	defer c.fetchMu.Unlock()
	if hit, cooling := c.lookup(target); hit || cooling {
		return hit
	}

	ctx, cancel := context.WithTimeout(context.Background(), cloudflaredPeerQueryTimeout)
	defer cancel()
	var list corev1.PodList
	err := c.cl.List(ctx, &list,
		client.InNamespace(c.namespace),
		client.MatchingLabels{
			platform.LabelName:      "felis",
			platform.LabelComponent: platform.ComponentCloudflared,
		},
	)

	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastAttempt = now
	if err == nil {
		c.peers = extractRunningCloudflaredIPs(list.Items)
		c.fetchedAt = now
	}
	hit, _ := c.lookupLocked(target, now)
	return hit
}

func (c *cloudflaredPeerCache) lookup(target netip.Addr) (hit, cooling bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lookupLocked(target, time.Now())
}

// lookupLocked reports whether target is a fresh peer and whether the last fetch is too recent to repeat.
func (c *cloudflaredPeerCache) lookupLocked(target netip.Addr, now time.Time) (hit, cooling bool) {
	_, known := c.peers[target]
	return known && now.Sub(c.fetchedAt) < cloudflaredPeerCacheTTL, now.Sub(c.lastAttempt) < cloudflaredPeerMissCooldown
}

// dropManagedProxyTrustInTunnelMode clears managed pod-network trusted proxies in Cloudflare mode so the cloudflared peer check applies.
func dropManagedProxyTrustInTunnelMode(auth *config.AuthConfig) {
	if auth.AccessJWTAud != "" && isManagedDefaultTrustedProxies(auth.TrustedProxies) {
		auth.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	}
}

func extractRunningCloudflaredIPs(pods []corev1.Pod) map[netip.Addr]struct{} {
	out := make(map[netip.Addr]struct{}, len(pods))
	for _, p := range pods {
		if p.DeletionTimestamp != nil || p.Status.Phase != corev1.PodRunning {
			continue
		}
		for _, entry := range p.Status.PodIPs {
			if ip, err := netip.ParseAddr(strings.TrimSpace(entry.IP)); err == nil {
				out[ip.Unmap()] = struct{}{}
			}
		}
	}
	return out
}
