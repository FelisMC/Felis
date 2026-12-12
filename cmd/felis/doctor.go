package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/heartbeatsettings"
	"felis.lolicon.best/internal/mailsettings"
	"felis.lolicon.best/internal/watchdog"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// systemdUnitDir is where the installer writes its units.
const systemdUnitDir = "/etc/systemd/system"

// Preserve tool stdout on failure, including systemctl's inactive response with exit 3.
func hostCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).Output()
}

// Check installed long-running units only; full and nano hosts depend on different services.
var hostServices = []string{"k3s.service", "felis-node-control.service", "felis-velocity.service", "felis-nano.service"}

// It mails nothing, pings no heartbeat and leaves watchdog state alone, so it is safe to run at any time.
func cmdDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	unitDir := fs.String("systemd-dir", systemdUnitDir, "where the installer's systemd units are")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	cronJob := podWatchdogCronJob()
	if cronJob == nil && os.Geteuid() != 0 {
		fmt.Fprintln(stderr, "felis doctor: run as root (sudo felis doctor): the checks read root-only state under /etc/felis and /var/lib/felis")
		return 1
	}
	host, _ := os.Hostname()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return runDoctor(ctx, doctorEnv{unitDir: *unitDir, run: hostCommand, now: time.Now(), host: host, panel: panelSettings, cronJob: cronJob}, stdout)
}

// doctorEnv is what one doctor run reads the host through.
type doctorEnv struct {
	unitDir string
	run     func(ctx context.Context, name string, args ...string) ([]byte, error)
	now     time.Time
	host    string
	// panel reads the relay and the heartbeat the Owner saved in the panel, which win over
	// felis.toml's [smtp] and the heartbeat file; nil reads none.
	panel func(ctx context.Context, url string) (*mailsettings.Settings, *heartbeatsettings.Settings, error)
	// cronJob reads the watchdog CronJob when doctor runs in a pod; nil checks the host's systemd units instead.
	cronJob func(ctx context.Context) (*batchv1.CronJob, error)
}

const watchdogCronJobName = "felis-watchdog"

// podWatchdogCronJob reads the watchdog CronJob from this pod's namespace, or is nil outside a pod.
func podWatchdogCronJob() func(ctx context.Context) (*batchv1.CronJob, error) {
	if os.Getenv("KUBERNETES_SERVICE_HOST") == "" {
		return nil
	}
	return func(ctx context.Context) (*batchv1.CronJob, error) {
		cl, err := buildSystemServerClient()
		if err != nil {
			return nil, err
		}
		var cj batchv1.CronJob
		if err := cl.Get(ctx, client.ObjectKey{Namespace: podNamespace(), Name: watchdogCronJobName}, &cj); err != nil {
			return nil, err
		}
		return &cj, nil
	}
}

type doctorArea struct{ key, title string }

// doctorAreas are the report's headings in order, by the area findingArea
// puts a finding under.
var doctorAreas = []doctorArea{
	{key: "config", title: "configuration"},
	{key: "cluster", title: "Kubernetes cluster"},
	{key: "postgres", title: "PostgreSQL"},
	{key: "proxy", title: "game proxy"},
	{key: "db-backup", title: "database backups"},
	{key: "offsite", title: "off-site copy"},
	{key: "scan-db", title: "build scan database"},
	{key: "disk", title: "disk space"},
	{key: "memory", title: "memory"},
	{key: "k3s-certs", title: "k3s certificates"},
	{key: "host-address", title: "node address"},
	{key: "edge-fence", title: "edge origin fence"},
	{key: "clock", title: "clock"},
	{key: "systemd", title: "systemd units and timers"},
	{key: "alerts", title: "alerting"},
}

func runDoctor(ctx context.Context, env doctorEnv, stdout io.Writer) int {
	return printDoctor(stdout, collectDoctor(ctx, env))
}

