package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/archivepolicy"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/heartbeatsettings"
	"felis.lolicon.best/internal/mail"
	"felis.lolicon.best/internal/mailsettings"
	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/store"
	"felis.lolicon.best/internal/watchdog"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// cmdWatchdog is one run of the felis-watchdog CronJob.
func cmdWatchdog(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("watchdog", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var w watchdogFlags
	w.register(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	release, err := w.readOffsiteStatusConfigMap()
	if err != nil {
		fmt.Fprintf(stderr, "felis watchdog: %v\n", err)
	}
	defer release()
	now := time.Now()
	hbClient := &http.Client{Timeout: heartbeatTimeout}
	cfg, err := config.Load(w.cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis watchdog: %v\n", err)
		return 1
	}
	if w.stateSecret != "" {
		if err := pullWatchdogState(w.stateSecret, w.statePath); err != nil {
			fmt.Fprintf(stderr, "felis watchdog: %v\n", err)
			return 1
		}
	}
	loadPath := watchdog.NewestState(w.statePath, w.fallbackState)
	state, aside, err := watchdog.RecoverState(loadPath, now)
	if err != nil {
		fmt.Fprintf(stderr, "felis watchdog: %v\n", err)
		return 1
	}
	ctx, cancel := signalTimeout(90 * time.Second)
	defer cancel()

	var report watchdog.Report
	if report.Ignored, err = watchdog.LoadIgnored(w.ignorePath); err != nil {
		fmt.Fprintf(stderr, "felis watchdog: %v; mailing every alert\n", err)
	}
	if aside != "" {
		fmt.Fprintf(stderr, "felis watchdog: %s was unreadable; moved it to %s and started over\n", loadPath, aside)
		report.Findings = append(report.Findings, watchdog.StateSetAside(aside))
	}
	cl, owners, ownersErr := watchdogProbes(ctx, w, cfg, now, &report)
	panel, panelBeat, panelErr := panelSettings(ctx, cfg.Database.URL)
	m := relayFor(state, panel, panelErr, cfg.SMTP, watchdogSender, func() {
		refreshSMTPPassword(ctx, cl, w.controlNS, state, stderr)
	})
	if ownersErr == nil {
		state.Recipients = owners
	}

	if len(report.Findings) == 0 {
		fmt.Fprintln(stdout, "felis watchdog: every check passed")
	}
	for _, f := range report.Findings {
		fmt.Fprintf(stdout, "felis watchdog: [%s] %s: %s\n", f.Severity, f.Key, f.SummaryEN)
	}

	plan := state.Observe(report, now)
	host := os.Getenv("FELIS_NODE_NAME")
	if host == "" {
		host, _ = os.Hostname()
	}
	subject, body := plan.Message(host, now)
	copies := w.offsiteRecord(cfg.Offsite.Enabled(), state)
	beat := heartbeat{
		standby: standsBy(copies),
		quiet:   now.Before(watchdog.QuietUntil(w.quietPath)),
	}
	beat.url = heartbeatFor(state, panelBeat, panelErr)
	if w.dryRun {
		if plan.Empty() {
			fmt.Fprintln(stdout, "felis watchdog: nothing is due to be mailed")
		} else {
			fmt.Fprintf(stdout, "felis watchdog: due to be mailed to %s:\nSubject: %s\n\n%s", strings.Join(state.Recipients, ", "), subject, strings.ReplaceAll(body, "\r\n", "\n"))
		}
		if beat.url != "" {
			fmt.Fprintf(stdout, "felis watchdog: a run pings the heartbeat at %s\n", redactURL(beat.url))
		}
		return 0
	}

	unheard, mailFailed := m.deliver(ctx, state, report, plan, subject, body, mailHold(w.quietPath, copies, now), now, stdout, stderr)
	saveErr := watchdog.SaveStateOr(w.statePath, w.fallbackState, state)
	if saveErr == nil && w.stateSecret != "" {
		saveErr = pushWatchdogState(w.stateSecret, w.statePath)
	}
	if saveErr != nil {
		fmt.Fprintf(stderr, "felis watchdog: save state: %v\n", saveErr)
	}
	if w.alertsConfigMap != "" && cl != nil {
		usage := watchdog.MeasureHost(splitList(w.diskPaths), "/proc/meminfo", now)
		if err := publishWatchdogRun(ctx, cl, w.controlNS, w.alertsConfigMap, state.Settled(now), usage); err != nil {
			fmt.Fprintf(stderr, "felis watchdog: leave the alerts and host figures for the panel: %v\n", err)
		}
	}
	beat.report = failureReport(unheard, mailFailed, saveErr, state.Open(now), report)
	beat.fail = beat.report != ""
	beat.send(hbClient, stdout, stderr)
	if mailFailed || saveErr != nil {
		return 1
	}
	return 0
}

const defaultIgnoreFile = "/var/lib/felis/watchdog/ignored.json"

// watchdogFlags are felis watchdog's flags, which felis doctor reads back from the felis-watchdog CronJob.
type watchdogFlags struct {
	cfgPath, statePath, fallbackState, quietPath, ignorePath string
	diskPaths, controlNS                                     string
	offsiteStatus, toolsStatus, alertsConfigMap              string
	offsiteStatusCM, stateSecret                             string
	dryRun, backupRecord                                     bool
	// offsiteUnread is set when the ConfigMap with the off-site record could not be read.
	offsiteUnread bool
}

func (w *watchdogFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&w.cfgPath, "config", "/etc/felis/felis.toml", "path to felis.toml")
	fs.StringVar(&w.statePath, "state", "/var/lib/felis/watchdog/state.json", "state kept between runs (it caches the relay password)")
	fs.StringVar(&w.stateSecret, "state-secret", "", "Secret in this pod's namespace that keeps the state between runs, with -state as its working copy (\"\" keeps the file alone)")
	fs.StringVar(&w.fallbackState, "fallback-state", watchdog.FallbackStatePath, "where a run keeps its state while -state cannot be written, so what it mailed is not mailed again (\"\" keeps none)")
	fs.StringVar(&w.quietPath, "quiet-file", "/run/felis/watchdog-quiet-until", "Unix time before which nothing is mailed; the panel's quiet window writes it")
	fs.StringVar(&w.ignorePath, "ignore-file", defaultIgnoreFile, "JSON list of alert keys the owner ignores: still checked, never mailed")
	fs.BoolVar(&w.backupRecord, "db-backup-record", false, "check the database backups' freshness from the record each backup leaves in the database")
	fs.StringVar(&w.diskPaths, "disk-paths", defaultDiskPaths(), "comma-separated paths whose filesystems must keep free space; path=name reports the one holding path as name")
	fs.StringVar(&w.controlNS, "control-namespace", platform.ControlNamespace(), "namespace of the control plane")
	fs.StringVar(&w.offsiteStatus, "offsite-status", offsite.DefaultStatusFile, "the record `felis offsite sync` leaves, checked when [offsite] is configured")
	fs.StringVar(&w.offsiteStatusCM, "offsite-status-configmap", "", `ConfigMap in this pod's namespace holding that record, in place of -offsite-status ("" reads the file)`)
	fs.StringVar(&w.toolsStatus, "build-tools-status", defaultBuildToolsStatus, "the record `felis mirror-build-tools` leaves, checked when builds scan against the registry's DB copy (empty reads the felis-build-tools CronJob instead)")
	fs.BoolVar(&w.dryRun, "dry-run", false, "print every finding and the mail that is due; send nothing and keep the state as it was")
	fs.StringVar(&w.alertsConfigMap, "alerts-configmap", "", `ConfigMap in -control-namespace where each run leaves its open alerts for the panel ("" leaves none)`)
}

// defaultDiskPaths names the host's paths; in a pod /tmp lies on the disk with /var/lib/kubelet, and the container's root on the disk that holds k3s.
func defaultDiskPaths() string {
	if inClusterPod() {
		return "/tmp=/,/=/var/lib/rancher/k3s"
	}
	return "/,/var/lib/rancher/k3s,/var/lib/felis"
}

// readOffsiteStatusConfigMap points -offsite-status at a scratch copy of the record -offsite-status-configmap holds; release drops the copy.
func (w *watchdogFlags) readOffsiteStatusConfigMap() (release func(), err error) {
	if w.offsiteStatusCM == "" {
		return func() {}, nil
	}
	path, finish, err := offsiteStatusPath(w.offsiteStatus, w.offsiteStatusCM)
	if err != nil {
		w.offsiteUnread = true
		return func() {}, err
	}
	w.offsiteStatus = path
	return func() { finish(false) }, nil
}

// offsiteRecord is the off-site copy's record: the last readable one while it does not read, nil before the first pass or with the copy off.
func (w watchdogFlags) offsiteRecord(enabled bool, state *watchdog.State) *offsite.Status {
	if !enabled {
		state.Offsite = nil
		return nil
	}
	if w.offsiteUnread {
		return state.Offsite
	}
	if st, err := offsite.ReadStatus(w.offsiteStatus); err == nil {
		state.Offsite = st
	}
	return state.Offsite
}

// A nil cluster client marks Kubernetes checks unknown; ownersErr records unavailable database recipients.
func watchdogProbes(ctx context.Context, w watchdogFlags, cfg *config.Config, now time.Time, report *watchdog.Report) (cl client.Client, owners []string, ownersErr error) {
	add := func(f *watchdog.Finding) {
		if f != nil {
			report.Findings = append(report.Findings, *f)
		}
	}

	// The cluster: one unreachable API server stands in for every check behind it.
	minecraftNS := cfg.K8s.Namespace
	if minecraftNS == "" {
		minecraftNS = platform.DefaultMinecraftNamespace
	}
	cl, err := buildSystemServerClient()
	var found []watchdog.Finding
	var unknown []string
	if err == nil {
		found, unknown, err = watchdog.Cluster{Client: cl, ControlNamespace: w.controlNS, MinecraftNamespace: minecraftNS}.Check(ctx, now)
	}
	if err != nil {
		cl = nil
		f := watchdog.KubeAPIDown(err)
		add(&f)
		report.Unknown = append(report.Unknown, watchdog.ClusterPrefixes...)
	} else {
		report.Findings = append(report.Findings, found...)
		report.Unknown = append(report.Unknown, unknown...)
	}

	if owners, ownersErr = ownerEmails(ctx, cfg.Database.URL); ownersErr != nil {
		f := watchdog.PostgresDown(ownersErr)
		add(&f)
		report.Unknown = append(report.Unknown, watchdog.DatabaseKeys...)
	} else {
		databaseProbes(ctx, w, cfg, cl, now, report)
		scanDBProbe(ctx, w, cfg, cl, now, report)
	}
	switch {
	case !cfg.Offsite.Enabled():
	case w.offsiteUnread:
		report.Unknown = append(report.Unknown, "offsite")
	default:
		add(watchdog.OffsiteFinding(w.offsiteStatus, now))
	}
	report.Findings = append(report.Findings, watchdog.DiskFindings(splitList(w.diskPaths))...)
	add(watchdog.MemoryFinding("/proc/meminfo"))
	add(watchdog.ClockFinding(watchdog.ClockStatus()))
	return cl, owners, ownersErr
}

// databaseProbes checks what the database records of the backups; a record that does not read is unknown.
func databaseProbes(ctx context.Context, w watchdogFlags, cfg *config.Config, cl client.Client, now time.Time, report *watchdog.Report) {
	installed := watchdog.Cluster{Client: cl, ControlNamespace: w.controlNS}.InstalledAt(ctx)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	drv, err := store.Open(ctx, cfg.Database.URL)
	if err != nil {
		report.Unknown = append(report.Unknown, "db-backup", "backup-corrupt", "backup-store-full")
		return
	}
	defer drv.Close()
	record := func(key string, f *watchdog.Finding, err error) {
		switch {
		case err != nil:
			report.Unknown = append(report.Unknown, key)
		case f != nil:
			report.Findings = append(report.Findings, *f)
		}
	}
	if w.backupRecord {
		st, err := watchdog.RecordedBackup(ctx, drv.DB())
		record("db-backup", watchdog.RecordedBackupFinding(st, installed, now), err)
	}
	damaged, err := watchdog.CorruptBackupServers(ctx, drv.DB())
	record("backup-corrupt", watchdog.CorruptBackupsFinding(damaged), err)
	stored, limit, err := backupStoreUse(ctx, drv.DB(), cfg)
	record("backup-store-full", watchdog.BackupStoreFinding(stored, limit), err)
}

// backupStoreUse returns the size of the kept world backups and the cap in force, 0 for none.
func backupStoreUse(ctx context.Context, db *sql.DB, cfg *config.Config) (stored, limit int64, err error) {
	rcfg, err := reaperConfig(cfg)
	if err != nil {
		return 0, 0, err
	}
	if err := archivepolicy.ApplyFrom(ctx, db, &rcfg); err != nil {
		return 0, 0, err
	}
	stored, err = watchdog.StoredBackupBytes(ctx, db)
	return stored, rcfg.MaxLocalBytes, err
}

// scanDBProbe leaves scan-db unknown while the database or the cluster cannot tell whether the tools are due and when they were refreshed.
func scanDBProbe(ctx context.Context, w watchdogFlags, cfg *config.Config, cl client.Client, now time.Time, report *watchdog.Report) {
	customImages, err := effectiveCustomImages(ctx, cfg, 0)
	if err != nil {
		report.Findings = append(report.Findings, watchdog.PostgresDown(err))
		report.Unknown = append(report.Unknown, "scan-db")
		return
	}
	if !usesMirroredScanDB(cfg, customImages) {
		return
	}
	var f *watchdog.Finding
	switch {
	case w.toolsStatus != "":
		f = watchdog.ScanDBFinding(w.toolsStatus, now)
	case cl != nil:
		f = watchdog.Cluster{Client: cl, ControlNamespace: w.controlNS}.BuildToolsFinding(ctx, now)
	default:
		report.Unknown = append(report.Unknown, "scan-db")
	}
	if f != nil {
		report.Findings = append(report.Findings, *f)
	}
}

// Heartbeat failure includes undelivered alerts or unsaved state that would repeat notifications.
func failureReport(unheard string, mailFailed bool, saveErr error, open bool, r watchdog.Report) string {
	var why []string
	if unheard != "" && (mailFailed || open) {
		why = append(why, "the alerts reach no one: "+unheard)
	}
	if saveErr != nil {
		why = append(why, "the watchdog state did not save: "+saveErr.Error())
	}
	if len(why) == 0 {
		return ""
	}
	return strings.Join(why, "\n") + "\n\n" + findingLines(r)
}

// findingLines is the report as the journal shows it.
func findingLines(r watchdog.Report) string {
	var b strings.Builder
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "[%s] %s: %s\n", f.Severity, f.Key, f.SummaryEN)
	}
	return b.String()
}

