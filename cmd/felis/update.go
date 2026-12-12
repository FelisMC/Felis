package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/updater"
	"felis.lolicon.best/internal/updates"
)

// Bound overall update discovery in addition to individual HTTP requests.
const updateTimeout = 60 * time.Second

// updateTarget maps report selectors onto the components tracked by the planner.
// Application always reuses bootstrap.sh for the compatible platform bundle.
type updateTarget struct {
	selector  string
	help      string
	component string
	note      string // explanation for the untracked Minecraft selector
}

// Panel and plugin selectors resolve to felis-api because the installer builds and ships them together.
var updateTargets = []updateTarget{
	{
		selector:  "panel",
		help:      "select the panel + control plane (felis-api)",
		component: "felis-api",
	},
	{
		selector:  "self",
		help:      "select the Felis binary and its core services",
		component: "felis-api",
	},
	{
		selector:  "velocity",
		help:      "select the Velocity proxy",
		component: "velocity",
	},
	{
		selector:  "plugins",
		help:      "select the Felis plugin jars (velocity/paper/limbo)",
		component: "felis-api",
	},
	{
		selector:  "k3s",
		help:      "select k3s",
		component: "k3s",
	},
	{
		selector:  "cloudflared",
		help:      "select cloudflared",
		component: "cloudflared",
	},
	{
		selector:  "jre",
		help:      "select the Temurin JRE Velocity runs on",
		component: "jre",
	},
	{
		selector:  "postgres",
		help:      "select PostgreSQL",
		component: "postgresql",
	},
	{
		selector:  "mc",
		help:      "select Minecraft (pinned; reported only)",
		component: "", // never tracked: see the pin note below
		note:      "Minecraft is pinned by policy (\"能不动的就别动\") and Felis never proposes a version change for it. A server's version is a property of that server's image — change it on the server, not through a platform update",
	},
}

const nanoUnitPath = "/etc/systemd/system/felis-nano.service"

// legacyInstaller is the only installer that still manages systemd-layout hosts; this build ships the Helm one.
const legacyInstaller = "deploy/bootstrap.sh from the Felis release this host was installed with"

// nanoHost reports a Felis-nano install: the nano unit without the full install's marker.
func nanoHost(unit, bootstrapDone string) bool {
	if _, err := os.Stat(unit); err != nil {
		return false
	}
	_, err := os.Stat(bootstrapDone)
	return errors.Is(err, os.ErrNotExist)
}

const clusterUpgradeHint = "This is a cluster installation: to upgrade, run the install command again on the controller host (https://docs.felismc.com/en/operations/upgrade#update)."

// cmdUpdate checks by default; only --apply changes the host. --record remains
// read-only so the daily timer cannot start an unattended upgrade.
func cmdUpdate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	flags := map[string]*bool{}
	for _, t := range updateTargets {
		flags[t.selector] = fs.Bool(t.selector, false, t.help)
	}
	var opts updateOptions
	fs.BoolVar(&opts.all, "all", false, "include the release-pinned k3s and cloudflared updates")
	fs.BoolVar(&opts.force, "force", false, "reinstall even at the same version; allow an explicitly requested Felis downgrade (does not bypass maintenance or dependency guards)")
	fs.BoolVar(&opts.apply, "apply", false, "apply the inspected target after checking the maintenance window (when one is set) and taking a database/state backup")
	fs.BoolVar(&opts.now, "now", false, "start maintenance now even when the configured maintenance window is not open (requires --apply)")
	fs.StringVar(&opts.release, "version", "", "install a published Felis release, e.g. v0.2.0")
	fs.StringVar(&opts.expectedCommit, "expect-commit", "", "refuse application if the target differs from the full SHA printed by the check")
	fs.StringVar(&opts.ref, "ref", "", "build an exact commit, tag or branch from source")
	dev := fs.Bool("dev", false, "build the newest main commit (the check prints its full SHA); the default target of a development build")
	check := fs.Bool("check", false, "check and print the apply command without changing the host (default)")
	velocityJar := fs.String("velocity-jar", updater.DefaultVelocityJarPath, "path to the installed Velocity jar")
	fs.StringVar(&opts.cfgPath, "config", "/etc/felis/felis.toml", "host config for the maintenance window and pre-update backup")
	record := fs.Bool("record", false, "store this read-only check for the panel (used by the daily timer)")
	windowCheck := fs.Bool("window-check", false, "only check the maintenance window: exit 1 when one is set and not open now (the installer runs this before changing an installed host)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "felis update: unexpected argument %q (this command takes flags only)\n", fs.Arg(0))
		return 2
	}
	if *windowCheck {
		return runUpdateWindowCheck(fs, opts.cfgPath, stderr)
	}
	if nanoHost(nanoUnitPath, hostBootstrapDonePath) {
		fmt.Fprintf(stderr, "felis update: this host runs Felis-nano, which the installer updates; rerun %s with FELIS_INSTALL_MODE=nano\n", legacyInstaller)
		return 1
	}
	if err := opts.validate(*dev, *check, *record); err != nil {
		fmt.Fprintf(stderr, "felis update: %v\n", err)
		return 2
	}
	opts.followMain(*dev, resolvedVersion())
	opts.selected = collectSelectedUpdateTargets(flags, opts.all)
	if len(opts.selected) == 1 && opts.selected["mc"] {
		return handleMinecraftOnlyUpdate(opts.apply, stdout, stderr)
	}
	inPod := os.Getenv("KUBERNETES_SERVICE_HOST") != ""
	if opts.apply && inPod {
		fmt.Fprintln(stderr, "felis update: --apply updates a host installation. "+clusterUpgradeHint)
		return 2
	}
	if opts.apply && os.Geteuid() != 0 {
		fmt.Fprintln(stderr, "felis update: --apply must run as root (use sudo)")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if !opts.apply {
		if code := checkUpdates(ctx, opts, *velocityJar, *record, stdout, stderr); code != 0 {
			return code
		}
		if *record {
			return 0
		}
		if inPod {
			fmt.Fprintln(stdout, clusterUpgradeHint)
			return 0
		}
	}
	return runPreparedUpdate(ctx, opts, stdout, stderr)
}

