package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/heartbeatsettings"
	"felis.lolicon.best/internal/mailsettings"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/store"
	"felis.lolicon.best/internal/watchdog"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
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
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	code := runDoctor(ctx, doctorEnv{now: time.Now(), host: thisNode(), panel: panelSettings, cronJob: podWatchdogCronJob}, stdout)
	if code != 0 {
		fmt.Fprintln(stdout, "The Web panel shows this report in Chinese or English: Maintenance & Backups → Diagnostics → Health check")
	}
	return code
}

type doctorEnv struct {
	now  time.Time
	host string
	// panel reads the relay and heartbeat saved in the panel, which win over felis.toml's [smtp].
	panel func(ctx context.Context, url string) (*mailsettings.Settings, *heartbeatsettings.Settings, error)
	// cronJob reads the watchdog CronJob, whose flags the checks run with.
	cronJob func(ctx context.Context) (*batchv1.CronJob, error)
}

const watchdogCronJobName = "felis-watchdog"

func podWatchdogCronJob(ctx context.Context) (*batchv1.CronJob, error) {
	cl, err := buildSystemServerClient()
	if err != nil {
		return nil, err
	}
	var cj batchv1.CronJob
	if err := cl.Get(ctx, client.ObjectKey{Namespace: platform.ControlNamespace(), Name: watchdogCronJobName}, &cj); err != nil {
		return nil, err
	}
	return &cj, nil
}

type doctorArea struct{ key, title string }

