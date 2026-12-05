package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"os/exec"
)

var firewallCmd = func(ctx context.Context, args ...string) error {
	return exec.CommandContext(ctx, "firewall-cmd", args...).Run()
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
		rule := fmt.Sprintf(`rule family="%s" source address="%s" port port="8472" protocol="udp" accept`, family, a.IP)
		if firewallCmd(ctx, "--permanent", "--query-rich-rule="+rule) == nil {
			continue
		}
		if err := firewallCmd(ctx, "--permanent", "--add-rich-rule="+rule); err != nil {
			return fmt.Errorf("firewalld: allow VXLAN from %s: %w", a.IP, err)
		}
	}
	return firewallCmd(ctx, "--reload")
}
