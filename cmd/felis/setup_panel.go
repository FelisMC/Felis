package main

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/config"
)

const defaultPanelNodePort = 30443

type panelAccessResult struct {
	url string
	err error
}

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

func localPanelURL(rootDomain, adminHostname string) string {
	host := defaultAdminHostname(rootDomain, adminHostname)
	if host == "" {
		return ""
	}
	return fmt.Sprintf("https://%s:%d", host, setupPanelNodePort())
}

func rootDomainEmbeddedIP(rootDomain string) string {
	domain := strings.TrimSpace(strings.TrimSuffix(rootDomain, "."))
	for _, suffix := range []string{".nip.io", ".sslip.io"} {
		base := strings.TrimSuffix(domain, suffix)
		if base == domain {
			continue
		}
		if ip := net.ParseIP(base); ip != nil {
			return ip.String()
		}
	}
	return ""
}

// Use literal IPs for nip.io/sslip.io and omit the default game port.
func setupGameAddress(rootDomain string, gamePort int) string {
	host := rootDomainEmbeddedIP(rootDomain)
	if host == "" {
		host = strings.TrimSpace(strings.TrimSuffix(rootDomain, "."))
	}
	if host == "" {
		return ""
	}
	if gamePort == 0 || gamePort == 25565 {
		return host
	}
	return net.JoinHostPort(host, strconv.Itoa(gamePort))
}

func localPanelOrigin() string {
	return fmt.Sprintf("https://127.0.0.1:%d", setupPanelNodePort())
}

func checkPanelAccess(rootDomain, adminHostname string) panelAccessResult {
	base := localPanelURL(rootDomain, adminHostname)
	if base == "" {
		return panelAccessResult{err: fmt.Errorf("root domain is empty")}
	}
	hostURL, err := url.Parse(base)
	if err != nil {
		return panelAccessResult{url: base, err: err}
	}
	probeBase := fmt.Sprintf("https://127.0.0.1:%d", setupPanelNodePort())
	client := &http.Client{
		Timeout:   8 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec
	}
	defer client.CloseIdleConnections()
	for _, target := range []string{probeBase + "/healthz", probeBase + "/", probeBase + "/config.json"} {
		if err := probePanelEndpoint(client, target, hostURL.Hostname()); err != nil {
			return panelAccessResult{url: base, err: err}
		}
	}
	return panelAccessResult{url: base}
}

func probePanelEndpoint(client *http.Client, target, hostHeader string) error {
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Host = hostHeader
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s returned HTTP %d", target, resp.StatusCode)
	}
	if !strings.HasSuffix(target, "/config.json") {
		return nil
	}
	var cfg struct {
		APIBase    string `json:"apiBase"`
		RootDomain string `json:"rootDomain"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&cfg); err != nil {
		return fmt.Errorf("decode config.json: %w", err)
	}
	if cfg.APIBase != "/api/v1" || (cfg.RootDomain == "" && net.ParseIP(hostHeader) == nil && !strings.EqualFold(hostHeader, "localhost")) {
		return fmt.Errorf("config.json is incomplete")
	}
	return nil
}