// mailer is how a run reaches the owners.
type mailer struct {
	relay    *watchdog.Relay // nil: no [smtp] relay
	password string
	send     func(*mail.SMTP) alertSender
}

// deliver commits only what was mailed; the rest stays pending, except what ended while nobody could be mailed.
func (m mailer) deliver(
	ctx context.Context, state *watchdog.State, report watchdog.Report, plan watchdog.Plan,
	subject, body, hold string, now time.Time, stdout, stderr io.Writer,
) (unheard string, mailFailed bool) {
	switch {
	case m.relay == nil:
		unheard = "no [smtp] relay is configured"
	case len(state.Recipients) == 0:
		unheard = "no owner account has a verified email"
	}
	switch {
	case plan.Empty():
	case hold != "":
		fmt.Fprintf(stdout, "felis watchdog: %s; holding this mail: %s\n", hold, subject)
	case unheard != "":
		fmt.Fprintf(stdout, "felis watchdog: %s, so this is not mailed: %s\n", unheard, subject)
		forgetEnded(state, report, plan)
	default:
		relay := &mail.SMTP{Host: m.relay.Host, Port: m.relay.Port, From: m.relay.From, Username: m.relay.Username, Password: m.password, RequireTLS: m.relay.RequireTLS}
		if err := sendAlert(ctx, m.send(relay), state.Recipients, subject, body); err != nil {
			fmt.Fprintf(stderr, "felis watchdog: mail %q: %v\n", subject, err)
			return "the alert mail failed: " + err.Error(), true
		}
		fmt.Fprintf(stdout, "felis watchdog: mailed %s: %s\n", strings.Join(state.Recipients, ", "), subject)
		state.Commit(plan, now)
	}
	return unheard, false
}

