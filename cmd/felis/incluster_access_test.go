package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"strings"
	"testing"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/platform"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestRefreshAPICertCoversTheMovedConsole(t *testing.T) {
	ns := platform.DefaultControlNamespace
	ctx := context.Background()
	old := effectiveDomainNames("old.example", "", "")
	moved := &config.Config{}
	moved.Server.RootDomain = "new.example"
	tlsSecret := func(crt, key []byte) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: platform.APITLSSecretName, Namespace: ns},
			Type:       corev1.SecretTypeTLS,
			Data:       map[string][]byte{corev1.TLSCertKey: crt, corev1.TLSPrivateKeyKey: key},
		}
	}
	served := func(cl client.Client) *corev1.Secret {
		t.Helper()
		var sec corev1.Secret
		if err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.APITLSSecretName}, &sec); err != nil {
			t.Fatal(err)
		}
		return &sec
	}

	chartCrt, chartKey, err := selfSignedCert(old.panel, append(apiServiceNames(ns), old.panel, old.admin), nil, apiCertDays, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cl := fake.NewClientBuilder().WithObjects(tlsSecret(chartCrt, chartKey)).Build()
	if err := newInClusterNodeControl(cl, ns, nil).refreshAPICert(ctx, moved, io.Discard); err != nil {
		t.Fatal(err)
	}
	sec := served(cl)
	if _, err := tls.X509KeyPair(sec.Data[corev1.TLSCertKey], sec.Data[corev1.TLSPrivateKeyKey]); err != nil {
		t.Fatalf("the reissued pair does not load: %v", err)
	}
	cert, err := parseCertPEM(sec.Data[corev1.TLSCertKey])
	if err != nil {
		t.Fatal(err)
	}
	if !certCovers(cert, "console.new.example", "op.console.new.example", "felis-api."+ns+".svc") {
		t.Fatalf("reissued certificate names %v, want the moved console and the in-cluster Service", cert.DNSNames)
	}

	handCrt, handKey, err := selfSignedCert(old.panel, []string{old.panel}, nil, 365, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cl = fake.NewClientBuilder().WithObjects(tlsSecret(handCrt, handKey)).Build()
	var log strings.Builder
	if err := newInClusterNodeControl(cl, ns, nil).refreshAPICert(ctx, moved, &log); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(served(cl).Data[corev1.TLSCertKey], handCrt) || !strings.Contains(log.String(), "replace it") {
		t.Fatalf("a certificate installed by hand was replaced, or the log does not say to replace it: %q", log.String())
	}
}

func TestTunnelWaitEndsWhenTheConnectorNeverConnects(t *testing.T) {
	ns := platform.DefaultControlNamespace
	one := int32(1)
	d := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: platform.CloudflaredName, Namespace: ns},
		Spec:       appsv1.DeploymentSpec{Replicas: &one},
	}
	cl := fake.NewClientBuilder().WithObjects(d).Build()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := newInClusterNodeControl(cl, ns, nil).awaitTunnel(ctx, io.Discard); err == nil || !strings.Contains(err.Error(), "tunnel token") {
		t.Fatalf("err = %v, want the wait to end pointing at the tunnel token", err)
	}
}
