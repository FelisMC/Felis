package operator

import (
	"context"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// adoptWorldNode pins a server created before multi-node mode to the node its node-local world volume is bound to.
func (r *Reconciler) adoptWorldNode(ctx context.Context, server *v1alpha1.MinecraftServer) error {
	if r.Nodes == nil || server.Spec.NodeName != "" || r.floats(server) {
		return nil
	}
	node, err := r.worldNode(ctx, server)
	if err != nil || node == "" {
		return err
	}
	patch := client.MergeFromWithOptions(server.DeepCopy(), client.MergeFromWithOptimisticLock{})
	server.Spec.NodeName = node
	return r.Patch(ctx, server, patch)
}

func (r *Reconciler) worldNode(ctx context.Context, server *v1alpha1.MinecraftServer) (string, error) {
	reader := r.Volumes
	if reader == nil {
		reader = r.Client
	}
	var claim corev1.PersistentVolumeClaim
	if err := reader.Get(ctx, client.ObjectKey{Namespace: server.Namespace, Name: server.WorldPVC()}, &claim); err != nil || claim.Spec.VolumeName == "" {
		return "", client.IgnoreNotFound(err)
	}
	var pv corev1.PersistentVolume
	if err := reader.Get(ctx, client.ObjectKey{Name: claim.Spec.VolumeName}, &pv); err != nil {
		return "", client.IgnoreNotFound(err)
	}
	host := volumeHost(&pv)
	if host == "" {
		return "", nil
	}
	var nodes corev1.NodeList
	if err := r.Nodes.List(ctx, &nodes, client.MatchingLabels{corev1.LabelHostname: host}); err != nil || len(nodes.Items) != 1 {
		return "", err
	}
	return nodes.Items[0].Name, nil
}

// volumeHost names the single host a node-local volume is bound to; network volumes name none.
func volumeHost(pv *corev1.PersistentVolume) string {
	if pv.Spec.NodeAffinity == nil || pv.Spec.NodeAffinity.Required == nil {
		return ""
	}
	var hosts []string
	for _, term := range pv.Spec.NodeAffinity.Required.NodeSelectorTerms {
		for _, e := range term.MatchExpressions {
			if e.Key == corev1.LabelHostname && e.Operator == corev1.NodeSelectorOpIn {
				hosts = append(hosts, e.Values...)
			}
		}
	}
	if len(hosts) != 1 {
		return ""
	}
	return hosts[0]
}
