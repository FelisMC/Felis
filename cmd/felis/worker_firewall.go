package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
)

func firewallCmd(ctx context.Context, args ...string) error {
	return exec.CommandContext(ctx, "firewall-cmd", args...).Run()
}

// firewallZoneTowards names the firewalld zone of the interface that leads to ip; an interface bound to no zone is in the default zone.
func firewallZoneTowards(ctx context.Context, ip net.IP) (string, error) {
	route, _ := exec.CommandContext(ctx, "ip", "route", "get", ip.String()).Output()
	fields := strings.Fields(string(route))
	if i := slices.Index(fields, "dev"); i >= 0 && i+1 < len(fields) {
		zone, err := exec.CommandContext(ctx, "firewall-cmd", "--get-zone-of-interface="+fields[i+1]).Output()
		if name := strings.TrimSpace(string(zone)); err == nil && name != "" {
			return name, nil
		}
	}
	zone, err := exec.CommandContext(ctx, "firewall-cmd", "--get-default-zone").Output()
	if err != nil {
		return "", fmt.Errorf("firewalld: read the default zone: %w", err)
	}
	return strings.TrimSpace(string(zone)), nil
}

// ufwOutput runs ufw in English, whatever the language of the host.
func ufwOutput(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "ufw", args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return "", errors.New(strings.TrimSpace(string(exit.Stderr)))
	}
	return string(out), err
}

func ufwActive(ctx context.Context) bool {
	status, err := ufwOutput(ctx, "status")
	return err == nil && strings.HasPrefix(status, "Status: active")
}

// workerPorts carry Flannel VXLAN and the kubelet, from which metrics-server reads the use of CPU and memory.
var workerPorts = []string{"8472/udp", "10250/tcp"}

// admitController opens workerPorts on this worker to the controller alone.
func admitController(ctx context.Context, serverURL string, stderr io.Writer) error {
	u, err := url.Parse(serverURL)
	if err != nil {
		return err
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
	if err != nil {
		return fmt.Errorf("resolve %s: %w", u.Hostname(), err)
	}
	if firewallCmd(ctx, "--state") == nil {
		return admitInFirewalld(ctx, addrs)
	}
	if ufwActive(ctx) {
		return admitInUFW(ctx, addrs, stderr)
	}
	fmt.Fprintf(stderr, "Neither firewalld nor ufw is active: if another firewall filters this worker, open 8472/udp (Flannel VXLAN) and 10250/tcp (kubelet) in it to %s only.\n", u.Hostname())
	return nil
}

func admitInFirewalld(ctx context.Context, addrs []net.IPAddr) error {
	for _, a := range addrs {
		family := "ipv4"
		if a.IP.To4() == nil {
			family = "ipv6"
		}
		zone, err := firewallZoneTowards(ctx, a.IP)
		if err != nil {
			return err
		}
		for _, spec := range workerPorts {
			port, protocol, _ := strings.Cut(spec, "/")
			rule := fmt.Sprintf(`rule family="%s" source address="%s" port port="%s" protocol="%s" accept`, family, a.IP, port, protocol)
			if firewallCmd(ctx, "--permanent", "--zone="+zone, "--query-rich-rule="+rule) == nil {
				continue
			}
			if err := firewallCmd(ctx, "--permanent", "--zone="+zone, "--add-rich-rule="+rule); err != nil {
				return fmt.Errorf("firewalld: allow %s from %s: %w", spec, a.IP, err)
			}
		}
	}
	return firewallCmd(ctx, "--reload")
}

// admitInUFW adds rules with the comment by which the uninstall script finds them.
func admitInUFW(ctx context.Context, addrs []net.IPAddr, stderr io.Writer) error {
	added, err := ufwOutput(ctx, "show", "added")
	if err != nil {
		return fmt.Errorf("ufw: list the rules: %w", err)
	}
	for _, a := range addrs {
		for _, spec := range workerPorts {
			port, protocol, _ := strings.Cut(spec, "/")
			rule := fmt.Sprintf("allow from %s to any port %s proto %s", a.IP, port, protocol)
			if strings.Contains(added, "ufw "+rule) {
				continue
			}
			if _, err := ufwOutput(ctx, append(strings.Fields(rule), "comment", "Felis")...); err != nil {
				return fmt.Errorf("ufw: %s: %w", rule, err)
			}
			fmt.Fprintf(stderr, "Added a rule to ufw: %s\n", rule)
		}
	}
	return nil
}
