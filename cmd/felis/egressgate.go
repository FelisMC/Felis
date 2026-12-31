package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
)

// A dial that neither connects nor is refused within egressDialTimeout counts as blocked, as a policy that drops packets looks.
const (
	egressDialTimeout  = 500 * time.Millisecond
	egressPollInterval = 200 * time.Millisecond
)

func resolveDeniedProbes(probeFlag, k8sHost, k8sPort string) ([]string, error) {
	var probes []string
	add := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr != "" && !slices.Contains(probes, addr) {
			probes = append(probes, addr)
		}
	}
	for _, entry := range strings.Split(probeFlag, ",") {
		add(entry)
	}
	if k8sHost != "" && k8sPort != "" {
		add(net.JoinHostPort(k8sHost, k8sPort))
	}
	if len(probes) == 0 {
		return nil, fmt.Errorf("no --probe and no KUBERNETES_SERVICE_HOST/PORT to default to")
	}
	return probes, nil
}

func firstReachableProbe(ctx context.Context, probes []string, timeout time.Duration) (string, error) {
	for _, addr := range probes {
		conn, err := dialWithTimeout(ctx, addr, timeout)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err == nil {
			_ = conn.Close()
			return addr, nil
		}
	}
	return "", nil
}

// Wait for NetworkPolicy enforcement before starting untrusted workloads; always fail closed.
func cmdEgressGate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("egress-gate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	probe := fs.String("probe", "", "comma-separated host:port endpoints the pod's NetworkPolicy must deny")
	positive := fs.String("positive-probe", "", "allowed host:port that must remain reachable during denial checks")
	wait := fs.Duration("wait", 2*time.Minute, "how long a denied probe may keep answering before the gate refuses startup")
	kubernetes := fs.Bool("kubernetes", true, "deny the Kubernetes API as well")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var k8sHost, k8sPort string
	if *kubernetes {
		k8sHost, k8sPort = os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	}
	deniedProbes, err := resolveDeniedProbes(*probe, k8sHost, k8sPort)
	if err != nil {
		fmt.Fprintf(stderr, "felis egress-gate: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	start := time.Now()
	for {
		openAddr, err := egressProbe(ctx, *positive, deniedProbes)
		late := time.Since(start) >= *wait
		switch {
		case ctx.Err() != nil:
			fmt.Fprintf(stderr, "felis egress-gate: canceled: %v\n", ctx.Err())
			return 1
		case err == nil && openAddr == "":
			fmt.Fprintf(stdout, "felis egress-gate: %s unreachable after %s; the egress lock is in effect\n",
				strings.Join(deniedProbes, ", "), time.Since(start).Round(time.Millisecond))
			return 0
		case late && err != nil:
			fmt.Fprintln(stderr, "felis egress-gate: positive probe unavailable; refusing to start", err)
			return 1
		case late:
			fmt.Fprintf(stderr, "felis egress-gate: %s still answers after %s: the namespace's NetworkPolicy is not enforced "+
				"(a CNI without NetworkPolicy support, or k3s started with --disable-network-policy); refusing to start\n",
				openAddr, *wait)
			return 1
		}
		select {
		case <-ctx.Done():
		case <-time.After(egressPollInterval):
		}
	}
}

// egressProbe is the first denied probe that still answers, or the positive probe's dial error.
func egressProbe(ctx context.Context, positive string, denied []string) (string, error) {
	if positive != "" {
		conn, err := dialWithTimeout(ctx, positive, egressDialTimeout)
		if err != nil {
			return "", err
		}
		conn.Close()
	}
	return firstReachableProbe(ctx, denied, egressDialTimeout)
}

func dialWithTimeout(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var d net.Dialer
	return d.DialContext(dctx, "tcp", addr)
}
