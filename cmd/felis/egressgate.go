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

// Vars so tests can shrink them. A dial that neither connects nor is refused
// within egressDialTimeout counts as blocked: a policy that drops packets looks
// exactly like that.
var (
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
	if err := fs.Parse(args); err != nil {
		return 2
	}
	deniedProbes, err := resolveDeniedProbes(*probe, os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT"))
	if err != nil {
		fmt.Fprintf(stderr, "felis egress-gate: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	start := time.Now()
	for {
		if *positive != "" {
			allowed, err := dialWithTimeout(ctx, *positive, egressDialTimeout)
			if err != nil {
				if ctx.Err() != nil {
					fmt.Fprintf(stderr, "felis egress-gate: canceled: %v\n", ctx.Err())
					return 1
				}
				if time.Since(start) >= *wait {
					fmt.Fprintln(stderr, "felis egress-gate: positive probe unavailable; refusing to start", err)
					return 1
				}
				if waitErr := waitCtx(ctx, egressPollInterval); waitErr != nil {
					fmt.Fprintf(stderr, "felis egress-gate: canceled: %v\n", waitErr)
					return 1
				}
				continue
			}
			_ = allowed.Close()
		}
		openAddr, err := firstReachableProbe(ctx, deniedProbes, egressDialTimeout)
		if err != nil {
			fmt.Fprintf(stderr, "felis egress-gate: canceled: %v\n", err)
			return 1
		}
		if openAddr == "" {
			fmt.Fprintf(stdout, "felis egress-gate: %s unreachable after %s; the egress lock is in effect\n",
				strings.Join(deniedProbes, ", "), time.Since(start).Round(time.Millisecond))
			return 0
		}
		if time.Since(start) >= *wait {
			fmt.Fprintf(stderr, "felis egress-gate: %s still answers after %s: the namespace's NetworkPolicy is not enforced "+
				"(a CNI without NetworkPolicy support, or k3s started with --disable-network-policy); refusing to start\n",
				openAddr, *wait)
			return 1
		}
		if waitErr := waitCtx(ctx, egressPollInterval); waitErr != nil {
			fmt.Fprintf(stderr, "felis egress-gate: canceled: %v\n", waitErr)
			return 1
		}
	}
}

func dialWithTimeout(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var d net.Dialer
	return d.DialContext(dctx, "tcp", addr)
}