func runUpdateWindowCheck(fs *flag.FlagSet, cfgPath string, stderr io.Writer) int {
	other := false
	fs.Visit(func(f *flag.Flag) { other = other || (f.Name != "window-check" && f.Name != "config") })
	if other {
		fmt.Fprintln(stderr, "felis update: --window-check takes only --config")
		return 2
	}
	return checkWindowNow(context.Background(), cfgPath, time.Now(), stderr)
}

func collectSelectedUpdateTargets(flags map[string]*bool, all bool) map[string]bool {
	selected := map[string]bool{}
	for sel, on := range flags {
		if *on || all {
			selected[sel] = true
		}
	}
	return selected
}

func handleMinecraftOnlyUpdate(apply bool, stdout, stderr io.Writer) int {
	if apply {
		fmt.Fprintln(stderr, "felis update: Minecraft is managed through each server's image, not a platform update")
		return 2
	}
	for _, t := range updateTargets {
		if t.selector == "mc" {
			fmt.Fprintln(stdout, t.note)
		}
	}
	return 0
}

func runPreparedUpdate(ctx context.Context, opts updateOptions, stdout, stderr io.Writer) int {
	source, err := updater.NewInstallerSource(os.Getenv("FELIS_REPO_URL"))
	if err != nil {
		fmt.Fprintf(stderr, "felis update: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "Resolving the Felis target and downloading its matching installer...")
	lookup, cancel := context.WithTimeout(ctx, updateTimeout)
	target, err := source.Prepare(lookup, opts.release, opts.ref)
	cancel()
	if err != nil {
		fmt.Fprintf(stderr, "felis update: cannot prepare an update: %v\n", err)
		return 1
	}
	if opts.expectedCommit != "" && target.Revision != opts.expectedCommit {
		fmt.Fprintf(stderr, "felis update: target moved since the check: expected %s, got %s; check again before applying\n", opts.expectedCommit, target.Revision)
		return 1
	}
	syntax := exec.CommandContext(ctx, "bash", "-n")
	syntax.Stdin, syntax.Stderr = strings.NewReader(target.Script), stderr
	if err := syntax.Run(); err != nil {
		fmt.Fprintf(stderr, "felis update: invalid installer: %v\n", err)
		return 1
	}
	if os.Getenv("FELIS_REPO_URL") != "" {
		opts.repoURL = source.RepoURL()
	}
	opts.preserveToken = os.Getenv("FELIS_GITHUB_TOKEN") != ""
	fmt.Fprint(stdout, renderInstallPlan(target, opts))
	if !opts.apply {
		return 0
	}
	if err := applyHostUpdate(ctx, target, opts, source.RepoURL(), stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "felis update: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "Felis binary and core components updated and verified.")
	return 0
}

func checkUpdates(ctx context.Context, opts updateOptions, velocityJar string, record bool, stdout, stderr io.Writer) int {
	lookup, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()
	stamp := resolvedVersion()
	commit, dev := devBuildCommit(stamp)
	pod := os.Getenv("KUBERNETES_SERVICE_HOST") != ""
	topo := channelTopology(dev, pod)
	src := updater.NewRoutingSource(topo)
	rn := &updater.Runner{Gatherer: updater.NewHostGatherer(stamp, velocityJar), Source: src, Topology: func() []updater.Spec { return topo }}
	fmt.Fprintln(stdout, "Checking installed components and upstream versions (read-only)...")
	res, err := rn.Run(lookup, time.Now(), updates.Window{})
	if err != nil {
		fmt.Fprintf(stderr, "felis update: %v\n", err)
		return 1
	}
	var head mainCheck
	if dev {
		head = checkMain(lookup, commit)
	}
	now := time.Now()
	if !pod {
		win, winErr := readUpdateWindow(ctx, opts.cfgPath)
		fmt.Fprint(stdout, renderWindowLine(win, winErr, now))
	}
	if dev && (len(opts.selected) == 0 || selectedCovers(opts.selected, "felis-api")) {
		fmt.Fprint(stdout, head.render(stamp))
	}
	if len(topo) > 0 {
		fmt.Fprint(stdout, renderUpdateReport(res, opts.selected))
	}
	fmt.Fprint(stdout, renderNotes(src.Notes(), opts.selected))
	if record {
		rep := buildStatusReport(res, src.Notes(), stamp, now)
		if dev {
			rep.Components = append([]updates.ComponentStatus{head.status(stamp)}, rep.Components...)
		}
		rctx, rcancel := context.WithTimeout(ctx, updateWindowTimeout)
		defer rcancel()
		if err := recordUpdateStatus(rctx, opts.cfgPath, rep); err != nil {
			fmt.Fprintf(stderr, "felis update: record the check for the panel: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "Recorded this check for the panel's Updates page.")
	}
	return 0
}

// Preserve unreadable or unavailable components as unknown rather than current.
func buildStatusReport(res updater.Result, notes map[string]string, felis string, now time.Time) updates.StatusReport {
	selectorOf := map[string]string{}
	for _, t := range updateTargets {
		if t.component != "" && selectorOf[t.component] == "" {
			selectorOf[t.component] = t.selector
		}
	}
	rep := updates.StatusReport{CheckedAt: now.UTC(), Felis: felis, Components: []updates.ComponentStatus{}}
	for _, a := range res.RunResult.Plan {
		cs := updates.ComponentStatus{
			Name:     a.Component,
			Current:  a.Current.String(),
			Selector: selectorOf[a.Component],
			Note:     notes[a.Component],
		}
		switch {
		case a.Kind == updates.ActionPinned:
			cs.State = updates.StatePinned
		case a.Kind == updates.ActionNotify || a.Kind == updates.ActionApply:
			cs.State = updates.StateAvailable
			cs.Latest = a.Latest.String()
		case a.LatestKnown:
			cs.State = updates.StateCurrent
		default:
			cs.State = updates.StateUnknown
			if err := res.RunResult.SourceErrors[a.Component]; err != nil {
				cs.Error = err.Error()
			}
		}
		rep.Components = append(rep.Components, cs)
	}
	names := make([]string, 0, len(res.GatherErrors))
	for name := range res.GatherErrors {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		rep.Components = append(rep.Components, updates.ComponentStatus{
			Name:     name,
			State:    updates.StateUnreadable,
			Selector: selectorOf[name],
			Note:     notes[name],
			Error:    res.GatherErrors[name].Error(),
		})
	}
	return rep
}

// recordUpdateStatus upserts rep into platform_settings[updates.StatusKey], the
// row the API serves to the panel's Updates page.
func recordUpdateStatus(ctx context.Context, cfgPath string, rep updates.StatusReport) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	v, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	conn, err := pgx.Connect(ctx, cfg.Database.URL)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	_, err = conn.Exec(ctx, `INSERT INTO platform_settings (key, value) VALUES ($1, $2::jsonb)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, updates.StatusKey, string(v))
	return err
}

func renderUpdateReport(res updater.Result, selected map[string]bool) string {
	plan := res.RunResult.Plan
	if len(selected) > 0 {
		want := map[string]bool{}
		for _, t := range updateTargets {
			if selected[t.selector] && t.component != "" {
				want[t.component] = true
			}
		}
		filtered := make([]updates.Action, 0, len(plan))
		for _, a := range plan {
			if want[a.Component] {
				filtered = append(filtered, a)
			}
		}
		plan = filtered
	}

	var b strings.Builder
	if len(plan) > 0 {
		b.WriteString(updates.Report(plan))
	}

	// Report both discovery and installed-version failures rather than hiding missing components.
	writeErrs(&b, "current version unreadable", res.GatherErrors, selected)
	writeErrs(&b, "latest version undiscoverable", res.RunResult.SourceErrors, selected)

	// An empty filtered result is expected; an empty unfiltered result means nothing is tracked.
	if b.Len() == 0 && len(selected) == 0 {
		return "No components tracked.\n"
	}
	return b.String()
}

// renderNotes prints what the release lookups learned beyond the versions (today: a
// PostgreSQL major past its end of life), for the components the selectors show.
func renderNotes(notes map[string]string, selected map[string]bool) string {
	names := make([]string, 0, len(notes))
	for name := range notes {
		if len(selected) == 0 || selectedCovers(selected, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		fmt.Fprintf(&b, "%-13s note: %s\n", name, notes[name])
	}
	return b.String()
}

// writeErrs appends one explanatory line per failed component, in a stable order so
// the output does not shuffle between runs, honouring the active selector filter.
func writeErrs(b *strings.Builder, label string, errs map[string]error, selected map[string]bool) {
	names := make([]string, 0, len(errs))
	for name := range errs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if len(selected) > 0 && !selectedCovers(selected, name) {
			continue
		}
		fmt.Fprintf(b, "%-13s %s: %v\n", name, label, errs[name])
	}
}

// selectedCovers reports whether any chosen selector maps to this component.
func selectedCovers(selected map[string]bool, component string) bool {
	for _, t := range updateTargets {
		if selected[t.selector] && t.component == component {
			return true
		}
	}
	return false
}

// updateWindowTimeout bounds the maintenance-window read, so an unreachable
// database costs the report a line and never the report itself.
const updateWindowTimeout = 3 * time.Second

// Maintenance windows gate explicit applies; they never schedule automatic updates.
func readUpdateWindow(ctx context.Context, cfgPath string) (updates.Window, error) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return updates.Window{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, updateWindowTimeout)
	defer cancel()
	conn, err := pgx.Connect(ctx, cfg.Database.URL)
	if err != nil {
		return updates.Window{}, err
	}
	defer conn.Close(context.Background())
	var raw []byte
	err = conn.QueryRow(ctx, `SELECT value FROM platform_settings WHERE key = 'update_window'`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return updates.Window{}, nil
	}
	if err != nil {
		return updates.Window{}, err
	}
	var w updates.Window
	if err := json.Unmarshal(raw, &w); err != nil {
		return updates.Window{}, fmt.Errorf("stored window: %w", err)
	}
	return w, nil
}

const windowLayout = "2006-01-02 15:04 MST"

// renderWindowLine is the report's first line: where now sits against the
// maintenance window.
func renderWindowLine(w updates.Window, err error, now time.Time) string {
	switch {
	case err != nil:
		return fmt.Sprintf("Maintenance window: unknown (%v).\n", err)
	case !w.IsSet():
		return "Maintenance window: not set; --apply runs as soon as it is started.\n"
	case w.Contains(now):
		return fmt.Sprintf("Maintenance window: open now, until %s.\n", w.End.Local().Format(windowLayout))
	case now.Before(w.Start):
		return fmt.Sprintf("Maintenance window: opens %s, until %s. Apply is refused until it opens, unless --now starts maintenance now.\n", w.Start.Local().Format(windowLayout), w.End.Local().Format(windowLayout))
	default:
		return fmt.Sprintf("Maintenance window: ended %s and no longer applies; --apply runs as soon as it is started.\n", w.End.Local().Format(windowLayout))
	}
}

// closedWindow refuses only before a set window opens; without a window, or once it has ended, any time is allowed.
func closedWindow(w updates.Window, now time.Time) error {
	if !w.IsSet() || !now.Before(w.Start) {
		return nil
	}
	span := w.Start.Local().Format(windowLayout) + " to " + w.End.Local().Format(windowLayout)
	return fmt.Errorf("the maintenance window %s has not opened yet; wait for it", span)
}

// checkWindowNow exits 1 only for a set window that is closed; an unreadable window is reported and allowed so a repair rerun still proceeds.
func checkWindowNow(ctx context.Context, cfgPath string, now time.Time, stderr io.Writer) int {
	win, err := readUpdateWindow(ctx, cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis update: cannot read the maintenance window, so it is not enforced: %v\n", err)
		return 0
	}
	if err := closedWindow(win, now); err != nil {
		fmt.Fprintf(stderr, "felis update: %v\n", err)
		return 1
	}
	return 0
}