// forgetEnded drops resolved alerts and unmailed events that are no longer found.
func forgetEnded(state *watchdog.State, report watchdog.Report, plan watchdog.Plan) {
	for _, a := range plan.Resolved {
		delete(state.Alerts, a.Key)
	}
	for _, a := range plan.Firing {
		if !slices.ContainsFunc(report.Findings, func(f watchdog.Finding) bool { return f.Key == a.Key }) {
			delete(state.Alerts, a.Key)
		}
	}
}

// configMailer reaches the owners through the relay felis.toml configures.
func configMailer(c config.SMTPConfig, cachedPassword string, send func(*mail.SMTP) alertSender) mailer {
	return mailer{relay: cachedRelay(c), password: smtpPassword(c, cachedPassword), send: send}
}

// cachedRelay is what State.Relay keeps of c, nil when no relay is configured.
func cachedRelay(c config.SMTPConfig) *watchdog.Relay {
	if c.Host == "" {
		return nil
	}
	return &watchdog.Relay{Host: c.Host, Port: c.Port, From: c.From, Username: c.Username, RequireTLS: c.TLSRequired()}
}

// smtpPassword prefers the variable [smtp] password_ref names over the password cached in the state.
func smtpPassword(c config.SMTPConfig, cached string) string {
	if ref := c.PasswordRef; ref != "" && os.Getenv(ref) != "" {
		return os.Getenv(ref)
	}
	return cached
}

