package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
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
	if firewallCmd(ctx, "--state") != nil {
		fmt.Fprintf(stderr, "firewalld is not running: open 8472/udp (Flannel VXLAN) on this worker to %s only and keep it closed to the internet.\n", u.Hostname())
		return nil
	}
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
