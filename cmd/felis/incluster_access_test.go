package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"io"
	"testing"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/platform"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestAnUpgradeAddsThePanelAddressesToTheShippedCertificateOnly(t *testing.T) {
	const ns, console = "felis", "console.play.example"
	t.Setenv("FELIS_PUBLIC_ADDRESS", "203.0.113.10")
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	node := func(name string, labels map[string]string, addrs ...string) *corev1.Node {
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
		for _, addr := range addrs {
			n.Status.Addresses = append(n.Status.Addresses, corev1.NodeAddress{Type: corev1.NodeInternalIP, Address: addr})
		}
		return n
	}
	cfg := &config.Config{}
	cfg.Server.RootDomain = "play.example"

	for _, tc := range []struct {
		name     string
		names    []string
		reissued bool
	}{
		{"shipped", []string{"felis-api.felis.svc", console, "op.console.play.example"}, true},
		{"installed by hand", []string{console, "op.console.play.example"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			certPEM, keyPEM, err := selfSignedCert(console, tc.names, nil, 30, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
				&corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: platform.APITLSSecretName},
					Type:       corev1.SecretTypeTLS,
					Data:       map[string][]byte{corev1.TLSCertKey: certPEM, corev1.TLSPrivateKeyKey: keyPEM},
				},
				node("worker", nil, "192.0.2.9"),
			).Build()
			controlPlane := map[string]string{"node-role.kubernetes.io/control-plane": "true"}
			controller := node("controller", controlPlane, "192.0.2.4", "2001:db8::4")
			if err := cl.Create(context.Background(), controller); err != nil {
				t.Fatal(err)
			}
			served := func() []byte {
				pair, err := newInClusterNodeControl(cl, ns, cfg).servingCertificate(context.Background(), cfg, "", "", io.Discard)
				if err != nil {
					t.Fatal(err)
				}
				return pair.Certificate[0]
			}

			first := served()
			cert, err := x509.ParseCertificate(first)
			if err != nil {
				t.Fatal(err)
			}
			for _, host := range []string{"203.0.113.10", "192.0.2.4"} {
				if named := cert.VerifyHostname(host) == nil; named != tc.reissued {
					t.Errorf("certificate names %s: %v, want %v", host, named, tc.reissued)
				}
			}
			for _, host := range tc.names {
				if err := cert.VerifyHostname(host); err != nil {
					t.Error(err)
				}
			}
			controller.Status = node("", nil, "192.0.2.4", "2001:db8:1::4").Status
			if err := cl.Status().Update(context.Background(), controller); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(first, served()) {
				t.Error("the next start serves another certificate, which browsers have to accept again")
			}
		})
	}
}