// mailHold holds mail during the owner's quiet window or while standing by for another bucket writer.
func mailHold(quietPath string, copies *offsite.Status, now time.Time) string {
	if until := watchdog.QuietUntil(quietPath); now.Before(until) {
		return fmt.Sprintf("quiet until %s", until.UTC().Format(time.RFC3339))
	}
	if w := copies.StandsBy(now); w != nil {
		return fmt.Sprintf("this host stands by for %s, which wrote the off-site bucket at %s and mails its owners itself", w, w.At.UTC().Format(time.RFC3339))
	}
	return ""
}

// Recognize default and explicit registry mirror repositories when custom image builds are enabled.
func usesMirroredScanDB(cfg *config.Config, customImages bool) bool {
	if !customImages || cfg.Registry.URL == "" {
		return false
	}
	repo := cfg.Registry.TrivyDBRepository
	return repo == "" || strings.HasPrefix(repo, cfg.Registry.URL+"/mirror/")
}

// refreshSMTPPassword caches the felis-smtp Secret's password; an explicit password_ref environment value wins when sending.
func refreshSMTPPassword(ctx context.Context, cl client.Client, ns string, state *watchdog.State, stderr io.Writer) {
	if cl == nil {
		return
	}
	password, err := smtpSecretPassword(ctx, cl, ns)
	if err != nil {
		fmt.Fprintf(stderr, "felis watchdog: read the relay password (keeping the cached one): %v\n", err)
		return
	}
	state.SMTPPassword = password
}

