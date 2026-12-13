package main

import (
	"os"
	"strconv"
	"strings"

	"felis.lolicon.best/internal/config"
)

const defaultPanelNodePort = 30443

func setupPanelNodePort() int {
	raw := strings.TrimSpace(os.Getenv("FELIS_PANEL_NODEPORT"))
	if raw == "" {
		return defaultPanelNodePort
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 30000 || port > 32767 {
		return defaultPanelNodePort
	}
	return port
}

// panelLinkPort is the port panel links carry: the NodePort under direct access, none behind a reverse proxy or tunnel.
func panelLinkPort(auth config.AuthConfig, nodePort func() int) int {
	if auth.DirectAccess() {
		return nodePort()
	}
	return 0
}
