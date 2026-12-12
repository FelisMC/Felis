package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/watchdog"
)

// Host overview data must not contain secrets.
type hostOverview struct {
	Host    string    `json:"host"`
	At      time.Time `json:"at"`
	Version string    `json:"version"`

	Disks  []hostDisk  `json:"disks"`
	Memory *hostMemory `json:"memory,omitempty"`
	Units  []hostUnit  `json:"units"`
	Proxy  hostProxy   `json:"proxy"`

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

type hostUnit struct {
	Name   string `json:"name"`
	Active string `json:"active"`
	// Next and Last are a timer's next and last trigger.
	Next *time.Time `json:"next,omitempty"`
	Last *time.Time `json:"last,omitempty"`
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
	// KeyKept says offsite.env holds the key that seals the copies.
	KeyKept bool            `json:"keyKept"`
	Status  *offsite.Status `json:"status,omitempty"`
	Error   string          `json:"error,omitempty"`
}

type hostSettingsView struct {
	// DBBackupTime is the daily backup's HH:MM, empty when the timer says something else.
	DBBackupTime string `json:"dbBackupTime"`
	DBBackupKeep int    `json:"dbBackupKeep"`
	VelocityXmx  string `json:"velocityXmx"`
}

type hostConnection struct {
	// Mode is cloudflare (an Access audience is set), reverse-proxy (the client address
	// comes in X-Forwarded-For) or local.
	Mode      string `json:"mode"`
	PanelHost string `json:"panelHost"`
	AdminHost string `json:"adminHost"`
	// AccessAud and AccessTeamDomain name the Cloudflare Access application whose tokens the admin console verifies.
	AccessAud        string `json:"accessAud"`
	AccessTeamDomain string `json:"accessTeamDomain"`
	// TrustedProxies lists reverse-proxy ranges trusted beyond loopback and the cluster nodes.
	TrustedProxies []string `json:"trustedProxies"`
}

type hostStorage struct {
	Mode     string `json:"mode"`
	Endpoint string `json:"endpoint,omitempty"`
	Bucket   string `json:"bucket,omitempty"`
	Region   string `json:"region,omitempty"`
}

func (e nodeExecutor) overview(ctx context.Context) (any, error) {
	env, err := hostStatusEnv(systemdUnitDir)
	if err != nil {
		return nil, err
	}
	v := hostOverview{
		Host:            env.host,
		At:              env.now.UTC(),
		Version:         resolvedVersion(),
		Disks:           collectHostDisks(env.w.diskPaths),
		Units:           mergeScheduledUnits(hostUnits(ctx, env), e.scheduler),
		Alerts:          []hostAlert{},
		DatabaseBackups: []hostBundle{},
	}
	if total, avail, ok := readMeminfo(env.meminfo); ok {
		v.Memory = &hostMemory{Total: total, Available: avail}
	}
	v.Proxy = probeHostProxy(ctx, env.w.proxyAddr)
	v.Alerts, v.Ignored, v.AlertsError = collectHostAlerts(env.w)
	if until := watchdog.QuietUntil(env.w.quietPath); until.After(env.now) {
		v.QuietUntil = &until
	}
	if bundles, err := dbbackup.List(dbbackup.DefaultDir); err != nil {
		v.DatabaseBackupsError = err.Error()
	} else {
		for _, b := range bundles {
			v.DatabaseBackups = append(v.DatabaseBackups, hostBundle{Name: b.Name, Label: b.Label, Size: b.Size, Created: b.Created})
		}
	}
	v.Offsite = collectHostOffsite(env.cfg.Offsite, env.w.offsiteStatus)
	v.Settings = currentHostSettings(systemdUnitDir)
	v.Connection = connectionOf(env.cfg, defaultReverseProxyCIDRs(nil, os.Getenv("FELIS_HOST_IP")))
	v.Storage = storageOf(env.cfg)
	v.RootDomain = env.cfg.Server.RootDomain
	return v, nil
}

func collectHostDisks(paths string) []hostDisk {
	var disks []hostDisk
	seen := map[uint64]bool{}
	for _, p := range splitList(paths) {
		var st syscall.Stat_t
		if syscall.Stat(p, &st) != nil || seen[uint64(st.Dev)] {
			continue
		}
		seen[uint64(st.Dev)] = true
		var fs syscall.Statfs_t
		if syscall.Statfs(p, &fs) != nil || fs.Blocks == 0 {
			continue
		}
		bsize := uint64(fs.Bsize)
		disks = append(disks, hostDisk{Path: p, Total: uint64(fs.Blocks) * bsize, Available: uint64(fs.Bavail) * bsize})
	}
	return disks
}

func probeHostProxy(ctx context.Context, addr string) hostProxy {
	if addr == "" {
		return hostProxy{}
	}
	reachable := false
	if conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", addr); err == nil {
		conn.Close()
		reachable = true
	}
	return hostProxy{Address: addr, Reachable: &reachable}
}

