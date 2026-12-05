package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestWorkerJoinOpensVXLANToTheControllerOnly(t *testing.T) {
	prev := firewallCmd
	defer func() { firewallCmd = prev }()

	var added []string
	reloaded := false
	running := true
	firewallCmd = func(_ context.Context, args ...string) error {
		switch {
		case args[0] == "--state" && !running:
			return errors.New("not running")
		case slices.Contains(args, "--reload"):
			reloaded = true
		case strings.HasPrefix(args[len(args)-1], "--query-rich-rule="):
			return errors.New("absent")
		case strings.HasPrefix(args[len(args)-1], "--add-rich-rule="):
			added = append(added, strings.TrimPrefix(args[len(args)-1], "--add-rich-rule="))
		}
		return nil
	}

	var warn strings.Builder
	if err := allowControllerVXLAN(context.Background(), "https://192.0.2.10:6443", &warn); err != nil {
		t.Fatal(err)
	}
	if want := `rule family="ipv4" source address="192.0.2.10" port port="8472" protocol="udp" accept`; len(added) != 1 || added[0] != want || !reloaded {
		t.Fatalf("firewalld rules added = %q (reloaded %v), want only %q", added, reloaded, want)
	}

	added, running = nil, false
	if err := allowControllerVXLAN(context.Background(), "https://192.0.2.10:6443", &warn); err != nil {
		t.Fatal(err)
	}
	if len(added) != 0 || !strings.Contains(warn.String(), "8472/udp") {
		t.Fatalf("without firewalld: added %q, warning %q", added, warn.String())
	}
}
