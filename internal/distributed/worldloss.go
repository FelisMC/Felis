package distributed

import (
	"context"
	"fmt"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// CheckWorldLost returns ErrNodeNotLost unless the node holding the server's world is lost.
func (m *Manager) CheckWorldLost(ctx context.Context, server string) error {
	_, _, err := m.serverOnLostNode(ctx, server)
	return err
}

// ConfirmWorldLost lets the reaper delete the world without an archive for the deletion requested at requestedAt.
func (m *Manager) ConfirmWorldLost(ctx context.Context, server string, requestedAt time.Time) error {
	_, node, err := m.serverOnLostNode(ctx, server)
	if err != nil {
		return err
	}
	if err := m.releasePods(ctx, server, node); err != nil {
		return err
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		s, _, err := m.serverOnLostNode(ctx, server)
		if err != nil {
			return err
		}
		patch := client.MergeFromWithOptions(s.DeepCopy(), client.MergeFromWithOptimisticLock{})
		if s.Annotations == nil {
			s.Annotations = map[string]string{}
		}
		s.Annotations[v1alpha1.AnnotationWorldLost] = v1alpha1.WorldLostValue(requestedAt)
		return m.Client.Patch(ctx, s, patch)
	})
}

// WorldLossConfirmed reports whether the loss was confirmed for the deletion requested at requestedAt.
func (m *Manager) WorldLossConfirmed(ctx context.Context, server string, requestedAt time.Time) (bool, error) {
	var s v1alpha1.MinecraftServer
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: server}, &s); err != nil {
		return false, err
	}
	return s.Annotations[v1alpha1.AnnotationWorldLost] == v1alpha1.WorldLostValue(requestedAt), nil
}

// releasePods force-deletes the server's game and Job pods on a lost node.
func (m *Manager) releasePods(ctx context.Context, server, node string) error {
	var pods corev1.PodList
	if err := m.Client.List(ctx, &pods, client.InNamespace(m.Namespace), client.MatchingLabels{v1alpha1.LabelServer: server}); err != nil {
		return err
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Spec.NodeName != node {
			continue
		}
		if err := m.Client.Delete(ctx, p, client.GracePeriodSeconds(0)); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("release pod %s: %w", p.Name, err)
		}
	}
	return nil
}

func (m *Manager) serverOnLostNode(ctx context.Context, server string) (*v1alpha1.MinecraftServer, string, error) {
	var s v1alpha1.MinecraftServer
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: m.Namespace, Name: server}, &s); err != nil {
		return nil, "", err
	}
	node, err := m.LostNode(ctx, m.placedOn(&s))
	if err != nil {
		return nil, "", err
	}
	return &s, node.Name, nil
}
