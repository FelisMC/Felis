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

	defaultDBBackupTime = "03:30"
	defaultDBBackupKeep = 14
	defaultUpdateTime   = "05:30"
	defaultHAEnvFile    = "/etc/felis/ha.env"
)

type schedulerConfig struct {
	binary          string
	kubeconfig      string
	configFile      string
	settingsFile    string
	haEnvFile       string
	dbBackupDir     string
	dbBackupMetrics string
	backupPVC       string
	offsiteEnvFile  string
	out             io.Writer
	now             func() time.Time
	run             func(ctx context.Context, name string, args []string) error
	isLeader        func(ctx context.Context, unreachableOK bool) bool
	tickInterval    time.Duration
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
		},
	}
	if s.cfg.run == nil {
		s.cfg.run = s.execFelis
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
	order := []string{jobDBBackup, jobOffsite, jobUpdateCheck}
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
	for _, key := range []string{jobDBBackup, jobOffsite, jobUpdateCheck} {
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
		if scheduled && !s.cfg.isLeader(ctx, false) {
			// Standby controller in HA mode skips cluster-wide periodic tasks.
		} else if args, ok := s.argsFor(name); ok {
			runErr = s.cfg.run(ctx, name, args)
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
	for _, key := range []string{jobDBBackup, jobOffsite, jobUpdateCheck} {
		st := s.jobs[key]
		if key == jobOffsite {
			st.enabled = offsiteOn
		} else {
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
	default:
		return nil, false
	}
}

func (s *hostScheduler) execFelis(ctx context.Context, name string, args []string) error {
	cmd := exec.CommandContext(ctx, s.cfg.binary, args...)
	cmd.Stdout = s.cfg.out
	cmd.Stderr = s.cfg.out
	cmd.Env = append(os.Environ(), "KUBECONFIG="+s.cfg.kubeconfig)
	return cmd.Run()
}

func (s *hostScheduler) checkHALeader(ctx context.Context, unreachableOK bool) bool {
	if _, err := os.Stat(s.cfg.haEnvFile); errors.Is(err, os.ErrNotExist) {
		return true
	}
	args := []string{"ha", "leader", "-q"}
	if unreachableOK {
		args = append(args, "-unreachable-ok")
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
