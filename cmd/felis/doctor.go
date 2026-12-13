package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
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

// It mails nothing, pings no heartbeat and leaves watchdog state alone, so it is safe to run at any time.
func cmdDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	host, _ := os.Hostname()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return runDoctor(ctx, doctorEnv{now: time.Now(), host: host, panel: panelSettings, cronJob: podWatchdogCronJob}, stdout)
}

// doctorEnv is what one doctor run reads.
type doctorEnv struct {
	now  time.Time
	host string
	// panel reads the relay and the heartbeat the Owner saved in the panel, which win over
	// felis.toml's [smtp]; nil reads none.
	panel func(ctx context.Context, url string) (*mailsettings.Settings, *heartbeatsettings.Settings, error)
	// cronJob reads the watchdog CronJob, whose flags the checks run with.
	cronJob func(ctx context.Context) (*batchv1.CronJob, error)
}

const watchdogCronJobName = "felis-watchdog"

// podWatchdogCronJob reads the watchdog CronJob from this pod's namespace.
func podWatchdogCronJob(ctx context.Context) (*batchv1.CronJob, error) {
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

type doctorArea struct{ key, title string }

// doctorAreas are the report's headings in order, by the area findingArea
// puts a finding under.
var doctorAreas = []doctorArea{
	{key: "config", title: "configuration"},
	{key: "cluster", title: "Kubernetes cluster"},
	{key: "postgres", title: "PostgreSQL"},
	{key: "db-backup", title: "database backups"},
	{key: "offsite", title: "off-site copy"},
	{key: "scan-db", title: "build scan database"},
	{key: "disk", title: "disk space"},
	{key: "memory", title: "memory"},
	{key: "k3s-certs", title: "k3s certificates"},
	{key: "clock", title: "clock"},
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
}

// byArea groups the findings by heading.
func (r doctorReport) byArea() map[string][]watchdog.Finding {
	byArea := map[string][]watchdog.Finding{}
	for _, f := range r.findings {
		a := findingArea(f.Key)
		byArea[a] = append(byArea[a], f)
	}
	return byArea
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
	byArea := r.byArea()
	for _, a := range doctorAreas {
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
	skip := map[string]string{}
	w, source := cronJobWatchdogFlags(ctx, env, &report)
	release, err := w.readOffsiteStatusConfigMap()
	if err != nil {
		notes = append(notes, fmt.Sprintf("the off-site copy's record did not read: %v", err))
	}
	defer release()

	panelBeat := collectDoctorConfigChecks(ctx, env, w, &report, skip)
	collectDoctorHeartbeatAndQuiet(w, env.now, panelBeat, &report, &notes)
	return doctorReport{host: env.host, at: env.now, source: source, findings: report.Findings, skip: skip, notes: notes}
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

func collectDoctorConfigChecks(ctx context.Context, env doctorEnv, w watchdogFlags, report *watchdog.Report, skip map[string]string) bool {
	cfg, cfgErr := config.Load(w.cfgPath)
	if cfgErr != nil {
		report.Findings = append(report.Findings, watchdog.Finding{
			Key: "config", Severity: watchdog.Critical,
			SummaryEN: cfgErr.Error(),
			Hint:      "the chart's felis-config Secret holds it; " + helmUpgradeHint(podNamespace()) + " writes it again",
		})
		for _, a := range doctorAreas {
			if a.key != "config" {
				skip[a.key] = "the configuration did not load"
			}
		}
		return false
	}
	// PostgreSQL's own finding says why the panel's settings could not be read.
	panelRelay, panelBeat := false, false
	if env.panel != nil {
		relay, beat, _ := env.panel(ctx, cfg.Database.URL)
		panelRelay, panelBeat = relay != nil, beat != nil
	}
	cl, owners, ownersErr := watchdogProbes(ctx, w, cfg, env.now, report)
	report.Findings = append(report.Findings, alertReachFindings(cfg, panelRelay, owners, ownersErr)...)
	if !w.backupRecord {
		skip["db-backup"] = "database backups are off"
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
	return panelBeat
}

func collectDoctorHeartbeatAndQuiet(w watchdogFlags, now time.Time, panelBeat bool, report *watchdog.Report, notes *[]string) {
	if !panelBeat {
		*notes = append(*notes, "no heartbeat URL is set: a cluster that goes down entirely, or a watchdog that stops running, alerts no one. "+
			"Set one in the panel (Platform settings → Monitoring heartbeat) (https://docs.felismc.com/en/operations/monitoring#heartbeat)")
	}
	if until := watchdog.QuietUntil(w.quietPath); now.Before(until) {
		*notes = append(*notes, fmt.Sprintf("the watchdog mails nothing until %s (%s)", until.UTC().Format("2006-01-02 15:04 UTC"), w.quietPath))
	}
}

func printDoctorReport(stdout io.Writer, r doctorReport) int {
	byArea := r.byArea()
	var critical, warning int
	for _, a := range doctorAreas {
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
			SummaryEN: "no mail relay is configured, in the panel or in [smtp]: the watchdog logs its alerts and mails no one",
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
