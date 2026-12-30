package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/platform"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// apiCertDays matches the lifetime of the certificate the chart generates.
const apiCertDays = 3650

const (
	apiCertWait       = 15 * time.Second
	tunnelConnectWait = 2 * time.Minute
	tunnelPoll        = 3 * time.Second
	// tunnelTokenAnnotation rolls the connector when its token changes, since the pod reads the token only at start.
	tunnelTokenAnnotation = "felis.lolicon.best/tunnel-token-sha256"
)

func apiServiceNames(ns string) []string {
	return []string{platform.SAAPI, platform.SAAPI + "." + ns + ".svc", platform.SAAPI + "." + ns + ".svc.cluster.local"}
}

func chartIssuedCert(c *x509.Certificate, ns string) bool {
	return selfSigned(c) && slices.Contains(c.DNSNames, platform.SAAPI+"."+ns+".svc")
}

// servingCertificate is the pair in the felis-api Secret once refreshed, since the mounted copy lags behind it; without the cluster's answer it is the mounted one.
func (c *inClusterNodeControl) servingCertificate(ctx context.Context, cfg *config.Config, certFile, keyFile string, out io.Writer) (tls.Certificate, error) {
	ctx, cancel := context.WithTimeout(ctx, apiCertWait)
	defer cancel()
	var sec corev1.Secret
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error { return c.refreshAPICert(ctx, cfg, out) })
	if err == nil {
		err = c.cl.Get(ctx, client.ObjectKey{Namespace: c.controlNS, Name: platform.APITLSSecretName}, &sec)
	}
	if err != nil {
		fmt.Fprintf(out, "felis api: panel certificate: %v; serving the mounted one\n", err)
		return tls.LoadX509KeyPair(certFile, keyFile)
	}
	return tls.X509KeyPair(sec.Data[corev1.TLSCertKey], sec.Data[corev1.TLSPrivateKeyKey])
}

// panelAddresses are the public address and the primary ones of the control-plane nodes, whose further IPv6 addresses change with the network.
func (c *inClusterNodeControl) panelAddresses(ctx context.Context) ([]net.IP, error) {
	var nodes corev1.NodeList
	if err := c.cl.List(ctx, &nodes); err != nil {
		return nil, fmt.Errorf("list the nodes for the panel's addresses: %w", err)
	}
	raw := []string{os.Getenv("FELIS_PUBLIC_ADDRESS")}
	for i := range nodes.Items {
		if !placement.IsControlPlaneNode(&nodes.Items[i]) {
			continue
		}
		all := nodes.Items[i].Status.Addresses
		for _, kind := range []corev1.NodeAddressType{corev1.NodeInternalIP, corev1.NodeExternalIP} {
			if first := slices.IndexFunc(all, func(a corev1.NodeAddress) bool { return a.Type == kind }); first >= 0 {
				raw = append(raw, all[first].Address)
			}
		}
	}
	var addrs []net.IP
	for _, s := range raw {
		if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil && !slices.ContainsFunc(addrs, ip.Equal) {
			addrs = append(addrs, ip)
		}
	}
	return addrs, nil
}

// refreshAPICert reissues the chart's self-signed felis-api certificate when it does not cover the console hostnames and the panel's addresses.
func (c *inClusterNodeControl) refreshAPICert(ctx context.Context, cfg *config.Config, out io.Writer) error {
	n := configuredNames(cfg)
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
	chartIssued := chartIssuedCert(cert, c.controlNS)
	var addrs []net.IP
	if chartIssued {
		if addrs, err = c.panelAddresses(ctx); err != nil {
			return err
		}
	}
	covered := slices.Clone(hosts)
	for _, ip := range addrs {
		covered = append(covered, ip.String())
	}
	switch {
	case certCovers(cert, covered...):
		return nil
	case !chartIssued:
		fmt.Fprintf(out, "The certificate in Secret %s was installed by hand and does not cover %s; replace it with one that does.\n",
			platform.APITLSSecretName, strings.Join(hosts, " and "))
		return nil
	}
	cn := n.panel
	if cn == "" {
		cn = platform.SAAPI
	}
	certPEM, keyPEM, err := selfSignedCert(cn, append(apiServiceNames(c.controlNS), hosts...), addrs, apiCertDays, time.Now())
	if err != nil {
		return err
	}
	sec.Data[corev1.TLSCertKey], sec.Data[corev1.TLSPrivateKeyKey] = certPEM, keyPEM
	if err := c.cl.Update(ctx, &sec); err != nil {
		return fmt.Errorf("update Secret %s: %w", platform.APITLSSecretName, err)
	}
	fmt.Fprintf(out, "Reissued the self-signed felis-api certificate for %s\n", strings.Join(covered, ", "))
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
			return nodecontrol.Failure{Code: nodecontrol.FailureTunnelNotConnected, Err: errors.New("the tunnel connector did not connect to Cloudflare within 2 minutes; " +
				"check the tunnel token and that the cluster reaches Cloudflare on port 7844")}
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