// smtpSecretPassword reads a missing felis-smtp Secret as "", a relay without AUTH.
func smtpSecretPassword(ctx context.Context, cl client.Client, ns string) (string, error) {
	var sec corev1.Secret
	err := cl.Get(ctx, client.ObjectKey{Namespace: ns, Name: platform.SMTPSecretName}, &sec)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(sec.Data[platform.SMTPSecretPasswordKey]), nil
}

// ownerEmails is the run's first database access, so it waits for the network policy to admit the new pod.
func ownerEmails(ctx context.Context, url string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	drv, err := store.OpenRetrying(ctx, url, 10*time.Second, podDBInterval, nil)
	if err != nil {
		return nil, err
	}
	defer drv.Close()
	return watchdog.OwnerEmails(ctx, drv.DB())
}

// alertSender mails one alert; smtpSender is the real one.
type alertSender func(ctx context.Context, to, subject, body string) error

func smtpSender(relay *mail.SMTP) alertSender { return relay.SendNotice }

// watchdogSender is what a run mails through; tests stand a recorder in.
var watchdogSender = smtpSender

// sendAlert fails only when no recipient got the mail.
func sendAlert(ctx context.Context, send alertSender, recipients []string, subject, body string) error {
	var errs []error
	for _, to := range recipients {
		if err := send(ctx, to, subject, body); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", to, err))
		}
	}
	if len(errs) == len(recipients) {
		return errors.Join(errs...)
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// panelSettings returns nil for a relay or heartbeat the Owner has not saved.
func panelSettings(ctx context.Context, url string) (*mailsettings.Settings, *heartbeatsettings.Settings, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	drv, err := store.Open(ctx, url)
	if err != nil {
		return nil, nil, err
	}
	defer drv.Close()
	relay, err := mailsettings.Read(ctx, drv.DB())
	if err != nil {
		return nil, nil, err
	}
	beat, err := heartbeatsettings.Read(ctx, drv.DB())
	return relay, beat, err
}

// Cache the selected relay across database outages; panel settings override TOML.
func relayFor(state *watchdog.State, panel *mailsettings.Settings, panelErr error, c config.SMTPConfig, send func(*mail.SMTP) alertSender, refreshPassword func()) mailer {
	switch {
	case panel != nil:
		state.Relay = &watchdog.Relay{Host: panel.Host, Port: panel.Port, From: panel.From, Username: panel.Username, RequireTLS: panel.RequireTLS}
		state.SMTPPassword = panel.Password
		state.RelayFromPanel = true
		return mailer{relay: state.Relay, password: state.SMTPPassword, send: send}
	case panelErr != nil && state.RelayFromPanel:
		return mailer{relay: state.Relay, password: state.SMTPPassword, send: send}
	}
	if c.Host != "" {
		refreshPassword()
	}
	state.Relay = cachedRelay(c)
	state.RelayFromPanel = false
	return configMailer(c, state.SMTPPassword, send)
}
