package main

import (
	"cmp"
	"os"
	"strconv"
	"strings"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/platform"
)

// consoleAddress is the address panel links carry when no domain is set.
func consoleAddress() string {
	return cmp.Or(strings.TrimSpace(os.Getenv("FELIS_PUBLIC_ADDRESS")), strings.TrimSpace(os.Getenv("FELIS_HOST_IP")))
}

// thisNode is the node this command's Pod runs on, or the host's own name outside a cluster.
func thisNode() string {
	if node := os.Getenv("FELIS_NODE_NAME"); node != "" {
		return node
	}
	host, _ := os.Hostname()
	return host
}

func setupPanelNodePort() int {
	raw := strings.TrimSpace(os.Getenv("FELIS_PANEL_NODEPORT"))
	if raw == "" {
		return int(platform.DefaultPanelNodePort)
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 30000 || port > 32767 {
		return int(platform.DefaultPanelNodePort)
	}
	return port
}

// panelLinkPort is the port panel links carry: the NodePort under direct access, none behind a reverse proxy or tunnel.
func panelLinkPort(auth config.AuthConfig) int {
	if auth.DirectAccess() {
		return setupPanelNodePort()
	}
	return 0
}