// doctorAreas are the report's headings in order.
var doctorAreas = []doctorArea{
	{key: "config", title: "configuration"},
	{key: "cluster", title: "Kubernetes cluster"},
	{key: "postgres", title: "PostgreSQL"},
	{key: "db-backup", title: "database backups"},
	{key: "world-backups", title: "world backups"},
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

// doctorText is one sentence of the report: the command prints en, the panel picks its language.
type doctorText struct{ en, zh string }

// doctorReport is one run's findings, the areas it could not check and why, and its notes.
type doctorReport struct {
	host     string
	at       time.Time
	source   string // how the checks were run, the report's second line
	findings []watchdog.Finding
	skip     map[string]doctorText
	notes    []doctorText
}

func (r *doctorReport) add(key string, severity watchdog.Severity, summary, hint doctorText) {
	r.findings = append(r.findings, watchdog.Finding{
		Key: key, Severity: severity, Summary: summary.zh, SummaryEN: summary.en, Hint: hint.en, HintZH: hint.zh,
	})
}

func (r *doctorReport) note(en, zh string) {
	r.notes = append(r.notes, doctorText{en: en, zh: zh})
}

// skipUnread marks the areas whose records could not be read, among the keys the checks left unknown.
func (r *doctorReport) skipUnread(unknown []string) {
	for _, key := range []string{"db-backup", "backup-corrupt", "backup-store-full", "offsite", "scan-db"} {
		if slices.Contains(unknown, key) {
			r.skip[findingArea(key)] = doctorText{en: "its record could not be read", zh: "无法读取相应的记录"}
		}
	}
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

// doctorView lists every area in order, with its findings or why it was not checked.
type doctorView struct {
	Host     string           `json:"host"`
	At       time.Time        `json:"at"`
	Source   string           `json:"source"`
	Areas    []doctorAreaView `json:"areas"`
	Notes    []string         `json:"notes,omitempty"`
	NotesZH  []string         `json:"notes_zh,omitempty"`
	Critical int              `json:"critical"`
	Warning  int              `json:"warning"`
}

type doctorAreaView struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	// State is ok, problem or skipped; Skipped says why an area was not checked.
	State     string             `json:"state"`
	Skipped   string             `json:"skipped,omitempty"`
	SkippedZH string             `json:"skipped_zh,omitempty"`
	Findings  []watchdog.Finding `json:"findings,omitempty"`
}

func (r doctorReport) view() doctorView {
	v := doctorView{Host: r.host, At: r.at.UTC(), Source: r.source}
	for _, n := range r.notes {
		v.Notes, v.NotesZH = append(v.Notes, n.en), append(v.NotesZH, n.zh)
	}
	byArea := r.byArea()
	for _, a := range doctorAreas {
		area := doctorAreaView{Key: a.key, Title: a.title, State: "ok"}
		skip, skipped := r.skip[a.key]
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
		case skipped:
			area.State, area.Skipped, area.SkippedZH = "skipped", skip.en, skip.zh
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
	r := &doctorReport{host: env.host, at: env.now, skip: map[string]doctorText{}}
	w := cronJobWatchdogFlags(ctx, env, r)
	release, err := w.readOffsiteStatusConfigMap()
	if err != nil {
		r.note(fmt.Sprintf("the off-site copy's record did not read: %v", err), fmt.Sprintf("无法读取异地副本的运行记录：%v", err))
	}
	defer release()
	collectDoctorConfigChecks(ctx, env, w, r)
	return *r
}

// cronJobWatchdogFlags reads the flags the watchdog CronJob runs with and reports a CronJob that is missing, suspended or failing.
func cronJobWatchdogFlags(ctx context.Context, env doctorEnv, r *doctorReport) watchdogFlags {
	var w watchdogFlags
	fs := flag.NewFlagSet("watchdog", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	w.register(fs)
	r.source = fmt.Sprintf("checks run with the watchdog's defaults (config %s)", w.cfgPath)
	cj, err := env.cronJob(ctx)
	if apierrors.IsNotFound(err) {
		r.addCronJob(doctorText{
			en: fmt.Sprintf("the %s CronJob is not installed: nothing checks this cluster or mails anyone when it breaks", watchdogCronJobName),
			zh: fmt.Sprintf("CronJob %s 未安装：平台不会自动检查，发生故障时也不会发送邮件", watchdogCronJobName),
		}, doctorText{
			en: reinstallHint.en + "; it installs the CronJob unless cronjobs.watchdog.enabled is false in the chart values",
			zh: reinstallHint.zh + "。Helm 参数 cronjobs.watchdog.enabled 为 false 时不会安装该 CronJob",
		})
		return w.withChartDefaults()
	}
	if err != nil {
		r.addCronJob(doctorText{
			en: fmt.Sprintf("cannot read the %s CronJob: %v", watchdogCronJobName, err),
			zh: fmt.Sprintf("无法读取 CronJob %s：%v", watchdogCronJobName, err),
		}, doctorText{en: fmt.Sprintf("sudo k3s kubectl -n %s get cronjob %s", platform.ControlNamespace(), watchdogCronJobName)})
		return w.withChartDefaults()
	}
	var args []string
	for _, c := range cj.Spec.JobTemplate.Spec.Template.Spec.Containers {
		if i := slices.Index(c.Args, "watchdog"); i >= 0 {
			args = c.Args[i+1:]
			break
		}
	}
	if err := fs.Parse(args); err != nil {
		r.addCronJob(doctorText{
			en: fmt.Sprintf("cannot read the %s CronJob's settings: %v", watchdogCronJobName, err),
			zh: fmt.Sprintf("无法解析 CronJob %s 的参数：%v", watchdogCronJobName, err),
		}, doctorText{en: reinstallHint.en + ", which rewrites the CronJob", zh: reinstallHint.zh + "，该命令会重写此 CronJob"})
		return w.withChartDefaults()
	}
	checkWatchdogCronJob(cj, env.now, r)
	r.source = fmt.Sprintf("checks run as the %s CronJob runs them (config %s)", watchdogCronJobName, w.cfgPath)
	return w
}

// withChartDefaults sets what the chart always passes, for a CronJob whose arguments cannot be read.
func (w watchdogFlags) withChartDefaults() watchdogFlags {
	w.offsiteStatusCM, w.toolsStatus = offsiteStatusConfigMap, ""
	w.backupRecord = os.Getenv("FELIS_DB_BACKUP_CRONJOB") != ""
	return w
}

// checkWatchdogCronJob reports a suspended watchdog CronJob, one that waits for a later date, or one whose latest run did not succeed.
func checkWatchdogCronJob(cj *batchv1.CronJob, now time.Time, r *doctorReport) {
	if cj.Spec.Suspend != nil && *cj.Spec.Suspend {
		r.addCronJob(doctorText{
			en: fmt.Sprintf("the %s CronJob is suspended: nothing checks this cluster or mails anyone when it breaks", watchdogCronJobName),
			zh: fmt.Sprintf("CronJob %s 已暂停：平台不会自动检查，发生故障时也不会发送邮件", watchdogCronJobName),
		}, doctorText{en: fmt.Sprintf(`sudo k3s kubectl -n %s patch cronjob %s -p '{"spec":{"suspend":false}}'`, cj.Namespace, watchdogCronJobName)})
		return
	}
	scheduled, succeeded := cj.Status.LastScheduleTime, cj.Status.LastSuccessfulTime
	switch {
	case scheduled == nil:
		if age := now.Sub(cj.CreationTimestamp.Time); age > watchdogOverdueAfter {
			r.addCronJob(doctorText{
				en: fmt.Sprintf("the %s CronJob has never run since it was created %s ago", watchdogCronJobName, age.Round(time.Minute)),
				zh: fmt.Sprintf("CronJob %s 创建于 %s 前，至今从未运行", watchdogCronJobName, age.Round(time.Minute)),
			}, doctorText{en: fmt.Sprintf("sudo k3s kubectl -n %s describe cronjob %s", cj.Namespace, watchdogCronJobName)})
		}
	case watchdog.DatedAhead(scheduled.Time, now):
		r.addCronJob(doctorText{
			en: fmt.Sprintf("the last %s run is dated %s, later than the host's clock: Kubernetes starts no check before then, and nothing mails anyone", watchdogCronJobName, doctorTime(scheduled.Time)),
			zh: fmt.Sprintf("CronJob %s 上次运行的时间为 %s，晚于系统时间：在此之前平台不会自动检查，也不会发送邮件", watchdogCronJobName, doctorTime(scheduled.Time)),
		}, ranAheadHint)
	case (succeeded == nil || succeeded.Before(scheduled)) && !watchdogRunPending(cj, now):
		r.addCronJob(doctorText{
			en: fmt.Sprintf("the %s run started at %s has not succeeded: its checks and alerts are not running", watchdogCronJobName, doctorTime(scheduled.Time)),
			zh: fmt.Sprintf("CronJob %s 于 %s 开始的运行未成功：检查与告警没有正常执行", watchdogCronJobName, doctorTime(scheduled.Time)),
		}, doctorText{
			en: fmt.Sprintf("sudo k3s kubectl -n %s get jobs -l app.kubernetes.io/component=watchdog, then sudo k3s kubectl -n %s logs job/<the newest>", cj.Namespace, cj.Namespace),
			zh: fmt.Sprintf("先执行 sudo k3s kubectl -n %s get jobs -l app.kubernetes.io/component=watchdog，再执行 sudo k3s kubectl -n %s logs job/<最新的任务>", cj.Namespace, cj.Namespace),
		})
	}
}

// watchdogRunPending reports whether a run is in progress and neither it nor the last success is overdue.
func watchdogRunPending(cj *batchv1.CronJob, now time.Time) bool {
	lastGood := cj.CreationTimestamp.Time
	if succeeded := cj.Status.LastSuccessfulTime; succeeded != nil {
		lastGood = succeeded.Time
	}
	return len(cj.Status.Active) > 0 &&
		now.Sub(cj.Status.LastScheduleTime.Time) <= watchdogRunTimeout &&
		now.Sub(lastGood) <= watchdogOverdueAfter
}

func (r *doctorReport) addCronJob(summary, hint doctorText) {
	r.add("watchdog/cronjob", watchdog.Critical, summary, hint)
}

func doctorTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

const (
	// watchdogRunTimeout is how long a watchdog run may still be in progress.
	watchdogRunTimeout = 10 * time.Minute
	// watchdogOverdueAfter leaves room for an hourly schedule.
	watchdogOverdueAfter = 2 * time.Hour
)

var (
	reinstallHint = doctorText{
		en: "run the install command again (https://docs.felismc.com/en/operations/upgrade#update)",
		zh: "重新执行安装命令（https://docs.felismc.com/operations/upgrade#update）",
	}
	editConfigHint = doctorText{
		en: "correct felis.toml as described in https://docs.felismc.com/en/reference/configuration#manual-edit",
		zh: "按 https://docs.felismc.com/reference/configuration#manual-edit 的说明更正 felis.toml",
	}
	ranAheadHint = doctorText{
		en: "make sure that the clock is right (https://docs.felismc.com/en/operations/troubleshooting#clock); felis-api then corrects the date within 5 minutes",
		zh: "请确认系统时间准确（https://docs.felismc.com/operations/troubleshooting#clock）；felis-api 随后会在 5 分钟内更正该日期",
	}
)

// checkDoctorConfig loads the configuration, or reports why it does not load and skips every other area.
func checkDoctorConfig(path string, r *doctorReport) *config.Config {
	cfg, err := config.Load(path)
	if err == nil {
		return cfg
	}
	hint := editConfigHint
	if errors.Is(err, os.ErrNotExist) {
		hint = doctorText{
			en: "the chart's felis-config Secret holds it; " + reinstallHint.en + ", which writes it again",
			zh: "该文件保存在 Secret felis-config 中；" + reinstallHint.zh + "，该命令会重新写入",
		}
	}
	r.add("config", watchdog.Critical, doctorText{en: err.Error(), zh: fmt.Sprintf("无法载入配置文件：%v", err)}, hint)
	for _, a := range doctorAreas {
		if a.key != "config" {
			r.skip[a.key] = doctorText{en: "the configuration did not load", zh: "配置文件未能载入"}
		}
	}
	return nil
}

func collectDoctorConfigChecks(ctx context.Context, env doctorEnv, w watchdogFlags, r *doctorReport) {
	cfg := checkDoctorConfig(w.cfgPath, r)
	if cfg == nil {
		return
	}
	// PostgreSQL's own finding says why the panel's settings could not be read.
	relay, beat, panelErr := env.panel(ctx, cfg.Database.URL)
	var probes watchdog.Report
	cl, owners, ownersErr := watchdogProbes(ctx, w, cfg, env.now, &probes)
	r.findings = append(r.findings, probes.Findings...)
	r.skipUnread(probes.Unknown)
	switch {
	case cfg.SMTP.Host == "" && relay == nil && panelErr != nil:
		r.skip["alerts"] = doctorText{en: "the panel's mail settings could not be read", zh: "无法读取面板中的邮件服务设置"}
	case cfg.SMTP.Host == "" && relay == nil:
		r.skip["alerts"] = doctorText{
			en: "no mail relay is configured, so the watchdog logs its alerts and mails no one; " +
				"set one in the Web panel (Platform settings → Notifications and retention → Mail delivery)",
			zh: "未配置邮件服务，看门狗只在日志中记录告警，不发送邮件；可在面板「平台设置 → 通知与保留 → 邮件服务」中配置",
		}
	case ownersErr == nil && len(owners) == 0:
		r.add("alerts/recipients", watchdog.Warning, doctorText{
			en: "no owner account has a verified email: the watchdog's alerts reach no one",
			zh: "所有者账户均没有已验证的邮箱：看门狗的告警无人接收",
		}, doctorText{en: "an owner verifies an address in the panel's account settings", zh: "由所有者在面板的「账户」页面验证邮箱"})
	}
	if !w.backupRecord {
		r.skip["db-backup"] = doctorText{en: "database backups are off", zh: "数据库备份未启用"}
	}
	if !cfg.Offsite.Enabled() {
		r.skip["offsite"] = doctorText{en: "not configured", zh: "未配置"}
	}
	// watchdogProbes already reported an unreadable setting.
	customImages, err := effectiveCustomImages(ctx, cfg, 0)
	if err == nil && !usesMirroredScanDB(cfg, customImages) {
		if cfg.Registry.URL != "" && !customImages {
			r.skip["scan-db"] = doctorText{en: "custom images are disabled", zh: "自定义容器镜像未启用"}
		} else {
			r.skip["scan-db"] = doctorText{en: "builds do not scan against the registry's copy", zh: "构建扫描不使用平台镜像仓库中的漏洞库"}
		}
	}
	noteHeartbeat(beat != nil, panelErr, r)
	if cl == nil {
		r.skip["k3s-certs"] = doctorText{en: "the cluster is unreachable", zh: "无法连接集群"}
		return
	}
	noteQuietWindow(ctx, cl, w, env.now, r)
	checkStoppedLoginSpace(ctx, cfg, cl, r)
}

// checkStoppedLoginSpace warns when the login space is stopped on purpose although the player entry policy needs it.
func checkStoppedLoginSpace(ctx context.Context, cfg *config.Config, cl client.Client, r *doctorReport) {
	var login v1alpha1.MinecraftServer
	key := client.ObjectKey{Namespace: cmp.Or(cfg.K8s.Namespace, platform.DefaultMinecraftNamespace), Name: naming.SystemLoginServer}
	if err := cl.Get(ctx, key, &login); err != nil {
		if !apierrors.IsNotFound(err) {
			r.note(fmt.Sprintf("the login space did not read: %v", err), fmt.Sprintf("无法读取登录空间的状态：%v", err))
		}
		return
	}
	if login.Spec.DesiredState == v1alpha1.DesiredRunning {
		return
	}
	needed, err := loginSpaceNeeded(ctx, cfg)
	if err != nil {
		r.note(fmt.Sprintf("the login space is stopped, and the player entry policy did not read: %v", err),
			fmt.Sprintf("登录空间已停止，且无法读取玩家进入策略：%v", err))
		return
	}
	if !needed {
		return
	}
	r.add("system-server/"+naming.SystemLoginServer, watchdog.Warning, doctorText{
		en: "the login space is stopped: players who have to sign in or wait there cannot join",
		zh: "登录空间已停止，需要登录或等待的玩家无法进入",
	}, doctorText{
		en: "start it in the panel under Admin → Login & lobby (Login space when the lobby is off)",
		zh: "在面板「管理 → 登录与大厅」（未启用大厅时为「登录空间」）中启动登录空间",
	})
}

func loginSpaceNeeded(ctx context.Context, cfg *config.Config) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	drv, err := store.Open(ctx, cfg.Database.URL)
	if err != nil {
		return false, err
	}
	defer drv.Close()
	a := &api.API{
		Repo:                   api.NewPGRepo(drv.DB()),
		NoLobby:                cfg.Velocity.LobbyImage == "",
		LobbyDisabledByDefault: !cfg.Velocity.DefaultUseLobby(),
		DefaultMode:            cfg.Features.EffectiveMode(),
	}
	return a.LoginSpaceNeeded(ctx)
}

func noteHeartbeat(set bool, readErr error, r *doctorReport) {
	switch {
	case set:
	case readErr != nil:
		r.note("the panel's heartbeat setting could not be read, so this report does not say whether a heartbeat URL is set",
			"无法读取面板中的心跳设置，本报告不能说明是否已设置心跳地址")
	default:
		r.note("no heartbeat URL is set: a cluster that goes down entirely, or a watchdog that stops running, alerts no one. "+
			"Set one in the panel (Platform settings → Notifications and retention → Monitoring heartbeat) (https://docs.felismc.com/en/operations/monitoring#heartbeat)",
			"未设置心跳地址：整个集群宕机或看门狗停止运行时，不会发出任何告警。"+
				"可在面板「平台设置 → 通知与保留 → 监控心跳」中设置（https://docs.felismc.com/operations/monitoring#heartbeat）")
	}
}

// noteQuietWindow reads the window from the ConfigMap the panel writes it to.
func noteQuietWindow(ctx context.Context, cl client.Client, w watchdogFlags, now time.Time, r *doctorReport) {
	if w.alertsConfigMap == "" {
		return
	}
	var cm corev1.ConfigMap
	if err := cl.Get(ctx, client.ObjectKey{Namespace: w.controlNS, Name: w.alertsConfigMap}, &cm); client.IgnoreNotFound(err) != nil {
		r.note(fmt.Sprintf("the watchdog's quiet window did not read: %v", err), fmt.Sprintf("无法读取告警邮件的暂停设置：%v", err))
		return
	}
	if until := watchdog.ParseQuiet(cm.Data[watchdogQuietKey]); now.Before(until) {
		r.note(fmt.Sprintf("the watchdog mails nothing until %s: alert mail is paused in the panel", doctorTime(until)),
			fmt.Sprintf("告警邮件已在面板中暂停，看门狗在 %s 之前不发送邮件", doctorTime(until)))
	}
}

func printDoctorReport(stdout io.Writer, r doctorReport) int {
	byArea := r.byArea()
	var critical, warning int
	for _, a := range doctorAreas {
		fs := byArea[a.key]
		skip, skipped := r.skip[a.key]
		switch {
		case len(fs) > 0:
		case skipped:
			fmt.Fprintf(stdout, "-  %s: not checked, %s\n", a.title, skip.en)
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
		fmt.Fprintf(stdout, "\nnote: %s\n", n.en)
	}
	fmt.Fprintln(stdout)
	if critical+warning == 0 {
		fmt.Fprintln(stdout, "no problems found")
		return 0
	}
	fmt.Fprintf(stdout, "checks finished: %d problem(s): %d critical, %d warning(s)\n", critical+warning, critical, warning)
	return 1
}

func findingArea(key string) string {
	head, _, _ := strings.Cut(key, "/")
	switch head {
	case "kube-api", "deployment", "system-server", "server-failed", "disk-scan", "job-failed", "reaper-stale", "node":
		return "cluster"
	case "db-backup", "db-backup-servers":
		return "db-backup"
	case "backup-corrupt", "backup-store-full":
		return "world-backups"
	case "watchdog":
		return "alerts"
	}
	return head
}