func collectHostAlerts(w watchdogFlags) ([]hostAlert, []string, string) {
	var errMsg string
	ignored, err := watchdog.LoadIgnored(w.ignorePath)
	if err != nil {
		errMsg = err.Error()
	}
	state, err := watchdog.LoadState(watchdog.NewestState(w.statePath, w.fallbackState))
	if err != nil {
		alerts, ignoredKeys := hostAlertsFrom(nil, ignored)
		return alerts, ignoredKeys, err.Error()
	}
	alerts, ignoredKeys := hostAlertsFrom(state.Alerts, ignored)
	return alerts, ignoredKeys, errMsg
}

// hostAlertsFrom lists the open alerts by key, and every ignored key.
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

func collectHostOffsite(o config.OffsiteConfig, statusPath string) hostOffsite {
	out := hostOffsite{Configured: o.Enabled(), Endpoint: o.Endpoint, Bucket: o.Bucket, Region: o.Region, Prefix: o.Prefix, DBKeep: o.DBKeep}
	if _, err := offsiteKey(); err == nil {
		out.KeyKept = true
	}
	if !o.Enabled() {
		return out
	}
	if st, err := offsite.ReadStatus(statusPath); err != nil {
		out.Error = err.Error()
	} else {
		out.Status = st
	}
	return out
}

// hostUnits reads the installer's long-running services and timers: whether each is
// active and, for a timer, when it fires next and last fired.
func hostUnits(ctx context.Context, env statusEnv) []hostUnit {
	var units []hostUnit
	for _, name := range append(append([]string{}, hostServices...), "cloudflared-felis.service") {
		if _, err := os.Stat(filepath.Join(env.unitDir, name)); err != nil {
			continue
		}
		units = append(units, hostUnit{Name: name, Active: unitActiveState(ctx, doctorEnv{run: env.run}, name)})
	}
	timers, _ := filepath.Glob(filepath.Join(env.unitDir, "felis-*.timer"))
	sort.Strings(timers)
	for _, path := range timers {
		name := filepath.Base(path)
		u := hostUnit{Name: name, Active: unitActiveState(ctx, doctorEnv{run: env.run}, name)}
		show, _ := env.run(ctx, "systemctl", "show", "--timestamp=unix", "-p", "NextElapseUSecRealtime", "-p", "LastTriggerUSec", name)
		for _, ln := range strings.Split(string(show), "\n") {
			k, val, ok := strings.Cut(strings.TrimSpace(ln), "=")
			if !ok {
				continue
			}
			sec, _ := strconv.ParseInt(strings.TrimPrefix(val, "@"), 10, 64)
			if sec <= 0 {
				continue
			}
			t := time.Unix(sec, 0).UTC()
			switch k {
			case "NextElapseUSecRealtime":
				u.Next = &t
			case "LastTriggerUSec":
				u.Last = &t
			}
		}
		units = append(units, u)
	}
	return units
}

func mergeScheduledUnits(units []hostUnit, sched *hostScheduler) []hostUnit {
	if sched == nil {
		return units
	}
	seen := map[string]bool{}
	for _, u := range units {
		seen[u.Name] = true
	}
	for _, u := range sched.Statuses() {
		if !seen[u.Name] {
			units = append(units, u)
		}
	}
	return units
}

// currentHostSettings reads the settings the panel can change from host-settings.env
// (and falls back to legacy systemd units when present).
func currentHostSettings(unitDir string) hostSettingsView {
	var v hostSettingsView
	if raw, err := os.ReadFile(filepath.Join(unitDir, "felis-db-backup.timer")); err == nil {
		for _, ln := range strings.Split(string(raw), "\n") {
			if cal, ok := strings.CutPrefix(strings.TrimSpace(ln), "OnCalendar="); ok {
				if hm, ok := strings.CutPrefix(cal, "*-*-* "); ok && len(hm) == len("03:30:00") && strings.HasSuffix(hm, ":00") {
					v.DBBackupTime = strings.TrimSuffix(hm, ":00")
				}
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(unitDir, "felis-db-backup.service")); err == nil {
		fields := strings.Fields(string(raw))
		for i, f := range fields {
			if f == "-keep" && i+1 < len(fields) {
				v.DBBackupKeep, _ = strconv.Atoi(fields[i+1])
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(unitDir, "felis-velocity.service")); err == nil {
		if m := unitXmx.FindStringSubmatch(string(raw)); m != nil {
			v.VelocityXmx = m[1]
		}
	}
	if vals, err := readEnvFile(hostSettingsFile); err == nil {
		if v.DBBackupTime == "" {
			v.DBBackupTime = parseBackupHM(vals["FELIS_DB_BACKUP_TIME"])
		}
		if v.DBBackupKeep == 0 {
			v.DBBackupKeep, _ = strconv.Atoi(strings.TrimSpace(vals["FELIS_DB_BACKUP_KEEP"]))
		}
		if v.VelocityXmx == "" {
			v.VelocityXmx = strings.TrimSpace(vals["FELIS_VELOCITY_XMX"])
		}
	}
	return v
}

func connectionOf(cfg *config.Config, defaultProxies []string) hostConnection {
	c := hostConnection{Mode: "local", PanelHost: cfg.Auth.PanelHostname, AdminHost: cfg.Auth.AdminHostname, TrustedProxies: []string{}}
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
