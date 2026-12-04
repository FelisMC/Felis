package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/dbbackup"
)

const (
	jobDBBackup    = "db-backup"
	jobOffsite     = "offsite"
	jobUpdateCheck = "update-check"
	jobWatchdog    = "watchdog"

	defaultDBBackupTime     = "03:30"
	defaultDBBackupKeep     = 14
	defaultUpdateTime       = "05:30"
	defaultWatchdogInterval = 2 * time.Minute
	defaultWatchdogState    = "/var/lib/felis/watchdog/state.json"
	defaultWatchdogQuiet    = "/run/felis/watchdog-quiet-until"
	defaultWatchdogDisks    = "/,/var/lib/rancher/k3s,/var/lib/felis"
	defaultHAEnvFile        = "/etc/felis/ha.env"
)

type schedulerConfig struct {
	binary            string
	kubeconfig        string
	configFile        string
	settingsFile      string
	haEnvFile         string
	dbBackupDir       string
	dbBackupMetrics   string
	backupPVC         string
	offsiteEnvFile    string
	controlNamespace  string
	watchdogInterval  time.Duration
	watchdogState     string
	watchdogQuietFile string
	watchdogProxyAddr string
	watchdogDiskPaths string
	watchdogNodeIP    string
	out               io.Writer
	now               func() time.Time
	run               func(ctx context.Context, name string, args []string) error
	runEnv            func(ctx context.Context, name string, args []string, extraEnv []string) error
	isLeader          func(ctx context.Context, unreachableOK bool) bool
	tickInterval      time.Duration
}

type scheduledJobState struct {
	name      string
	unitName  string
	enabled   bool
	running   bool
	lastRun   time.Time
	nextRun   time.Time
	lastError string
}

// hostScheduler runs host-state periodic maintenance inside felis-node-control,
// replacing per-task systemd timers without exposing host secrets or root mounts to k3s Pods.
type hostScheduler struct {
	cfg      schedulerConfig
	mu       sync.Mutex
	jobs     map[string]*scheduledJobState
	reloadCh chan struct{}
	ctx      context.Context
	wg       sync.WaitGroup
}

func newHostScheduler(cfg schedulerConfig) *hostScheduler {
	if cfg.settingsFile == "" {
		cfg.settingsFile = hostSettingsFile
	}
	if cfg.haEnvFile == "" {
		cfg.haEnvFile = defaultHAEnvFile
	}
	if cfg.dbBackupDir == "" {
		cfg.dbBackupDir = dbbackup.DefaultDir
	}
	if cfg.offsiteEnvFile == "" {
		cfg.offsiteEnvFile = defaultOffsiteEnvFile
	}
	if cfg.watchdogState == "" {
		cfg.watchdogState = defaultWatchdogState
	}
	if cfg.watchdogQuietFile == "" {
		cfg.watchdogQuietFile = defaultWatchdogQuiet
	}
	if cfg.watchdogDiskPaths == "" {
		cfg.watchdogDiskPaths = defaultWatchdogDisks
	}
	if cfg.out == nil {
		cfg.out = os.Stdout
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.tickInterval <= 0 {
		cfg.tickInterval = 15 * time.Second
	}
	s := &hostScheduler{
		cfg:      cfg,
		reloadCh: make(chan struct{}, 1),
		jobs: map[string]*scheduledJobState{
			jobDBBackup:    {name: jobDBBackup, unitName: "felis-db-backup.timer", enabled: true},
			jobOffsite:     {name: jobOffsite, unitName: "felis-offsite.timer"},
			jobUpdateCheck: {name: jobUpdateCheck, unitName: "felis-update-check.timer", enabled: true},
			jobWatchdog:    {name: jobWatchdog, unitName: "felis-watchdog.timer", enabled: cfg.watchdogInterval > 0},
		},
	}
	if s.cfg.run == nil {
		s.cfg.run = s.execFelis
	}
	if s.cfg.runEnv == nil {
		s.cfg.runEnv = s.execFelisWithEnv
	}
	if s.cfg.isLeader == nil {
		s.cfg.isLeader = s.checkHALeader
	}
	s.recomputeSchedulesLocked(s.cfg.now())
	return s
}

func (s *hostScheduler) Start(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	s.recomputeSchedulesLocked(s.cfg.now())
	s.mu.Unlock()

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(s.cfg.tickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.reloadCh:
				s.mu.Lock()
				s.recomputeSchedulesLocked(s.cfg.now())
				s.mu.Unlock()
			case <-ticker.C:
				s.tick(ctx)
			}
		}
	}()
}

func (s *hostScheduler) Wait() {
	s.wg.Wait()
}

func (s *hostScheduler) Reload() {
	select {
	case s.reloadCh <- struct{}{}:
	default:
	}
}

