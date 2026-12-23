package main

import (
	"os"
	"strconv"
	"strings"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/platform"
)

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