// doctorReport is one doctor run: what it found, the areas it could not check and why,
// and the notes that are not problems.
type doctorReport struct {
	host     string
	at       time.Time
	source   string // how the checks were run, the report's second line
	findings []watchdog.Finding
	skip     map[string]string
	notes    []string
	omit     map[string]bool // areas left out of the report unless they hold a finding
}

// hostAreas check the machine felis runs on, which a Helm install does not have.
var hostAreas = map[string]bool{"host-address": true, "edge-fence": true, "systemd": true}

// byArea groups the findings by heading and drops the omitted areas that hold none.
func (r doctorReport) byArea() (map[string][]watchdog.Finding, []doctorArea) {
	byArea := map[string][]watchdog.Finding{}
	for _, f := range r.findings {
		a := findingArea(f.Key)
		byArea[a] = append(byArea[a], f)
	}
	areas := slices.DeleteFunc(slices.Clone(doctorAreas), func(a doctorArea) bool {
		return r.omit[a.key] && len(byArea[a.key]) == 0
	})
	return byArea, areas
}

// doctorView is the report as the panel shows it: every area in order, with its findings
// or why it was not checked.
type doctorView struct {
	Host     string           `json:"host"`
	At       time.Time        `json:"at"`
	Source   string           `json:"source"`
	Areas    []doctorAreaView `json:"areas"`
	Notes    []string         `json:"notes,omitempty"`
	Critical int              `json:"critical"`
	Warning  int              `json:"warning"`
}

type doctorAreaView struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	// State is ok, problem or skipped; Skipped says why an area was not checked.
	State    string             `json:"state"`
	Skipped  string             `json:"skipped,omitempty"`
	Findings []watchdog.Finding `json:"findings,omitempty"`
}

func (r doctorReport) view() doctorView {
	v := doctorView{Host: r.host, At: r.at.UTC(), Source: r.source, Notes: r.notes}
	byArea, areas := r.byArea()
	for _, a := range areas {
		area := doctorAreaView{Key: a.key, Title: a.title, State: "ok"}
		switch fs := byArea[a.key]; {
		case len(fs) > 0:
			area.State, area.Findings = "problem", fs
			for _, f := range fs {
				if f.Severity == watchdog.Critical {
					v.Critical++
				} else {
					v.Warning++
				}
			}
		case r.skip[a.key] != "":
			area.State, area.Skipped = "skipped", r.skip[a.key]
		}
		v.Areas = append(v.Areas, area)
	}
	return v
}

// printDoctor prints the report and returns the exit status: 1 when anything was found.
func printDoctor(stdout io.Writer, r doctorReport) int {
	fmt.Fprintf(stdout, "felis doctor on %s at %s\n", r.host, r.at.UTC().Format("2006-01-02 15:04 UTC"))
	fmt.Fprintln(stdout, r.source)
	fmt.Fprintln(stdout)
	return printDoctorReport(stdout, r)
}

func collectDoctor(ctx context.Context, env doctorEnv) doctorReport {
	var report watchdog.Report
	var notes []string
	out := doctorReport{host: env.host, at: env.now}
	skip := map[string]string{}
	var w watchdogFlags
	if env.cronJob != nil {
		w, out.source = cronJobWatchdogFlags(ctx, env, &report)
		out.omit = hostAreas
		release, err := w.readOffsiteStatusConfigMap()
		if err != nil {
			notes = append(notes, fmt.Sprintf("the off-site copy's record did not read: %v", err))
		}
		defer release()
	} else {
		var found bool
		var unit string
		var unitErr error
		w, found, unit, unitErr = resolveWatchdogUnitFlags(env.unitDir)
		out.source = doctorWatchdogSource(unit, w.cfgPath, found, unitErr, &report)
	}

	panelBeat := collectDoctorConfigChecks(ctx, env, w, &report, skip)
	if env.cronJob == nil {
		report.Findings = append(report.Findings, unitFindings(ctx, env)...)
	}
	collectDoctorHeartbeatAndQuiet(w, env.now, panelBeat, &report, &notes)

	out.findings, out.skip, out.notes = report.Findings, skip, notes
	return out
}

