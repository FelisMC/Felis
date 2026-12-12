package watchdog

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
)

const (
	certFor            = 0
	certWarnWithin     = 30 * 24 * time.Hour
	certCriticalWithin = 7 * 24 * time.Hour
	certDialTimeout    = 5 * time.Second

	controlPlaneRole   = "node-role.kubernetes.io/control-plane"
	apiServerPort      = 6443
	defaultKubeletPort = 10250
)

func dialCerts(ctx context.Context, addr string) ([]*x509.Certificate, error) {
	d := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: certDialTimeout},
		Config:    &tls.Config{InsecureSkipVerify: true}, // #nosec G402 -- reads the expiry, trusts nothing
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return conn.(*tls.Conn).ConnectionState().PeerCertificates, nil
}

// nodeCertFinding reports the k3s certificate nearest expiry that the node's kubelet, and on a controller its API server, present; unreachable endpoints are skipped.
func nodeCertFinding(ctx context.Context, n *corev1.Node, now time.Time) *Finding {
	ip := nodeInternalIP(n)
	if ip == "" || !nodeReady(n) {
		return nil
	}
	kubelet := int(n.Status.DaemonEndpoints.KubeletEndpoint.Port)
	if kubelet == 0 {
		kubelet = defaultKubeletPort
	}
	endpoints := []struct{ addr, what, whatEN string }{
		{net.JoinHostPort(ip, strconv.Itoa(kubelet)), "kubelet", "kubelet"},
	}
	if _, ok := n.Labels[controlPlaneRole]; ok {
		endpoints = append(endpoints, struct{ addr, what, whatEN string }{net.JoinHostPort(ip, strconv.Itoa(apiServerPort)), "API 服务器", "API server"})
	}
	var soonest *x509.Certificate
	var what, whatEN string
	for _, e := range endpoints {
		certs, err := dialCerts(ctx, e.addr)
		if err != nil {
			continue
		}
		for _, c := range certs {
			if soonest == nil || c.NotAfter.Before(soonest.NotAfter) {
				soonest, what, whatEN = c, e.what, e.whatEN
			}
		}
	}
	if soonest == nil {
		return nil
	}
	left := soonest.NotAfter.Sub(now)
	if left >= certWarnWithin {
		return nil
	}
	sev := Warning
	if left < certCriticalWithin {
		sev = Critical
	}
	subject := fmt.Sprintf("节点 %s 上 k3s %s的证书（%s）", n.Name, what, soonest.Subject.CommonName)
	subjectEN := fmt.Sprintf("the k3s %s certificate on node %s (%s)", whatEN, n.Name, soonest.Subject.CommonName)
	when := soonest.NotAfter.UTC().Format("2006-01-02 15:04 UTC")
	f := &Finding{Key: "k3s-certs/" + n.Name, Severity: sev, For: certFor}
	// Certificates remain valid through NotAfter.
	if left < 0 {
		f.Summary = fmt.Sprintf("%s已于 %s 过期：k3s 组件之间无法再认证，集群 API、节点和面板对服务器的管理都会中断", subject, when)
		f.SummaryEN = fmt.Sprintf("%s expired at %s: the k3s components can no longer authenticate to each other, so the cluster API, the node and the panel's server management stop working", subjectEN, when)
	} else {
		days := int(left / (24 * time.Hour))
		f.Summary = fmt.Sprintf("%s将于 %s 过期（还剩 %d 天）：过期后 k3s 组件之间无法认证，集群 API、节点和面板对服务器的管理都会中断", subject, when, days)
		f.SummaryEN = fmt.Sprintf("%s expires at %s (%d days left): once it does, the k3s components can no longer authenticate to each other, so the cluster API, the node and the panel's server management stop working", subjectEN, when, days)
	}
	if soonest.IsCA {
		f.Hint = "a k3s CA certificate, which no restart renews: rotate it with `k3s certificate rotate-ca` (https://docs.felismc.com/en/operations/troubleshooting#k3s-certificates)"
	} else {
		f.Hint = fmt.Sprintf("on node %s run sudo systemctl restart k3s (k3s-agent on a worker): k3s renews its certificates near expiry as it starts, and running game servers keep running; check with sudo k3s certificate check (https://docs.felismc.com/en/operations/troubleshooting#k3s-certificates)", n.Name)
	}
	return f
}

func nodeInternalIP(n *corev1.Node) string {
	for _, a := range n.Status.Addresses {
		if a.Type == corev1.NodeInternalIP {
			return a.Address
		}
	}
	return ""
}

func nodeReady(n *corev1.Node) bool {
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}
