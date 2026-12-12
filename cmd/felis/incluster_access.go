package main

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/platform"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// apiCertDays matches the lifetime of the certificate the chart generates.
const apiCertDays = 3650

const (
	tunnelConnectWait = 2 * time.Minute
	tunnelPoll        = 3 * time.Second
	// tunnelTokenAnnotation rolls the connector when its token changes, since the pod reads the token only at start.
	tunnelTokenAnnotation = "felis.lolicon.best/tunnel-token-sha256"
)

// apiServiceNames are the in-cluster names on the chart's felis-api certificate.
func apiServiceNames(ns string) []string {
	return []string{platform.SAAPI, platform.SAAPI + "." + ns + ".svc", platform.SAAPI + "." + ns + ".svc.cluster.local"}
}

// chartIssuedCert reports the chart's self-signed certificate, which names the felis-api Service.
func chartIssuedCert(c *x509.Certificate, ns string) bool {
	return selfSigned(c) && slices.Contains(c.DNSNames, platform.SAAPI+"."+ns+".svc")
}

// refreshAPICert reissues the chart's self-signed felis-api certificate when it does not cover the console hostnames.
func (c *inClusterNodeControl) refreshAPICert(ctx context.Context, cfg *config.Config, out io.Writer) error {
	n := effectiveDomainNames(cfg.Server.RootDomain, cfg.Auth.PanelHostname, cfg.Auth.AdminHostname)
	hosts := slices.DeleteFunc([]string{n.panel, n.admin}, func(h string) bool { return h == "" })
	var sec corev1.Secret
	err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.APITLSSecretName}, &sec)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read Secret %s: %w", platform.APITLSSecretName, err)
	}
	cert, err := parseCertPEM(sec.Data[corev1.TLSCertKey])
	if err != nil {
		return fmt.Errorf("read the certificate in Secret %s: %w", platform.APITLSSecretName, err)
	}
	switch {
	case certCovers(cert, hosts...):
		return nil
	case !chartIssuedCert(cert, c.controlNS):
		fmt.Fprintf(out, "The certificate in Secret %s was installed by hand and does not cover %s; replace it with one that does.\n",
			platform.APITLSSecretName, strings.Join(hosts, " and "))
		return nil
	}
	cn := n.panel
	if cn == "" {
		cn = platform.SAAPI
	}
	certPEM, keyPEM, err := selfSignedCert(cn, append(apiServiceNames(c.controlNS), hosts...), nil, apiCertDays, time.Now())
	if err != nil {
		return err
	}
	sec.Data[corev1.TLSCertKey], sec.Data[corev1.TLSPrivateKeyKey] = certPEM, keyPEM
	if err := c.cl.Update(ctx, &sec); err != nil {
		return fmt.Errorf("update Secret %s: %w", platform.APITLSSecretName, err)
	}
	fmt.Fprintf(out, "Reissued the self-signed felis-api certificate for %s\n", strings.Join(hosts, " and "))
	return nil
}

func stampTunnelToken(objs []platform.Object, tok string) {
	sum := sha256.Sum256([]byte(tok))
	for _, obj := range objs {
		d, ok := obj.(*appsv1.Deployment)
		if !ok {
			continue
		}
		if d.Spec.Template.Annotations == nil {
			d.Spec.Template.Annotations = map[string]string{}
		}
		d.Spec.Template.Annotations[tunnelTokenAnnotation] = hex.EncodeToString(sum[:8])
	}
}

// awaitTunnel waits for every connector pod on the current template to hold a connection to Cloudflare.
func (c *inClusterNodeControl) awaitTunnel(ctx context.Context, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, tunnelConnectWait)
	defer cancel()
	for {
		var d appsv1.Deployment
		err := c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.CloudflaredName}, &d)
		if err == nil && rolledOut(&d) {
			fmt.Fprintln(out, "The tunnel connector is connected to Cloudflare")
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("the tunnel connector did not connect to Cloudflare within 2 minutes, so the access method stays as it was; check the tunnel token and that the cluster reaches Cloudflare on port 7844")
		case <-time.After(tunnelPoll):
		}
	}
}

func rolledOut(d *appsv1.Deployment) bool {
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	s := d.Status
	return s.ObservedGeneration >= d.Generation && s.UpdatedReplicas >= want && s.AvailableReplicas >= want && s.Replicas == s.UpdatedReplicas
}
