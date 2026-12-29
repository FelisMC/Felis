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

// allowControllerVXLAN opens Flannel VXLAN (8472/udp) on this worker to the controller alone.
func allowControllerVXLAN(ctx context.Context, serverURL string, stderr io.Writer) error {
	u, err := url.Parse(serverURL)
	if err != nil {
		return err
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
	if err != nil {
		return fmt.Errorf("resolve %s: %w", u.Hostname(), err)
	}
	if firewallCmd(ctx, "--state") == nil {
		return allowVXLANInFirewalld(ctx, addrs)
	}
	if ufwActive(ctx) {
		return allowVXLANInUFW(ctx, addrs, stderr)
	}
	fmt.Fprintf(stderr, "Neither firewalld nor ufw is active: if another firewall filters this worker, open 8472/udp (Flannel VXLAN) in it to %s only.\n", u.Hostname())
	return nil
}

func allowVXLANInFirewalld(ctx context.Context, addrs []net.IPAddr) error {
	for _, a := range addrs {
		family := "ipv4"
		if a.IP.To4() == nil {
			family = "ipv6"
		}
		zone, err := firewallZoneTowards(ctx, a.IP)
		if err != nil {
			return err
		}
		rule := fmt.Sprintf(`rule family="%s" source address="%s" port port="8472" protocol="udp" accept`, family, a.IP)
		if firewallCmd(ctx, "--permanent", "--zone="+zone, "--query-rich-rule="+rule) == nil {
			continue
		}
		if err := firewallCmd(ctx, "--permanent", "--zone="+zone, "--add-rich-rule="+rule); err != nil {
			return fmt.Errorf("firewalld: allow VXLAN from %s: %w", a.IP, err)
		}
	}
	return firewallCmd(ctx, "--reload")
}

// allowVXLANInUFW adds rules with the comment by which the uninstall script finds them.
func allowVXLANInUFW(ctx context.Context, addrs []net.IPAddr, stderr io.Writer) error {
	added, err := ufwOutput(ctx, "show", "added")
	if err != nil {
		return fmt.Errorf("ufw: list the rules: %w", err)
	}
	for _, a := range addrs {
		rule := fmt.Sprintf("allow from %s to any port 8472 proto udp", a.IP)
		if strings.Contains(added, "ufw "+rule) {
			continue
		}
		if _, err := ufwOutput(ctx, append(strings.Fields(rule), "comment", "Felis")...); err != nil {
			return fmt.Errorf("ufw: %s: %w", rule, err)
		}
		fmt.Fprintf(stderr, "Added a rule to ufw: %s\n", rule)
	}
	return nil
}
