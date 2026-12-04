package main

import (
	"bytes"
	"net"
	"strings"
	"testing"
	"time"
)

func shrinkEgressGate(t *testing.T) {
	t.Helper()
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	dial, poll := egressDialTimeout, egressPollInterval
	egressDialTimeout, egressPollInterval = 200*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { egressDialTimeout, egressPollInterval = dial, poll })
}

func TestEgressGateRequiresPositiveReachability(t *testing.T) {
	shrinkEgressGate(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := ln.Addr().String()
	ln.Close()
	var out, errb bytes.Buffer
	if code := cmdEgressGate([]string{"--positive-probe", closed, "--probe", closed, "--wait", "20ms"}, &out, &errb); code != 1 {
		t.Fatal("unavailable probes allowed startup", code)
	}
}

func TestEgressGateWaitsForTheLock(t *testing.T) {
	shrinkEgressGate(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{}, 100)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
			accepted <- struct{}{}
		}
	}()
	go func() {
		for i := 0; i < 3; i++ {
			<-accepted
		}
		_ = ln.Close()
	}()
	var out, errb bytes.Buffer
	if code := cmdEgressGate([]string{"--probe", ln.Addr().String(), "--wait", "10s"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "egress lock is in effect") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestEgressGateRefusesAnOpenNetwork(t *testing.T) {
	shrinkEgressGate(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	var out, errb bytes.Buffer
	if code := cmdEgressGate([]string{"--probe", ln.Addr().String(), "--wait", "100ms"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(errb.String(), "not enforced") {
		t.Errorf("stderr = %q", errb.String())
	}
}

func TestEgressGateRejectsFailOpenFlag(t *testing.T) {
	shrinkEgressGate(t)
	var out, errb bytes.Buffer
	if code := cmdEgressGate([]string{"--probe", "127.0.0.1:1", "--fail-open"}, &out, &errb); code != 2 {
		t.Fatalf("exit %d, want 2 (removed --fail-open flag must be rejected)", code)
	}
}

func TestEgressGateRequiresEveryDeniedProbeBlocked(t *testing.T) {
	shrinkEgressGate(t)
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln1.Close()
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()

	for _, ln := range []net.Listener{ln1, ln2} {
		go func(l net.Listener) {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
			}
		}(ln)
	}

	// Only one listener closed -> second probe still answers, so startup must refuse.
	host2, port2, _ := net.SplitHostPort(ln2.Addr().String())
	t.Setenv("KUBERNETES_SERVICE_HOST", host2)
	t.Setenv("KUBERNETES_SERVICE_PORT", port2)
	_ = ln1.Close()
	var out, errb bytes.Buffer
	if code := cmdEgressGate([]string{"--probe", ln1.Addr().String(), "--wait", "80ms"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d while second denied probe %s still answers, want 1", code, ln2.Addr().String())
	}

	// Both probes unreachable -> gate passes.
	_ = ln2.Close()
	out.Reset()
	errb.Reset()
	if code := cmdEgressGate([]string{"--probe", ln1.Addr().String() + "," + ln2.Addr().String(), "--wait", "80ms"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d when all probes unreachable: %s", code, errb.String())
	}
}

func TestEgressGateDefaultsToTheKubernetesService(t *testing.T) {
	shrinkEgressGate(t)
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	var out, errb bytes.Buffer
	if code := cmdEgressGate(nil, &out, &errb); code != 2 {
		t.Fatalf("exit %d without a probe, want 2", code)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	_ = ln.Close() // closed: the lock reads as in effect at once
	t.Setenv("KUBERNETES_SERVICE_HOST", host)
	t.Setenv("KUBERNETES_SERVICE_PORT", port)
	out.Reset()
	if code := cmdEgressGate(nil, &out, &errb); code != 0 || !strings.Contains(out.String(), ln.Addr().String()) {
		t.Fatalf("exit %d, stdout %q", code, out.String())
	}
}
