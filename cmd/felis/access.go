package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/nodecontrol"
)

const accessUsage = "Usage: felis access local [-yes]"

// directAccessAddress says where the admin console is under direct access and how to reach it before its DNS record leads to this host.
func directAccessAddress(cfg *config.Config) string {
	direct := *cfg
	direct.Auth.ClientIPHeader, direct.Auth.AccessJWTAud = "", ""
	link := setupPanelURL(&direct, "")
	lines := []string{"Admin console under direct access: " + link}
	if entry := hostsEntry(link); entry != "" {
		names := configuredNames(cfg)
		lines = append(lines,
			"The DNS records of "+names.panel+" and "+names.admin+" have to lead to this host, with the Cloudflare proxy off (DNS only). "+
				"Until they do, add this line to the hosts file of the computer you browse from:",
			"", "    "+entry, "")
	}
	return strings.Join(lines, "\n")
}

// accessLocalPlan is what `felis access local` prints before it changes anything.
func accessLocalPlan(cfg *config.Config) string {
	former := "The panel no longer trusts the reverse proxy for the addresses of visitors."
	if cfg.Auth.AccessJWTAud != "" {
		former = "Felis removes its Cloudflare Tunnel connector; the tunnel and its DNS records stay in your Cloudflare account."
	}
	return strings.Join([]string{
		"Switching to direct access restarts felis-api and then the game proxy, which disconnects every player once. " + former,
		fmt.Sprintf("Before applying: open %d/tcp in the security group of the cloud provider, or forward it in the router.", setupPanelNodePort()),
		"The panel then uses its self-signed certificate, unless you stored one of your own. " +
			"A browser that has opened the panel with a trusted certificate may refuse it; use another browser then.",
		directAccessAddress(cfg),
		"To return to the present access method, apply it again under Platform settings -> Access & security in the panel.",
		"Nothing was changed. To apply: sudo felis access local -yes",
	}, "\n")
}

func cmdAccess(args []string, stdout, stderr io.Writer) int {
	const about = "Opens the panel on its own port again when its reverse proxy or Cloudflare Tunnel no longer works."
	if len(args) > 0 && wantsHelp(args[:1]) {
		fmt.Fprintln(stdout, accessUsage)
		fmt.Fprintln(stdout, about)
		return 0
	}
	if len(args) == 0 || args[0] != "local" {
		fmt.Fprintln(stderr, accessUsage)
		fmt.Fprintln(stderr, about)
		return 2
	}
	fs := flag.NewFlagSet("access local", flag.ContinueOnError)
	fs.SetOutput(stderr)
	yes := fs.Bool("yes", false, "apply the change; without it the plan is printed and nothing changes")
	fs.Usage = func() {
		fmt.Fprintln(stderr, accessUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return 2
	}
	cfg, err := config.Load(defaultSetupConfigPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis access local: %v\n", err)
		return 1
	}
	if cfg.Auth.DirectAccess() {
		fmt.Fprintf(stdout, "The panel already uses direct access, so nothing was changed.\n%s\n", directAccessAddress(cfg))
		return 0
	}
	if !*yes {
		fmt.Fprintln(stdout, accessLocalPlan(cfg))
		return 0
	}
	fmt.Fprintf(stdout, "%s\nfelis-api restarts once the change is saved, which can end this command early; "+
		"run sudo felis access local a minute later to see whether direct access is in use.\n", directAccessAddress(cfg))
	return runInPod("felis access local", nodecontrol.Request{Action: nodecontrol.ActionConnectionConfigure, ConfirmMaintenance: true,
		Params: map[string]string{"mode": "local"}}, stdout, stderr)
}
