//go:build k8sint

package main

import (
	"context"
	"testing"

	"felis.lolicon.best/internal/k8sint"
	"felis.lolicon.best/internal/platform"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestAdmissionKubeletRegistersANodeOnlyWithTheApprovalTaint(t *testing.T) {
	const name = "felis-admission-probe"
	kubelet := k8sint.As(t, "system:node:"+name, "system:nodes")
	node := func(taints ...corev1.Taint) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.NodeSpec{Taints: taints}}
	}
	ctx := context.Background()

	if err := kubelet.Create(ctx, node()); !k8sint.DeniedBy(err, "felis-node-registration") {
		t.Errorf("node without the taint: %v, want the registration policy to refuse it", err)
	}
	unapproved := corev1.Taint{Key: unapprovedNodeTaintKey, Value: "true", Effect: corev1.TaintEffectNoSchedule}
	if err := kubelet.Create(ctx, node(unapproved)); err != nil {
		t.Errorf("node with the taint: %v", err)
	}
}

func TestAdmissionPassesTheInClusterExecutorWrites(t *testing.T) {
	ns := k8sint.Namespace()
	c := newInClusterNodeControl(k8sint.AsServiceAccount(t, platform.SAAPI), ns, nil)
	ctx := context.Background()

	if err := c.restartDeployment(ctx, platform.SAAPI); err != nil {
		t.Errorf("restart felis-api: %v", err)
	}
	var link corev1.ConfigMap
	_ = c.cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: velocityLinkConfigMap}, &link)
	for _, data := range []map[string]string{{envRootDomain: "admission.example"}, link.Data} {
		if o := syncVelocityLink(ctx, c.cl, ns, data); o.err != nil {
			t.Errorf("hand the proxy its console names: %v", o.err)
		}
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: platform.CloudflaredSecretName, Namespace: ns},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{platform.CloudflaredTokenKey: []byte("token")},
	}
	if err := c.upsertObject(ctx, secret); err != nil {
		t.Errorf("apply the tunnel Secret: %v", err)
	}
	for _, obj := range platform.CloudflaredObjects(platform.Params{ControlNamespace: ns}) {
		if err := c.upsertObject(ctx, obj); err != nil {
			t.Errorf("apply %T %s: %v", obj, obj.GetName(), err)
		}
	}
}

func TestAdmissionKeepsTheAPIServiceAccountFromEscalating(t *testing.T) {
	ns := k8sint.Namespace()
	api := k8sint.AsServiceAccount(t, platform.SAAPI)
	ctx := context.Background()

	tokenSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        platform.CloudflaredSecretName,
			Namespace:   ns,
			Annotations: map[string]string{corev1.ServiceAccountNameKey: platform.SAOperator},
		},
		Type: corev1.SecretTypeServiceAccountToken,
	}
	if err := api.Create(ctx, tokenSecret); !k8sint.DeniedBy(err, "felis-api-secrets") {
		t.Errorf("service account token Secret: %v, want the secrets policy to refuse it", err)
	}

	var tunnel *appsv1.Deployment
	for _, obj := range platform.CloudflaredObjects(platform.Params{ControlNamespace: ns}) {
		if d, ok := obj.(*appsv1.Deployment); ok {
			tunnel = d
		}
	}
	tunnel.Spec.Template.Spec.Volumes = append(tunnel.Spec.Template.Spec.Volumes, corev1.Volume{
		Name:         "host",
		VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/"}},
	})
	if err := api.Create(ctx, tunnel); !k8sint.DeniedBy(err, "felis-api-deployments") {
		t.Errorf("tunnel Deployment mounting the host: %v, want the deployments policy to refuse it", err)
	}

	var self appsv1.Deployment
	if err := api.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.SAAPI}, &self); err != nil {
		t.Fatal(err)
	}
	self.Spec.Template.Spec.Containers[0].Image = "docker.io/library/busybox:1.37"
	if err := api.Update(ctx, &self); !k8sint.DeniedBy(err, "felis-api-deployments") {
		t.Errorf("felis-api swapping its own image: %v, want the deployments policy to refuse it", err)
	}

	var proxy appsv1.Deployment
	if err := api.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.VelocityName}, &proxy); err != nil {
		t.Fatal(err)
	}
	proxy.Spec.Template.Spec.Containers[0].Image = "docker.io/library/busybox:1.37"
	if err := api.Update(ctx, &proxy); !k8sint.DeniedBy(err, "felis-api-deployments") {
		t.Errorf("felis-api swapping the proxy image: %v, want the deployments policy to refuse it", err)
	}
}