// cronJobWatchdogFlags reads the flags the watchdog CronJob runs with and reports a CronJob that is missing, suspended or failing.
func cronJobWatchdogFlags(ctx context.Context, env doctorEnv, report *watchdog.Report) (watchdogFlags, string) {
	var w watchdogFlags
	fs := flag.NewFlagSet("watchdog", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	w.register(fs)
	defaults := fmt.Sprintf("checks run with the watchdog's defaults (config %s)", w.cfgPath)
	cj, err := env.cronJob(ctx)
	if err != nil {
		ns := podNamespace()
		f := watchdog.Finding{Key: "watchdog/cronjob", Severity: watchdog.Critical,
			SummaryEN: fmt.Sprintf("cannot read the %s CronJob: %v", watchdogCronJobName, err),
			Hint:      fmt.Sprintf("kubectl -n %s get cronjob %s", ns, watchdogCronJobName),
		}
		if apierrors.IsNotFound(err) {
			f.SummaryEN = fmt.Sprintf("the %s CronJob is not installed: nothing checks this cluster or mails anyone when it breaks", watchdogCronJobName)
			f.Hint = helmUpgradeHint(ns) + " --set cronjobs.watchdog.enabled=true"
		}
		report.Findings = append(report.Findings, f)
		return w, defaults
	}
	var args []string
	for _, c := range cj.Spec.JobTemplate.Spec.Template.Spec.Containers {
		if i := slices.Index(c.Args, "watchdog"); i >= 0 {
			args = c.Args[i+1:]
			break
		}
	}
	if err := fs.Parse(args); err != nil {
		report.Findings = append(report.Findings, watchdog.Finding{Key: "watchdog/cronjob", Severity: watchdog.Critical,
			SummaryEN: fmt.Sprintf("cannot read the %s CronJob's settings: %v", watchdogCronJobName, err),
			Hint:      helmUpgradeHint(cj.Namespace) + ", which rewrites the CronJob",
		})
		return w, defaults
	}
	if f := watchdogCronJobFinding(cj, env.now); f != nil {
		report.Findings = append(report.Findings, *f)
	}
	return w, fmt.Sprintf("checks run as the %s CronJob runs them (config %s)", watchdogCronJobName, w.cfgPath)
}

// watchdogCronJobFinding reports a suspended watchdog CronJob, or one whose latest run did not succeed.
func watchdogCronJobFinding(cj *batchv1.CronJob, now time.Time) *watchdog.Finding {
	logs := fmt.Sprintf("kubectl -n %s get jobs -l app.kubernetes.io/component=watchdog, then kubectl -n %s logs job/<the newest>", cj.Namespace, cj.Namespace)
	if cj.Spec.Suspend != nil && *cj.Spec.Suspend {
		return &watchdog.Finding{Key: "watchdog/cronjob", Severity: watchdog.Critical,
			SummaryEN: fmt.Sprintf("the %s CronJob is suspended: nothing checks this cluster or mails anyone when it breaks", watchdogCronJobName),
			Hint:      fmt.Sprintf(`kubectl -n %s patch cronjob %s -p '{"spec":{"suspend":false}}'`, cj.Namespace, watchdogCronJobName),
		}
	}
	scheduled, succeeded := cj.Status.LastScheduleTime, cj.Status.LastSuccessfulTime
	switch {
	case scheduled == nil:
		if now.Sub(cj.CreationTimestamp.Time) > watchdogCronJobNeverRanAfter {
			return &watchdog.Finding{Key: "watchdog/cronjob", Severity: watchdog.Critical,
				SummaryEN: fmt.Sprintf("the %s CronJob has never run since it was created %s ago", watchdogCronJobName, now.Sub(cj.CreationTimestamp.Time).Round(time.Minute)),
				Hint:      fmt.Sprintf("kubectl -n %s describe cronjob %s", cj.Namespace, watchdogCronJobName),
			}
		}
	case (succeeded == nil || succeeded.Before(scheduled)) && now.Sub(scheduled.Time) > watchdogRunTimeout:
		return &watchdog.Finding{Key: "watchdog/cronjob", Severity: watchdog.Critical,
			SummaryEN: fmt.Sprintf("the %s run started at %s did not succeed: its checks and alerts are not running", watchdogCronJobName, scheduled.UTC().Format("2006-01-02 15:04 UTC")),
			Hint:      logs,
		}
	}
	return nil
}

const (
	// watchdogRunTimeout is how long a watchdog run may still be in progress.
	watchdogRunTimeout = 10 * time.Minute
	// watchdogCronJobNeverRanAfter leaves room for an hourly schedule's first run.
	watchdogCronJobNeverRanAfter = 2 * time.Hour
)

// helmUpgradeHint re-applies the installed chart with its current values.
func helmUpgradeHint(ns string) string {
	return fmt.Sprintf("helm upgrade felis oci://ghcr.io/felismc/charts/felis --version %s -n %s --reuse-values",
		strings.TrimPrefix(resolvedVersion(), "v"), ns)
}

func doctorWatchdogSource(unit, cfgPath string, found bool, unitErr error, report *watchdog.Report) string {
	switch {
	case unitErr != nil:
		report.Findings = append(report.Findings, watchdog.Finding{
			Key: "watchdog/unit", Severity: watchdog.Critical,
			SummaryEN: fmt.Sprintf("cannot read the watchdog's settings: %v", unitErr),
			Hint:      "rerun " + legacyInstaller + " to rewrite felis-watchdog.service",
		})
		return fmt.Sprintf("checks run with the watchdog's defaults (config %s)", cfgPath)
	case !found:
		report.Findings = append(report.Findings, watchdog.Finding{
			Key: "watchdog/unit", Severity: watchdog.Critical,
			SummaryEN: fmt.Sprintf("%s is not installed: nothing checks this host or mails anyone when it breaks", unit),
			Hint:      "rerun " + legacyInstaller + ", which installs felis-node-control.service",
		})
		return fmt.Sprintf("checks run with the watchdog's defaults (config %s)", cfgPath)
	default:
		return fmt.Sprintf("checks run as %s runs them (config %s)", unit, cfgPath)
	}
}

func collectDoctorConfigChecks(ctx context.Context, env doctorEnv, w watchdogFlags, report *watchdog.Report, skip map[string]string) bool {
	cfg, cfgErr := config.Load(w.cfgPath)
	if cfgErr != nil {
		report.Findings = append(report.Findings, watchdog.Finding{
			Key: "config", Severity: watchdog.Critical,
			SummaryEN: cfgErr.Error(),
			Hint:      legacyInstaller + " writes it; felis watchdog fails on every run until it loads",
		})
		// The host's units are read without it; whether alerts reach anyone
		// is not known without its relay.
		for _, a := range doctorAreas {
			if a.key != "config" && a.key != "systemd" {
				skip[a.key] = "the configuration did not load"
			}
		}
		return false
	}
	// What the database does not yield leaves felis.toml and the heartbeat file to judge
	// by; PostgreSQL's own finding says why it could not be read.
	panelRelay, panelBeat := false, false
	if env.panel != nil {
		relay, beat, _ := env.panel(ctx, cfg.Database.URL)
		panelRelay, panelBeat = relay != nil, beat != nil
	}
	cl, owners, ownersErr := watchdogProbes(ctx, w, cfg, env.now, report)
	report.Findings = append(report.Findings, alertReachFindings(cfg, panelRelay, owners, ownersErr)...)
	if w.proxyAddr == "" {
		skip["proxy"] = "no -proxy-addr"
	}
	if w.backupDir == "" && !w.backupRecord {
		skip["db-backup"] = "no -backup-dir"
	}
	if !cfg.Offsite.Enabled() {
		skip["offsite"] = "not configured"
	}
	customImages := effectiveCustomImages(ctx, cfg, readCustomImages)
	if !usesMirroredScanDB(cfg, customImages) {
		if cfg.Registry.URL != "" && !customImages {
			skip["scan-db"] = "custom images are disabled"
		} else {
			skip["scan-db"] = "builds do not scan against the registry's copy"
		}
	}
	if cl == nil {
		skip["k3s-certs"] = "the cluster is unreachable"
	}
	if w.nodeIP == "" {
		skip["host-address"] = "no -node-ip"
	}
	if cfg.Auth.DirectAccess() || len(cfg.Auth.TrustedProxies) > 0 {
		skip["edge-fence"] = "panel is not fronted by a local tunnel or reverse proxy"
	}
	return panelBeat
}

func collectDoctorHeartbeatAndQuiet(w watchdogFlags, now time.Time, panelBeat bool, report *watchdog.Report, notes *[]string) {
	switch url, err := readHeartbeatURL(w.heartbeatFile); {
	case panelBeat:
		// The panel's heartbeat wins: the file is not read by the watchdog then.
	case err != nil:
		report.Findings = append(report.Findings, watchdog.Finding{
			Key: "watchdog/heartbeat", Severity: watchdog.Warning,
			SummaryEN: fmt.Sprintf("the heartbeat URL is unusable, so no run pings it: %v", err),
			Hint:      "set one in the panel (Platform settings → Monitoring heartbeat), or rerun the installer with FELIS_WATCHDOG_HEARTBEAT_URL (https://docs.felismc.com/en/operations/monitoring#heartbeat)",
		})
	case url == "":
		*notes = append(*notes, "no heartbeat URL is set: a host that goes down entirely, or a watchdog that stops running, alerts no one. "+
			"Set one in the panel (Platform settings → Monitoring heartbeat), or rerun the installer with FELIS_WATCHDOG_HEARTBEAT_URL (https://docs.felismc.com/en/operations/monitoring#heartbeat)")
	}
	if until := watchdog.QuietUntil(w.quietPath); now.Before(until) {
		*notes = append(*notes, fmt.Sprintf("the watchdog mails nothing until %s (%s): the installer holds it while it restarts things on purpose, "+
			"and a marker an installer killed mid-run left behind holds it until then",
			until.UTC().Format("2006-01-02 15:04 UTC"), w.quietPath))
	}
}

func printDoctorReport(stdout io.Writer, r doctorReport) int {
	byArea, areas := r.byArea()
	var critical, warning int
	for _, a := range areas {
		fs := byArea[a.key]
		switch {
		case len(fs) > 0:
		case r.skip[a.key] != "":
			fmt.Fprintf(stdout, "-  %s: not checked, %s\n", a.title, r.skip[a.key])
			continue
		default:
			fmt.Fprintf(stdout, "✓  %s\n", a.title)
			continue
		}
		mark := "!"
		if slices.ContainsFunc(fs, func(f watchdog.Finding) bool { return f.Severity == watchdog.Critical }) {
			mark = "✗"
		}
		fmt.Fprintf(stdout, "%s  %s\n", mark, a.title)
		for _, f := range fs {
			if f.Severity == watchdog.Critical {
				critical++
			} else {
				warning++
			}
			fmt.Fprintf(stdout, "     %-8s %s: %s\n", f.Severity, f.Key, f.SummaryEN)
			if f.Hint != "" {
				fmt.Fprintf(stdout, "              → %s\n", f.Hint)
			}
		}
	}
	for _, n := range r.notes {
		fmt.Fprintf(stdout, "\nnote: %s\n", n)
	}
	fmt.Fprintln(stdout)
	if critical+warning == 0 {
		fmt.Fprintln(stdout, "no problems found")
		return 0
	}
	fmt.Fprintf(stdout, "%d problem(s): %d critical, %d warning(s)\n", critical+warning, critical, warning)
	return 1
}

// findingArea is the report heading a finding key goes under.
func findingArea(key string) string {
	head, _, _ := strings.Cut(key, "/")
	switch head {
	case "kube-api", "deployment", "system-server", "server-failed", "job-failed", "reaper-stale", "node":
		return "cluster"
	case "db-backup", "db-backup-servers":
		return "db-backup"
	case "unit", "timer":
		return "systemd"
	case "watchdog":
		return "alerts"
	}
	return head
}

// alertReachFindings is why the watchdog's alerts would reach no one, which
// its own runs only log: no relay (in the panel or in felis.toml), or no owner with a
// verified address.
func alertReachFindings(cfg *config.Config, panelRelay bool, owners []string, ownersErr error) []watchdog.Finding {
	var out []watchdog.Finding
	if cfg.SMTP.Host == "" && !panelRelay {
		out = append(out, watchdog.Finding{
			Key: "alerts/relay", Severity: watchdog.Warning,
			SummaryEN: "no mail relay is configured, in the panel or in [smtp]: the watchdog logs its alerts to the journal and mails no one",
			Hint:      "configure a relay in the Web panel (Platform settings → Mail delivery)",
		})
	}
	if ownersErr == nil && len(owners) == 0 {
		out = append(out, watchdog.Finding{
			Key: "alerts/recipients", Severity: watchdog.Warning,
			SummaryEN: "no owner account has a verified email: the watchdog's alerts reach no one",
			Hint:      "an owner verifies an address in the panel's account settings",
		})
	}
	return out
}

// unitFindings reports the installer's systemd units that failed, the
// long-running ones that are not running, and timers that no longer fire.
func unitFindings(ctx context.Context, env doctorEnv) []watchdog.Finding {
	var out []watchdog.Finding
	seen := map[string]bool{}
	failed, err := env.run(ctx, "systemctl", "list-units", "--all", "--plain", "--no-legend", "--no-pager", "--state=failed", "felis-*", "k3s.service")
	if err != nil && len(failed) == 0 {
		return []watchdog.Finding{{
			Key: "unit/systemctl", Severity: watchdog.Warning,
			SummaryEN: fmt.Sprintf("systemctl list-units failed, so no unit was checked: %v", err),
		}}
	}
	for _, line := range strings.Split(string(failed), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		name := fields[0]
		seen[name] = true
		out = append(out, watchdog.Finding{
			Key: "unit/" + name, Severity: watchdog.Critical,
			SummaryEN: name + " failed",
			Hint:      fmt.Sprintf("journalctl -u %s -n 100 --no-pager; once fixed, sudo systemctl reset-failed %s (a timer's job clears on its next good run)", name, name),
		})
	}
	for _, name := range hostServices {
		if seen[name] {
			continue
		}
		if _, err := os.Stat(filepath.Join(env.unitDir, name)); err != nil {
			continue
		}
		if state := unitActiveState(ctx, env, name); state != "active" {
			out = append(out, watchdog.Finding{
				Key: "unit/" + name, Severity: watchdog.Critical,
				SummaryEN: fmt.Sprintf("%s is %s", name, state),
				Hint:      fmt.Sprintf("sudo systemctl start %s; journalctl -u %s -n 100 --no-pager", name, name),
			})
		}
	}
	timers, _ := filepath.Glob(filepath.Join(env.unitDir, "felis-*.timer"))
	for _, path := range timers {
		name := filepath.Base(path)
		if state := unitActiveState(ctx, env, name); state != "active" {
			out = append(out, watchdog.Finding{
				Key: "timer/" + name, Severity: watchdog.Warning,
				SummaryEN: fmt.Sprintf("%s is %s: the job it starts no longer runs", name, state),
				Hint:      fmt.Sprintf("sudo systemctl enable --now %s", name),
			})
		}
	}
	return out
}

// unitActiveState is what `systemctl is-active` says of unit.
func unitActiveState(ctx context.Context, env doctorEnv, unit string) string {
	out, err := env.run(ctx, "systemctl", "is-active", unit)
	if state := strings.TrimSpace(string(out)); state != "" {
		return state
	}
	return fmt.Sprintf("in an unknown state (systemctl is-active: %v)", err)
}

// resolveWatchdogUnitFlags prefers felis-node-control.service (which runs the built-in watchdog loop)
// and falls back to a legacy felis-watchdog.service unit when present.
func resolveWatchdogUnitFlags(unitDir string) (w watchdogFlags, found bool, unitPath string, err error) {
	ncUnit := filepath.Join(unitDir, "felis-node-control.service")
	if w, ok, parseErr := nodeControlWatchdogFlags(ncUnit); ok || parseErr != nil {
		return w, ok, ncUnit, parseErr
	}
	legacyUnit := filepath.Join(unitDir, "felis-watchdog.service")
	w, found, err = watchdogUnitFlags(legacyUnit)
	return w, found, legacyUnit, err
}

func nodeControlWatchdogFlags(path string) (w watchdogFlags, found bool, err error) {
	fs := flag.NewFlagSet("watchdog", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	w.register(fs)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return w, false, nil
	}
	if err != nil {
		return w, false, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		cmd, ok := strings.CutPrefix(strings.TrimSpace(line), "ExecStart=")
		if !ok {
			continue
		}
		fields := execArgs(cmd)
		i := slices.Index(fields, "node-control")
		if i < 0 {
			continue
		}
		ncFS := flag.NewFlagSet("node-control", flag.ContinueOnError)
		ncFS.SetOutput(io.Discard)
		var unusedStr string
		var interval time.Duration
		ncFS.StringVar(&unusedStr, "socket", "", "")
		ncFS.StringVar(&unusedStr, "state", "", "")
		ncFS.StringVar(&unusedStr, "kubeconfig", "", "")
		ncFS.StringVar(&w.cfgPath, "config", w.cfgPath, "")
		ncFS.StringVar(&unusedStr, "namespace", "", "")
		ncFS.StringVar(&w.controlNS, "control-namespace", w.controlNS, "")
		ncFS.StringVar(&unusedStr, "backup-pvc", "", "")
		ncFS.StringVar(&w.backupDir, "db-backup-dir", w.backupDir, "")
		ncFS.StringVar(&unusedStr, "db-backup-metrics", "", "")
		ncFS.DurationVar(&interval, "watchdog-interval", defaultWatchdogInterval, "")
		ncFS.StringVar(&w.statePath, "watchdog-state", w.statePath, "")
		ncFS.StringVar(&w.quietPath, "watchdog-quiet-file", w.quietPath, "")
		ncFS.StringVar(&w.proxyAddr, "watchdog-proxy-addr", w.proxyAddr, "")
		ncFS.StringVar(&w.diskPaths, "watchdog-disk-paths", w.diskPaths, "")
		ncFS.StringVar(&w.nodeIP, "watchdog-node-ip", w.nodeIP, "")
		if parseErr := ncFS.Parse(fields[i+1:]); parseErr != nil {
			return w, true, fmt.Errorf("%s: %w", path, parseErr)
		}
		if interval <= 0 {
			return w, false, nil
		}
		return w, true, nil
	}
	return w, false, nil
}

// watchdogUnitFlags reads the flags felis-watchdog.service runs felis
// watchdog with. found is false when there is no such unit; w is then the
// watchdog's defaults.
func watchdogUnitFlags(path string) (w watchdogFlags, found bool, err error) {
	fs := flag.NewFlagSet("watchdog", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	w.register(fs)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return w, false, nil
	}
	if err != nil {
		return w, false, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		cmd, ok := strings.CutPrefix(strings.TrimSpace(line), "ExecStart=")
		if !ok {
			continue
		}
		fields := execArgs(cmd)
		i := slices.Index(fields, "watchdog")
		if i < 0 {
			continue
		}
		if err := fs.Parse(fields[i+1:]); err != nil {
			return w, true, fmt.Errorf("%s: %w", path, err)
		}
		return w, true, nil
	}
	return w, true, fmt.Errorf("%s runs no `felis watchdog`", path)
}

// execArgs splits an ExecStart= command line into its words. A word may be
// quoted with " or ', as systemd allows, which is how an empty value is
// written.
func execArgs(s string) []string {
	var out []string
	var cur strings.Builder
	inWord := false
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case r == ' ' || r == '\t':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out
}
