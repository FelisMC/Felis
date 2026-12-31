package operator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/jobpod"
	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	frpcBinary = "/usr/bin/frpc"
	frpcConfig = dataMountPath + "/frpc.toml"
	// Names of the proxy's ports in the chart: the players' own, and the one that takes their address from a PROXY header.
	gameEntryPort  = "minecraft"
	gameTunnelPort = "tunnel"
	// programGraceSeconds is shorter than a game server's, because a program has no world to save.
	programGraceSeconds int64 = 30
)

// applyProgram replaces what the container of a game server has and a program lacks: probes, the game port and the start command.
func applyProgram(c *corev1.Container, server *v1alpha1.MinecraftServer) error {
	program := server.Spec.Program
	if err := v1alpha1.ValidateProgram(program); err != nil {
		return err
	}
	c.ReadinessProbe, c.StartupProbe, c.LivenessProbe = nil, nil, nil
	c.Ports = nil
	switch program.Kind {
	case v1alpha1.ProgramFrpc:
		c.WorkingDir = dataMountPath
		c.Command = []string{frpcBinary, "-c", frpcConfig}
	case v1alpha1.ProgramJar:
		c.WorkingDir = dataMountPath
		c.Command = jobpod.LiteralArgs(jarCommand(server))
	case v1alpha1.ProgramImage:
		c.Command = jobpod.LiteralArgs(program.Command)
	default:
		return fmt.Errorf("unknown program kind %q", program.Kind)
	}
	return nil
}

func jarCommand(server *v1alpha1.MinecraftServer) []string {
	argv := []string{"java"}
	if mem := server.Spec.JavaMemory; mem != "" {
		argv = append(argv, "-Xmx"+mem)
	}
	argv = append(argv, "-XX:+ExitOnOutOfMemoryError")
	for _, flags := range server.Spec.JavaFlags {
		argv = append(argv, strings.Fields(flags)...)
	}
	// "./" keeps java from reading a jar name that starts with "-" as an option.
	return append(argv, "-jar", "./"+server.Spec.Program.Jar)
}

func reachPolicyName(server *v1alpha1.MinecraftServer) string {
	sum := sha256.Sum256([]byte(string(server.UID) + "\x00" + server.Namespace + "\x00" + server.Name))
	return "reach-" + hex.EncodeToString(sum[:8])
}

// buildReachPolicy admits what the program may connect to besides the internet, which felis-server-egress admits already.
func buildReachPolicy(program *v1alpha1.MinecraftServer, controlNamespace string, targets []v1alpha1.MinecraftServer, closed []netip.Prefix) *networkingv1.NetworkPolicy {
	reach := program.Spec.Program.Reach
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: reachPolicyName(program), Namespace: program.Namespace, Labels: labelsFor(program)},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: gamePodSelector(program)},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
		},
	}
	if reach.GameEntry {
		tcp, entry, tunnel := corev1.ProtocolTCP, intstr.FromString(gameEntryPort), intstr.FromString(gameTunnelPort)
		policy.Spec.Egress = append(policy.Spec.Egress, networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{corev1.LabelMetadataName: controlNamespace}},
				PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{
					"app.kubernetes.io/part-of":   "felis-control-plane",
					"app.kubernetes.io/component": "velocity",
				}},
			}},
			Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &entry}, {Protocol: &tcp, Port: &tunnel}},
		})
	}
	for i := range targets {
		if ports := extraPolicyPorts(&targets[i]); len(ports) > 0 {
			policy.Spec.Egress = append(policy.Spec.Egress, networkingv1.NetworkPolicyEgressRule{
				To:    []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: gamePodSelector(&targets[i])}}},
				Ports: ports,
			})
		}
	}
	var blocks []networkingv1.NetworkPolicyPeer
	for _, raw := range reach.CIDRs {
		if block := lanBlock(raw, closed); block != nil {
			blocks = append(blocks, networkingv1.NetworkPolicyPeer{IPBlock: block})
		}
	}
	// A rule without destinations would admit every address.
	if len(blocks) > 0 {
		policy.Spec.Egress = append(policy.Spec.Egress, networkingv1.NetworkPolicyEgressRule{To: blocks})
	}
	return policy
}

