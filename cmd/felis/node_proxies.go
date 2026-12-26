package main

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	nodeProxiesTTL          = time.Minute
	nodeProxiesQueryTimeout = 2 * time.Second
)

// nodeProxies tells which addresses are this host's and the cluster nodes', from which a reverse proxy on any of them forwards.
type nodeProxies struct {
	cl client.Reader

	mu     sync.Mutex
	readAt time.Time
	known  []string
}

func (p *nodeProxies) Contains(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsValid() && slices.Contains(p.current(), netip.PrefixFrom(addr, addr.BitLen()).String())
}

func (p *nodeProxies) current() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.readAt) < nodeProxiesTTL {
		return p.known
	}
	p.readAt = time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), nodeProxiesQueryTimeout)
	defer cancel()
	var nodes corev1.NodeList
	if err := p.cl.List(ctx, &nodes); err != nil {
		fmt.Fprintf(os.Stderr, "felis api: list the cluster nodes a reverse proxy may run on: %v\n", err)
		return p.known
	}
	p.known = defaultReverseProxyCIDRs(nodes.Items, os.Getenv("FELIS_HOST_IP"))
	return p.known
}
