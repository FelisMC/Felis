package operator_test

import (
	"testing"

	"felis.lolicon.best/internal/placement"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestServerFromBeforeMultiNodeKeepsItsWorldNode(t *testing.T) {
	worker := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Labels: map[string]string{
		corev1.LabelHostname: "worker-1", placement.LabelIdentity: "worker-1", placement.LabelRole: placement.RoleWorker, placement.LabelApproved: "true",
	}}}
	localTo := func(host string) *corev1.VolumeNodeAffinity {
		return &corev1.VolumeNodeAffinity{Required: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
			MatchExpressions: []corev1.NodeSelectorRequirement{{Key: corev1.LabelHostname, Operator: corev1.NodeSelectorOpIn, Values: []string{host}}},
		}}}}
	}
	for _, tc := range []struct {
		name      string
		multiNode bool
		affinity  *corev1.VolumeNodeAffinity
		want      string
	}{
		{"multi-node mode records the volume's node", true, localTo("worker-1"), "worker-1"},
		{"single-node mode leaves the server unpinned", false, localTo("worker-1"), ""},
		{"a network volume leaves the server unpinned", true, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := runningServer()
			claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: server.WorldPVC(), Namespace: "minecraft"}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "pv-world"}}
			volume := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv-world"}, Spec: corev1.PersistentVolumeSpec{NodeAffinity: tc.affinity}}
			r, c := newReconciler(t, fakeProber{}, server, rconSecret(), worker, claim, volume)
			r.ControllerNode = "controller"
			if tc.multiNode {
				r.Nodes = c
			}

			reconcile(t, r, server.Name)

			if got := getServer(t, c, server.Name).Spec.NodeName; got != tc.want {
				t.Fatalf("node = %q, want %q", got, tc.want)
			}
		})
	}
}
