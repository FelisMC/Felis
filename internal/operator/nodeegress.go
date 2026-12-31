package operator

import (
	"context"
	"net"
	"slices"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

// nodeReachableFromServers names a node address that felis-server-egress lets game servers reach, checked only before a game pod is created.
func (r *Reconciler) nodeReachableFromServers(ctx context.Context, server *v1alpha1.MinecraftServer) (string, error) {
	if r.NodeLister == nil || server.IsProgram() {
		return "", nil
	}
	if zero, err := r.scaledToZero(ctx, server); err != nil || !zero {
		return "", err
	}
	var np networkingv1.NetworkPolicy
	if err := r.Get(ctx, types.NamespacedName{Namespace: server.Namespace, Name: ServerEgressPolicy}, &np); err != nil {
		return "", err
	}
	var nodes corev1.NodeList
	err := r.NodeLister.List(ctx, &nodes)
	if apierrors.IsForbidden(err) {
		// Without node read access, skip the check.
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for i := range nodes.Items {
		n := &nodes.Items[i]
		// A node reports its own addresses, so one nobody approved must not hold every start.
		if !placement.IsControlPlaneNode(n) && n.Labels[placement.LabelApproved] != "true" {
			continue
		}
		if addrs := AdmittedNodeAddresses(&np, n); len(addrs) > 0 {
			return addrs[0], nil
		}
	}
	return "", nil
}

// ServerEgressPolicy is the NetworkPolicy that keeps game servers off the nodes' own addresses.
const ServerEgressPolicy = "felis-server-egress"

// AdmittedNodeAddresses lists the node's own addresses that np lets game servers reach.
func AdmittedNodeAddresses(np *networkingv1.NetworkPolicy, n *corev1.Node) []string {
	var out []string
	for _, a := range n.Status.Addresses {
		ip := net.ParseIP(a.Address)
		if (a.Type == corev1.NodeInternalIP || a.Type == corev1.NodeExternalIP) && ip != nil && egressAdmits(np, ip) {
			out = append(out, a.Address)
		}
	}
	return out
}

// egressAdmits reports whether an egress rule's IP blocks let ip through; a rule without destinations admits every address.
func egressAdmits(np *networkingv1.NetworkPolicy, ip net.IP) bool {
	for _, rule := range np.Spec.Egress {
		if len(rule.To) == 0 {
			return true
		}
		for _, peer := range rule.To {
			b := peer.IPBlock
			if b != nil && cidrHas(b.CIDR, ip) && !slices.ContainsFunc(b.Except, func(c string) bool { return cidrHas(c, ip) }) {
				return true
			}
		}
	}
	return false
}

func cidrHas(cidr string, ip net.IP) bool {
	_, n, err := net.ParseCIDR(cidr)
	return err == nil && n.Contains(ip)
}
