package main

import (
	"slices"
	"testing"

	"felis.lolicon.best/internal/config"
)

func passkeyConfig(root, panel, admin, passkeyDomain string) *config.Config {
	cfg := &config.Config{}
	cfg.Server.RootDomain = root
	cfg.Auth.PanelHostname, cfg.Auth.AdminHostname, cfg.Auth.PasskeyDomain = panel, admin, passkeyDomain
	return cfg
}

func TestUpgradeKeepsRegisteredPasskeysWorking(t *testing.T) {
	for name, cfg := range map[string]*config.Config{
		"default hosts": passkeyConfig("example.com", "", "", ""),
		"sibling hosts": passkeyConfig("example.com", "console.example.com", "admin.example.com", ""),
	} {
		if err := movePasskeyDomain(cfg, configuredNames(cfg)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if id, _ := passkeyRelyingParty(cfg, 30443); id != "console.example.com" {
			t.Errorf("%s: relying party %q, want console.example.com", name, id)
		}
	}
}

func TestPasskeysOnTheRootDomainStayLimitedToTheConsoles(t *testing.T) {
	cfg := passkeyConfig("example.com", "", "", "")
	before := configuredNames(cfg)
	cfg.Auth.AdminHostname = "op-console.example.com"
	if err := movePasskeyDomain(cfg, before); err != nil {
		t.Fatal(err)
	}
	id, origins := passkeyRelyingParty(cfg, 30443)
	want := []string{
		"https://console.example.com", "https://console.example.com:30443",
		"https://op-console.example.com", "https://op-console.example.com:30443",
	}
	if id != "example.com" || !slices.Equal(origins, want) {
		t.Fatalf("relying party %q with origins %q", id, origins)
	}

	before = configuredNames(cfg)
	cfg.Auth.AdminHostname = "admin.elsewhere.net"
	if err := movePasskeyDomain(cfg, before); err == nil {
		t.Fatal("an admin console outside the panel's domains was accepted")
	}
}