// Trigger launches a scheduled job immediately in the background if it is not already running.
func (s *hostScheduler) Trigger(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.jobs[name]
	if !ok || st.running {
		return false
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	s.launchLocked(ctx, name, false)
	return true
}

func (s *hostScheduler) Statuses() []hostUnit {
	s.mu.Lock()
	defer s.mu.Unlock()
	order := []string{jobDBBackup, jobOffsite, jobUpdateCheck, jobWatchdog}
	out := make([]hostUnit, 0, len(order))
	for _, key := range order {
		st := s.jobs[key]
		if st == nil || !st.enabled {
			continue
		}
		active := "active"
		if st.running {
			active = "activating"
		}
		u := hostUnit{Name: st.unitName, Active: active}
		if !st.nextRun.IsZero() {
			t := st.nextRun.UTC()
			u.Next = &t
		}
		if !st.lastRun.IsZero() {
			t := st.lastRun.UTC()
			u.Last = &t
		}
		out = append(out, u)
	}
	return out
}

func (s *hostScheduler) tick(ctx context.Context) {
	now := s.cfg.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recomputeSchedulesLocked(now)
	for _, key := range []string{jobDBBackup, jobOffsite, jobUpdateCheck, jobWatchdog} {
		st := s.jobs[key]
		if st == nil || !st.enabled || st.running || st.nextRun.IsZero() {
			continue
		}
		if !now.Before(st.nextRun) {
			st.nextRun = s.nextTimeForLocked(key, now.Add(time.Second))
			s.launchLocked(ctx, key, true)
		}
	}
}

func (s *hostScheduler) launchLocked(ctx context.Context, name string, scheduled bool) {
	st := s.jobs[name]
	st.running = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		started := s.cfg.now()
		var runErr error
		unreachableOK := name == jobWatchdog
		if scheduled && !s.cfg.isLeader(ctx, unreachableOK) {
			// Standby controller in HA mode skips cluster-wide periodic tasks.
		} else if args, ok := s.argsFor(name); ok {
			runErr = s.cfg.run(ctx, name, args)
			if runErr != nil && name == jobWatchdog {
				s.reportWatchdogFailure(ctx, runErr)
			}
		}
		s.mu.Lock()
		st.running = false
		st.lastRun = started
		if runErr != nil {
			st.lastError = runErr.Error()
			fmt.Fprintf(s.cfg.out, "node-control scheduler: %s failed: %v\n", name, runErr)
		} else {
			st.lastError = ""
		}
		s.mu.Unlock()
	}()
}

func (s *hostScheduler) recomputeSchedulesLocked(now time.Time) {
	offsiteOn := s.offsiteEnabled()
	for _, key := range []string{jobDBBackup, jobOffsite, jobUpdateCheck, jobWatchdog} {
		st := s.jobs[key]
		switch key {
		case jobOffsite:
			st.enabled = offsiteOn
		case jobWatchdog:
			st.enabled = s.cfg.watchdogInterval > 0
		default:
			st.enabled = true
		}
		if !st.enabled {
			st.nextRun = time.Time{}
			continue
		}
		next := s.nextTimeForLocked(key, now)
		if st.nextRun.IsZero() || next.Before(st.nextRun) {
			st.nextRun = next
		}
	}
}

func (s *hostScheduler) nextTimeForLocked(name string, now time.Time) time.Time {
	switch name {
	case jobDBBackup:
		hm, _ := s.dbBackupSchedule()
		return nextDailyTime(now, hm, defaultDBBackupTime)
	case jobOffsite:
		return now.Truncate(time.Hour).Add(time.Hour)
	case jobUpdateCheck:
		return nextDailyTime(now, defaultUpdateTime, defaultUpdateTime)
	case jobWatchdog:
		return now.Add(s.cfg.watchdogInterval)
	default:
		return time.Time{}
	}
}

func (s *hostScheduler) dbBackupSchedule() (hm string, keep int) {
	hm = defaultDBBackupTime
	keep = defaultDBBackupKeep
	vals, err := readEnvFile(s.cfg.settingsFile)
	if err != nil {
		return hm, keep
	}
	if v := parseBackupHM(vals["FELIS_DB_BACKUP_TIME"]); v != "" {
		hm = v
	}
	if k, err := strconv.Atoi(strings.TrimSpace(vals["FELIS_DB_BACKUP_KEEP"])); err == nil && k > 0 {
		keep = k
	}
	return hm, keep
}

func (s *hostScheduler) offsiteEnabled() bool {
	cfg, err := config.Load(s.cfg.configFile)
	if err != nil {
		return false
	}
	return cfg.Offsite.Enabled()
}

