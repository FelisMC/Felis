package main

import (
	"context"
	"testing"

	"felis.lolicon.best/internal/platform"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestARollbackKeepsTheAccessMethodAndBackupTimeOfThePanel(t *testing.T) {
	const ns = "felis"
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: ns, Name: name} }
	for _, tc := range []struct {
		name, typeSetBy string
		want            corev1.ServiceType
	}{
		{"Helm put back the closed port of an old revision", "helm", corev1.ServiceTypeNodePort},
		{"an administrator closed the port with kubectl", "kubectl-patch", corev1.ServiceTypeClusterIP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			panel := &corev1.Service{
				ObjectMeta: meta(platform.SAAPI),
				Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Ports: []corev1.ServicePort{{Name: "https", Port: 443}}},
			}
			panel.Annotations = map[string]string{annotationSettledType: string(corev1.ServiceTypeNodePort)}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
				panel,
				&corev1.Secret{ObjectMeta: meta(platform.ConfigSecretName), Data: map[string][]byte{platform.ConfigSecretKey: []byte("[auth]\npanel_hostname = \"\"\n")}},
				&corev1.ConfigMap{ObjectMeta: meta(hostSettingsConfigMap), Data: map[string]string{hostSettingsScheduleKey: "30 4 * * *"}},
				&batchv1.CronJob{ObjectMeta: meta("felis-db-backup"), Spec: batchv1.CronJobSpec{Schedule: "0 3 * * *"}},
			).Build()
			c := newInClusterNodeControl(withServiceTypeSetBy(t, cl, tc.typeSetBy), ns, nil)
			c.dbCronJob = "felis-db-backup"

			if err := c.keepPanelSettings(ctx); err != nil {
				t.Fatal(err)
			}

			var svc corev1.Service
			if err := cl.Get(ctx, client.ObjectKeyFromObject(panel), &svc); err != nil {
				t.Fatal(err)
			}
			if svc.Spec.Type != tc.want {
				t.Errorf("panel Service is %s, want %s", svc.Spec.Type, tc.want)
			}
			var policy networkingv1.NetworkPolicy
			err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.APIInternalIngressPolicyName}, &policy)
			if admitted := err == nil; admitted != (tc.want == corev1.ServiceTypeNodePort) {
				t.Errorf("policy that admits the panel port: %v, want it only for an open port", err)
			}
			var backup batchv1.CronJob
			if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: "felis-db-backup"}, &backup); err != nil {
				t.Fatal(err)
			}
			if backup.Spec.Schedule != "30 4 * * *" {
				t.Errorf("backup schedule = %q, want the one saved in the panel", backup.Spec.Schedule)
			}
		})
	}
}

func TestAKeptTunnelServesThePanelAgainAfterItsConnectorWasRemoved(t *testing.T) {
	const ns = "felis"
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: ns, Name: name} }
	for _, tc := range []struct {
		name string
		port corev1.ServiceType
	}{
		{"reinstalled with the panel port open", corev1.ServiceTypeNodePort},
		{"uninstall interrupted with the panel port closed", corev1.ServiceTypeClusterIP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			panel := &corev1.Service{
				ObjectMeta: meta(platform.SAAPI),
				Spec:       corev1.ServiceSpec{Type: tc.port, Ports: []corev1.ServicePort{{Name: "https", Port: 443}}},
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
				panel,
				&corev1.Secret{ObjectMeta: meta(platform.ConfigSecretName), Data: map[string][]byte{platform.ConfigSecretKey: []byte("[auth]\naccess_jwt_aud = \"cloudflare-tunnel\"\n")}},
				&corev1.Secret{ObjectMeta: meta(platform.CloudflaredSecretName), Data: map[string][]byte{platform.CloudflaredTokenKey: []byte("token")}},
			).Build()
			c := newInClusterNodeControl(withServiceTypeSetBy(t, cl, "helm"), ns, nil)
			portIs := func(want corev1.ServiceType, when string) {
				t.Helper()
				var svc corev1.Service
				if err := cl.Get(ctx, client.ObjectKeyFromObject(panel), &svc); err != nil || svc.Spec.Type != want {
					t.Fatalf("panel Service %s is %s (%v), want %s", when, svc.Spec.Type, err, want)
				}
			}

			if err := c.keepPanelSettings(ctx); err == nil {
				t.Fatal("a connector that has not started was reported as connected")
			}
			var connector appsv1.Deployment
			if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.CloudflaredName}, &connector); err != nil {
				t.Fatalf("the connector was not deployed again: %v", err)
			}
			portIs(tc.port, "before the connector is connected")

			n := *connector.Spec.Replicas
			connector.Status = appsv1.DeploymentStatus{ObservedGeneration: connector.Generation, Replicas: n, UpdatedReplicas: n, AvailableReplicas: n}
			if err := cl.Status().Update(ctx, &connector); err != nil {
				t.Fatal(err)
			}
			if err := c.keepPanelSettings(ctx); err != nil {
				t.Fatal(err)
			}
			portIs(corev1.ServiceTypeClusterIP, "once the connector is connected")
		})
	}
}

// withServiceTypeSetBy adds the field ownership of a Service that the API server records and the fake client leaves out.
func withServiceTypeSetBy(t *testing.T, cl client.WithWatch, manager string) client.Client {
	t.Helper()
	fields := &metav1.FieldsV1{}
	if err := fields.UnmarshalJSON([]byte(`{"f:spec":{"f:type":{}}}`)); err != nil {
		t.Fatal(err)
	}
	return interceptor.NewClient(cl, interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := cl.Get(ctx, key, obj, opts...); err != nil {
				return err
			}
			if svc, ok := obj.(*corev1.Service); ok {
				svc.ManagedFields = []metav1.ManagedFieldsEntry{
					{Manager: manager, Operation: metav1.ManagedFieldsOperationUpdate, APIVersion: "v1", FieldsType: "FieldsV1", FieldsV1: fields},
				}
			}
			return nil
		},
	})
}
