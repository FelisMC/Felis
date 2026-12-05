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
	now       func() time.Time

	fetchMu     sync.Mutex
	mu          sync.Mutex
	peers       map[netip.Addr]struct{}
	fetchedAt   time.Time
	lastAttempt time.Time
}

func newCloudflaredPeerCache(cl client.Reader, controlNS string) *cloudflaredPeerCache {
	if controlNS == "" {
		controlNS = platform.DefaultControlNamespace
	}
	return &cloudflaredPeerCache{
		cl:        cl,
		namespace: controlNS,
	}
}

func (c *cloudflaredPeerCache) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *cloudflaredPeerCache) Contains(addr netip.Addr) bool {
	if c == nil || c.cl == nil || !addr.IsValid() {
		return false
	}
	target := addr.Unmap()
	now := c.currentTime()

	c.mu.Lock()
	ttlValid := c.peers != nil && !c.fetchedAt.IsZero() && now.Sub(c.fetchedAt) < cloudflaredPeerCacheTTL
	_, hit := c.peers[target]
	missCooldown := !c.lastAttempt.IsZero() && now.Sub(c.lastAttempt) < cloudflaredPeerMissCooldown
	c.mu.Unlock()

	if ttlValid && hit {
		return true
	}
	if missCooldown {
		return ttlValid && hit
	}

	c.fetchMu.Lock()
	defer c.fetchMu.Unlock()

	now = c.currentTime()
	c.mu.Lock()
	ttlValid = c.peers != nil && !c.fetchedAt.IsZero() && now.Sub(c.fetchedAt) < cloudflaredPeerCacheTTL
	_, hit = c.peers[target]
	missCooldown = !c.lastAttempt.IsZero() && now.Sub(c.lastAttempt) < cloudflaredPeerMissCooldown
	c.mu.Unlock()

	if (ttlValid && hit) || missCooldown {
		return ttlValid && hit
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

	now = c.currentTime()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastAttempt = now
	if err == nil {
		c.peers = extractRunningCloudflaredIPs(list.Items)
		c.fetchedAt = now
	}
	ttlValid = c.peers != nil && !c.fetchedAt.IsZero() && now.Sub(c.fetchedAt) < cloudflaredPeerCacheTTL
	_, hit = c.peers[target]
	return ttlValid && hit
}

// dropManagedProxyTrustInTunnelMode clears pod-network defaults that older releases kept in Cloudflare mode, so the cloudflared peer check applies.
func dropManagedProxyTrustInTunnelMode(auth *config.AuthConfig, inCluster bool) {
	if auth.AccessJWTAud != "" && inCluster && isManagedDefaultTrustedProxies(auth.TrustedProxies) {
		auth.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	}
}

func extractRunningCloudflaredIPs(pods []corev1.Pod) map[netip.Addr]struct{} {
	out := make(map[netip.Addr]struct{}, len(pods))
	for _, p := range pods {
		if p.DeletionTimestamp != nil || p.Status.Phase != corev1.PodRunning {
			continue
		}
		if ip, err := netip.ParseAddr(strings.TrimSpace(p.Status.PodIP)); err == nil && ip.IsValid() {
			out[ip.Unmap()] = struct{}{}
		}
		for _, entry := range p.Status.PodIPs {
			if ip, err := netip.ParseAddr(strings.TrimSpace(entry.IP)); err == nil && ip.IsValid() {
				out[ip.Unmap()] = struct{}{}
			}
		}
	}
	return out
}
