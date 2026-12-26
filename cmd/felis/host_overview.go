package main

import (
	"cmp"
	"sort"
	"strings"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/watchdog"
)

// Host overview data must not contain secrets.
type hostOverview struct {
	Host      string    `json:"host"`
	Namespace string    `json:"namespace"`
	At        time.Time `json:"at"`
	Version   string    `json:"version"`

	Disks  []hostDisk  `json:"disks"`
	Memory *hostMemory `json:"memory,omitempty"`
	// MeasuredAt is when the watchdog measured the disks and the memory.
	MeasuredAt *time.Time `json:"measuredAt,omitempty"`
	Units      []hostUnit `json:"units"`
	Proxy      hostProxy  `json:"proxy"`

	Alerts      []hostAlert `json:"alerts"`
	AlertsError string      `json:"alertsError,omitempty"`
	QuietUntil  *time.Time  `json:"quietUntil,omitempty"`
	// Ignored lists every key the owner ignores, firing or not, so each can be restored.
	Ignored []string `json:"ignored"`

	DatabaseBackups      []hostBundle `json:"databaseBackups"`
	DatabaseBackupsError string       `json:"databaseBackupsError,omitempty"`
	Offsite              hostOffsite  `json:"offsite"`

	Settings   hostSettingsView `json:"settings"`
	Connection hostConnection   `json:"connection"`
	Storage    hostStorage      `json:"storage"`
	RootDomain string           `json:"rootDomain"`
}

type hostDisk struct {
	Path      string `json:"path"`
	Total     uint64 `json:"total"`
	Available uint64 `json:"available"`
}

type hostMemory struct {
	Total     uint64 `json:"total"`
	Available uint64 `json:"available"`
}

// hostUnit is a scheduled task; Active is active, activating (a run is under way), failed (the last run failed) or inactive (suspended).
type hostUnit struct {
	Name   string     `json:"name"`
	Active string     `json:"active"`
	Last   *time.Time `json:"last,omitempty"`
}

type hostProxy struct {
	Address   string `json:"address,omitempty"`
	Reachable *bool  `json:"reachable,omitempty"`
}

type hostAlert struct {
	watchdog.Finding
	FirstSeen time.Time  `json:"firstSeen"`
	Notified  *time.Time `json:"notified,omitempty"`
	Ignored   bool       `json:"ignored,omitempty"`
}

type hostBundle struct {
	Name    string    `json:"name"`
	Label   string    `json:"label"`
	Size    int64     `json:"size"`
	Created time.Time `json:"created"`
}

type hostOffsite struct {
	Configured bool   `json:"configured"`
	Endpoint   string `json:"endpoint,omitempty"`
	Bucket     string `json:"bucket,omitempty"`
	Region     string `json:"region,omitempty"`
	Prefix     string `json:"prefix,omitempty"`
	DBKeep     int    `json:"dbKeep,omitempty"`
	// KeyKept says the cluster holds the key that seals the copies.
	KeyKept bool            `json:"keyKept"`
	Syncing bool            `json:"syncing,omitempty"`
	Status  *offsite.Status `json:"status,omitempty"`
	Error   string          `json:"error,omitempty"`
}

type hostSettingsView struct {
	// DBBackupTime is the daily backup's HH:MM, empty when the CronJob's schedule is not a daily time.
	DBBackupTime string `json:"dbBackupTime"`
	DBBackupKeep int    `json:"dbBackupKeep"`
	VelocityXmx  string `json:"velocityXmx"`
}

type hostConnection struct {
	// Mode is cloudflare (an Access audience is set), reverse-proxy (clients come in X-Forwarded-For) or local.
	Mode      string `json:"mode"`
	PanelHost string `json:"panelHost"`
	AdminHost string `json:"adminHost"`
	// PasskeyDomain is the domain current passkeys belong to, empty while no hostname is set.
	PasskeyDomain string `json:"passkeyDomain,omitempty"`
	// AccessAud and AccessTeamDomain name the Cloudflare Access application whose tokens the admin console verifies.
	AccessAud        string `json:"accessAud"`
	AccessTeamDomain string `json:"accessTeamDomain"`
	// TrustedProxies lists reverse-proxy ranges trusted beyond loopback and the cluster nodes.
	TrustedProxies []string `json:"trustedProxies"`
	// PanelPort is the node port that serves the panel under direct access.
	PanelPort int `json:"panelPort"`
}

type hostStorage struct {
	Mode     string `json:"mode"`
	Endpoint string `json:"endpoint,omitempty"`
	Bucket   string `json:"bucket,omitempty"`
	Region   string `json:"region,omitempty"`
}

func hostAlertsFrom(open map[string]*watchdog.Alert, ignored map[string]bool) ([]hostAlert, []string) {
	ignoredKeys := []string{}
	for key := range ignored {
		ignoredKeys = append(ignoredKeys, key)
	}
	sort.Strings(ignoredKeys)
	alerts := []hostAlert{}
	for _, a := range open {
		if !a.ClearedAt.IsZero() {
			continue
		}
		alert := hostAlert{Finding: a.Finding, FirstSeen: a.FirstSeen, Ignored: ignored[a.Key]}
		if !a.Notified.IsZero() {
			n := a.Notified
			alert.Notified = &n
		}
		alerts = append(alerts, alert)
	}
	sort.Slice(alerts, func(i, j int) bool { return alerts[i].Key < alerts[j].Key })
	return alerts, ignoredKeys
}

func connectionOf(cfg *config.Config, defaultProxies []string) hostConnection {
	c := hostConnection{Mode: "local", PanelHost: cfg.Auth.PanelHostname, AdminHost: cfg.Auth.AdminHostname, TrustedProxies: []string{}, PanelPort: setupPanelNodePort(),
		PasskeyDomain: cmp.Or(cfg.Auth.PasskeyDomain, configuredNames(cfg).panel)}
	switch {
	case cfg.Auth.AccessJWTAud != "":
		c.Mode = "cloudflare"
		if cfg.Auth.HasExplicitAccessAUD() {
			c.AccessAud, c.AccessTeamDomain = cfg.Auth.AccessJWTAud, cfg.Auth.AccessTeamDomain
		}
	case !cfg.Auth.DirectAccess():
		c.Mode = "reverse-proxy"
		c.TrustedProxies = extraTrustedProxies(cfg.Auth, defaultProxies)
	}
	return c
}

func storageOf(cfg *config.Config) hostStorage {
	base := cfg.Registry.UserUploadsContext
	if !strings.HasPrefix(strings.ToLower(base), "s3://") {
		return hostStorage{Mode: "local"}
	}
	bucket, _, _ := strings.Cut(base[len("s3://"):], "/")
	return hostStorage{Mode: "s3", Endpoint: cfg.Registry.S3.Endpoint, Bucket: bucket, Region: cfg.Registry.S3.Region}
}