// lanBlock admits a private network less the closed addresses in it, or nothing when it lies inside one of those.
func lanBlock(raw string, closed []netip.Prefix) *networkingv1.IPBlock {
	lan, err := v1alpha1.ParseLANPrefix(raw)
	if err != nil {
		return nil
	}
	block := &networkingv1.IPBlock{CIDR: lan.String()}
	for _, c := range closed {
		if !c.Overlaps(lan) {
			continue
		}
		if c.Bits() <= lan.Bits() {
			return nil
		}
		block.Except = append(block.Except, c.String())
	}
	slices.Sort(block.Except)
	block.Except = slices.Compact(block.Except)
	return block
}

// clusterPrefixes lists the addresses of the approved nodes and their Pods, where the host and the control plane listen.
func clusterPrefixes(nodes []corev1.Node) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for i := range nodes {
		n := &nodes[i]
		// A node reports its own addresses, so one nobody approved must not close a network.
		if !placement.IsControlPlaneNode(n) && n.Labels[placement.LabelApproved] != "true" {
			continue
		}
		for _, a := range n.Status.Addresses {
			if a.Type != corev1.NodeInternalIP && a.Type != corev1.NodeExternalIP {
				continue
			}
			addr, err := netip.ParseAddr(a.Address)
			if err != nil {
				return nil, fmt.Errorf("address of node %s: %w", n.Name, err)
			}
			out = append(out, netip.PrefixFrom(addr.WithZone(""), addr.BitLen()))
		}
		for _, cidr := range n.Spec.PodCIDRs {
			prefix, err := netip.ParsePrefix(cidr)
			if err != nil {
				return nil, fmt.Errorf("network of node %s's Pods: %w", n.Name, err)
			}
			out = append(out, prefix.Masked())
		}
	}
	return out, nil
}

var errNoNodeList = errors.New("the operator cannot list the nodes, whose addresses a program must not reach")

// applyReach writes the program's egress policy before its Pod starts and after its settings or a target's ports change.
func (r *Reconciler) applyReach(ctx context.Context, program *v1alpha1.MinecraftServer) error {
	reach := program.Spec.Program.Reach
	var targets []v1alpha1.MinecraftServer
	for _, name := range reach.Servers {
		var target v1alpha1.MinecraftServer
		err := r.Get(ctx, types.NamespacedName{Namespace: program.Namespace, Name: name}, &target)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		targets = append(targets, target)
	}
	var closed []netip.Prefix
	if len(reach.CIDRs) > 0 {
		if r.NodeLister == nil {
			return errNoNodeList
		}
		var nodes corev1.NodeList
		if err := r.NodeLister.List(ctx, &nodes); err != nil {
			return errors.Join(errNoNodeList, err)
		}
		var err error
		if closed, err = clusterPrefixes(nodes.Items); err != nil {
			return err
		}
	}
	desired := buildReachPolicy(program, r.HibernateNamespace, targets, closed)
	if err := controllerutil.SetControllerReference(program, desired, r.Scheme); err != nil {
		return err
	}
	var existing networkingv1.NetworkPolicy
	err := r.extraResources().Get(ctx, client.ObjectKeyFromObject(desired), &existing)
	if apierrors.IsNotFound(err) {
		return r.Create(ctx, desired)
	}
	if err != nil {
		return err
	}
	if !controlsExtraResource(program, &existing) {
		return errors.New("the program's NetworkPolicy belongs to another owner")
	}
	updated := existing.DeepCopy()
	updated.Labels, updated.OwnerReferences, updated.Spec = desired.Labels, desired.OwnerReferences, desired.Spec
	if equality.Semantic.DeepEqual(&existing, updated) {
		return nil
	}
	return r.Update(ctx, updated)
}