func (s *hostScheduler) argsFor(name string) ([]string, bool) {
	switch name {
	case jobDBBackup:
		_, keep := s.dbBackupSchedule()
		args := []string{
			"db", "backup",
			"-config", s.cfg.configFile,
			"-dir", s.cfg.dbBackupDir,
			"-label", dbbackup.LabelDaily,
			"-keep", strconv.Itoa(keep),
		}
		if s.cfg.dbBackupMetrics != "" {
			args = append(args, "-metrics-file", s.cfg.dbBackupMetrics)
		}
		return args, true
	case jobOffsite:
		if !s.offsiteEnabled() {
			return nil, false
		}
		args := []string{
			"offsite", "sync",
			"-config", s.cfg.configFile,
			"-env-file", s.cfg.offsiteEnvFile,
			"-db-dir", s.cfg.dbBackupDir,
			"-backup-pvc", s.cfg.backupPVC,
		}
		return args, true
	case jobUpdateCheck:
		return []string{"update", "--record", "-config", s.cfg.configFile}, true
	case jobWatchdog:
		args := []string{
			"watchdog",
			"-config", s.cfg.configFile,
			"-state", s.cfg.watchdogState,
			"-quiet-file", s.cfg.watchdogQuietFile,
			"-backup-dir", s.cfg.dbBackupDir,
			"-disk-paths", s.cfg.watchdogDiskPaths,
		}
		if s.cfg.watchdogProxyAddr != "" {
			args = append(args, "-proxy-addr", s.cfg.watchdogProxyAddr)
		}
		if s.cfg.watchdogNodeIP != "" {
			args = append(args, "-node-ip", s.cfg.watchdogNodeIP)
		}
		if s.cfg.controlNamespace != "" {
			args = append(args, "-control-namespace", s.cfg.controlNamespace)
		}
		return args, true
	default:
		return nil, false
	}
}

func (s *hostScheduler) execFelis(ctx context.Context, name string, args []string) error {
	return s.execFelisWithEnv(ctx, name, args, nil)
}

func (s *hostScheduler) execFelisWithEnv(ctx context.Context, name string, args []string, extraEnv []string) error {
	cmd := exec.CommandContext(ctx, s.cfg.binary, args...)
	cmd.Stdout = s.cfg.out
	cmd.Stderr = s.cfg.out
	cmd.Env = append(append(os.Environ(), "KUBECONFIG="+s.cfg.kubeconfig), extraEnv...)
	return cmd.Run()
}

func (s *hostScheduler) reportWatchdogFailure(ctx context.Context, runErr error) {
	exitStatus := "1"
	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		exitStatus = strconv.Itoa(ee.ExitCode())
	}
	args := []string{
		"watchdog", "-unit-failed",
		"-config", s.cfg.configFile,
		"-state", s.cfg.watchdogState,
		"-quiet-file", s.cfg.watchdogQuietFile,
	}
	if err := s.cfg.runEnv(ctx, jobWatchdog+"-failed", args, []string{
		"MONITOR_SERVICE_RESULT=exit-code",
		"MONITOR_EXIT_STATUS=" + exitStatus,
	}); err != nil && s.cfg.out != nil {
		fmt.Fprintf(s.cfg.out, "report watchdog failure: %v\n", err)
	}
}

func (s *hostScheduler) checkHALeader(ctx context.Context, unreachableOK bool) bool {
	if _, err := os.Stat(s.cfg.haEnvFile); errors.Is(err, os.ErrNotExist) {
		return true
	}
	args := []string{"ha", "leader", "-q"}
	if unreachableOK {
		args = append(args, "-or-unreachable")
	}
	cmd := exec.CommandContext(ctx, s.cfg.binary, args...)
	cmd.Env = append(os.Environ(), "KUBECONFIG="+s.cfg.kubeconfig)
	return cmd.Run() == nil
}

// parseBackupHM extracts HH:MM from either "*-*-* HH:MM:00" or "HH:MM".
func parseBackupHM(raw string) string {
	raw = strings.TrimSpace(raw)
	if hm, ok := strings.CutPrefix(raw, "*-*-* "); ok {
		raw = strings.TrimSuffix(hm, ":00")
	}
	h, m, ok := strings.Cut(raw, ":")
	if !ok || len(h) != 2 || len(m) != 2 {
		return ""
	}
	hi, herr := strconv.Atoi(h)
	mi, merr := strconv.Atoi(m)
	if herr != nil || merr != nil || hi < 0 || hi > 23 || mi < 0 || mi > 59 {
		return ""
	}
	return fmt.Sprintf("%02d:%02d", hi, mi)
}

func nextDailyTime(now time.Time, hm, fallback string) time.Time {
	parsed := parseBackupHM(hm)
	if parsed == "" {
		parsed = fallback
	}
	hStr, mStr, _ := strings.Cut(parsed, ":")
	h, _ := strconv.Atoi(hStr)
	m, _ := strconv.Atoi(mStr)
	candidate := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if !candidate.After(now) {
		candidate = candidate.AddDate(0, 0, 1)
	}
	return candidate
}
