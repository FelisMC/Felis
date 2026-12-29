package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/archivepolicy"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/mailsettings"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/reaper"
	"felis.lolicon.best/internal/watchdog"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Retention-only runs prune archives without resolving world volumes.
func cmdReaper(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reaper", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml")
	worldsRoot := fs.String("worlds-root", "/worlds", "mount root under which world PVCs are visible (tarLocal: <root>/<pvc>, else the stock local-path <root>/<pv-name>_<ns>_<pvc-name>)")
	retentionOnly := fs.Bool("retention-only", false, "only expire, read back and sweep the archive store: no server is evaluated and no world is read or deleted, so neither the worlds root nor the Kubernetes API is needed")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis reaper: %v\n", err)
		return 1
	}
	rcfg, err := reaperConfig(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "felis reaper: %v\n", err)
		return 1
	}
	rcfg.WarnBefore = usableWarnings(rcfg, stderr)

	ctx := ctrl.SetupSignalHandler()

	var cl client.Client
	if !*retentionOnly {
		scheme := runtime.NewScheme()
		utilruntime.Must(clientgoscheme.AddToScheme(scheme))
		utilruntime.Must(v1alpha1.AddToScheme(scheme))
		restCfg, err := ctrl.GetConfig()
		if err != nil {
			fmt.Fprintf(stderr, "felis reaper: load k8s config: %v\n", err)
			return 1
		}
		cl, err = client.New(restCfg, client.Options{Scheme: scheme})
		if err != nil {
			fmt.Fprintf(stderr, "felis reaper: build k8s client: %v\n", err)
			return 1
		}
		rebuilding, err := rebuildActive(ctx, cl, platform.ControlNamespace(), time.Now())
		if err != nil {
			fmt.Fprintf(stderr, "felis reaper: nothing is removed in this run: %v\n", err)
			return 1
		}
		if rebuilding {
			fmt.Fprintln(stdout, "felis reaper: a rebuild from the off-site copy is running, so this run is left out")
			return 0
		}
	}

	archiver, err := buildReaperArchiver(ctx, cfg, *worldsRoot, cl, *retentionOnly)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	drv, err := openPodStore(ctx, cfg.Database.URL, "reaper", stderr)
	if err != nil {
		fmt.Fprintf(stderr, "felis reaper: open database: %v\n", err)
		return 1
	}
	defer drv.Close()

	// The Owner's retention policy, when the panel holds one, overrides [archive].
	if err := archivepolicy.ApplyFrom(ctx, drv.DB(), &rcfg); err != nil {
		fmt.Fprintf(stderr, "felis reaper: the panel's retention policy is unreadable, so nothing is removed in this run: %v\n", err)
		return 1
	}
	mode := cfg.Features.EffectiveMode()
	stored, err := readStoredFeatures(ctx, drv.DB())
	if err != nil {
		fmt.Fprintf(stderr, "felis reaper: the platform mode is unreadable, so idle worlds are kept this run: %v\n", err)
	} else if stored != nil {
		mode = cmp.Or(stored.Mode, mode)
	}
	rcfg.KeepIdle = err != nil || mode != config.ModeCommunity

	r := &reaper.Reaper{
		Cfg:           rcfg,
		Store:         reaper.NewPGStore(drv.DB()),
		Archiver:      archiver,
		ClockUnsynced: watchdog.ClockUnsynced,
	}
	if *retentionOnly {
		fmt.Fprintln(stderr, "felis reaper: retention only — no worlds root is configured, so idle worlds are neither archived nor released")
		sum, err := r.RunRetention(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "felis reaper: %v\n", err)
			return 1
		}
		return reportReaperRun(sum, stdout, stderr)
	}
	r.Cluster = reaper.NewK8sCluster(cl, cfg.K8s.Namespace)
	r.Warner = newReaperWarner(ctx, drv.DB(), cfg.SMTP, rcfg.Retention, stderr)
	if remote, ok := archiver.(*distributed.RemoteArchiver); ok {
		r.Locate = func(ctx context.Context, server string) error {
			_, err := remote.Manager.Resolve(ctx, server)
			return err
		}
	}

	sum, err := r.RunOnce(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "felis reaper: %v\n", err)
		return 1
	}
	return reportReaperRun(sum, stdout, stderr)
}

// rebuildActive keeps the cleanup away while a rebuild fetches archives, which would read as missing until they arrive.
func rebuildActive(ctx context.Context, cl client.Reader, namespace string, now time.Time) (bool, error) {
	var jobs batchv1.JobList
	if err := cl.List(ctx, &jobs, client.InNamespace(namespace)); err != nil {
		return false, fmt.Errorf("look for a running rebuild from the off-site copy: %w", err)
	}
	i := slices.IndexFunc(jobs.Items, func(j batchv1.Job) bool {
		return strings.HasPrefix(j.Name, rebuildJobName("")) && !maintenance.JobFinished(&j)
	})
	if i < 0 {
		return false, nil
	}
	// The deadline counts from the Job's start, which follows its creation.
	if job := jobs.Items[i]; now.Sub(job.CreationTimestamp.Time) > longestRebuild+time.Hour {
		return false, fmt.Errorf("the rebuild Job %s/%s has not finished within %d hours; delete it once no rebuild runs any more",
			job.Namespace, job.Name, longestRebuild/time.Hour)
	}
	return true, nil
}

type storedFeatures struct {
	Mode         string `json:"mode"`
	CustomImages bool   `json:"customImages"`
}

// readStoredFeatures returns nil when the panel has never saved the platform features.
func readStoredFeatures(ctx context.Context, db *sql.DB) (*storedFeatures, error) {
	var raw []byte
	err := db.QueryRowContext(ctx, `SELECT value FROM platform_settings WHERE key = 'platform_features'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f storedFeatures
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

func buildReaperArchiver(ctx context.Context, cfg *config.Config, worldsRoot string, cl client.Client, retentionOnly bool) (backup.WorldArchiver, error) {
	archiver, err := buildArchiver(ctx, cfg, worldsRoot, cl)
	if err != nil {
		return nil, fmt.Errorf("felis reaper: %w", err)
	}
	if retentionOnly {
		return archiver, nil
	}
	m, err := reaperTransfer(cl, cfg)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return archiver, nil
	}
	local, ok := archiver.(*backup.TarLocal)
	if !ok {
		return nil, errors.New("remote reaper requires tarLocal")
	}
	return &distributed.RemoteArchiver{TarLocal: local, Manager: m}, nil
}

func newReaperWarner(ctx context.Context, db *sql.DB, smtp config.SMTPConfig, retention time.Duration, stderr io.Writer) reaper.Warner {
	// Without SMTP, leave warnings unstamped so configuring mail later still sends them.
	notifier := reaperNotifier(ctx, db, smtp, stderr)
	if notifier == nil {
		fmt.Fprintln(stderr, "felis reaper: no mail relay (panel or [smtp]) — pre-reap warnings are logged and NOT marked sent")
		return nil
	}
	st := reaper.NewPGStore(db)
	return &mailWarner{
		lookupEmail: func(ctx context.Context, ownerID string) (string, error) {
			email, err := st.VerifiedEmail(ctx, ownerID)
			if errors.Is(err, sql.ErrNoRows) {
				return "", fmt.Errorf("owner %s has no verified email", ownerID)
			}
			return email, err
		},
		notifier:  notifier,
		retention: retention,
	}
}

// Exit unsuccessfully on incomplete work so Job failure alerts expose unreaped worlds.
func reportReaperRun(sum reaper.Summary, stdout, stderr io.Writer) int {
	fmt.Fprintf(stdout, "felis reaper: evaluated=%d reaped=%d released=%d deleted=%d copies_removed=%d awaiting_offsite=%d awaiting_stop=%d awaiting_node=%d "+
		"warned=%d skipped=%d store_full=%d evicted=%d expired=%d expire_failed=%d verified=%d corrupt=%d verify_failed=%d swept=%d orphan_archives=%d\n",
		sum.Evaluated, sum.WorldsReaped, sum.Released, sum.ServersDeleted, sum.CopiesRemoved, sum.AwaitingOffsite, sum.AwaitingStop, sum.AwaitingNode, sum.Warned, sum.Skipped, sum.StoreFull,
		sum.EvictedEarly, sum.BackupsExpired, sum.ExpireFailed,
		sum.Verified, sum.Corrupt, sum.VerifyFailed, sum.Swept, sum.OrphanArchives)
	if !sum.Failed() {
		return 0
	}
	if sum.Skipped > 0 || sum.ExpireFailed > 0 {
		fmt.Fprintf(stderr, "felis reaper: %d servers failed (%d kept because the backup store is full) and %d expired backups were not removed; the errors are above, and each is retried next run\n",
			sum.Skipped, sum.StoreFull, sum.ExpireFailed)
	}
	if sum.Corrupt > 0 {
		fmt.Fprintf(stderr, "felis reaper: %d archives did not read back and are marked corrupt; they are no longer offered for restore (the errors are above)\n", sum.Corrupt)
	}
	if sum.VerifyFailed > 0 || sum.SweepFailed {
		fmt.Fprintf(stderr, "felis reaper: %d archives could not be read back and the store sweep completed=%t; both are retried next run\n",
			sum.VerifyFailed, !sum.SweepFailed)
	}
	return 1
}

// Missing verified email prevents a notice but does not block reaping.
type mailWarner struct {
	lookupEmail func(ctx context.Context, ownerID string) (string, error)
	notifier    noticeNotifier
	retention   time.Duration // how long the released world's archive is kept
}

// noticeNotifier is the part of mail.SMTP the warner needs.
type noticeNotifier interface {
	SendNotice(ctx context.Context, email, subject, body string) error
}

func (w *mailWarner) Warn(ctx context.Context, ownerID, server string, remaining time.Duration) error {
	email, err := w.lookupEmail(ctx, ownerID)
	if err != nil {
		return fmt.Errorf("resolve owner email: %w", err)
	}
	zh, en := remainingText(remaining)
	keptZH, keptEN := remainingText(w.retention)
	subject := fmt.Sprintf("Felis: 服务器 %s 将在约 %s后释放 · server released in about %s", server, zh, en)
	body := fmt.Sprintf(
		"Felis 服务器释放提醒 / server release notice\r\n"+
			"\r\n"+
			"服务器 / Server: %s\r\n"+
			"距释放 / Time left: 约 %s / about %s\r\n"+
			"\r\n"+
			"这台服务器长期无人加入。到期后，世界会归档，服务器随即释放，可由其他用户认领。"+
			"归档保留 %s，可在面板的「归档」页面恢复到你名下的服务器。\r\n"+
			"要保留这台服务器，请在到期前让任意玩家加入一次，倒计时会重新开始。\r\n"+
			"\r\n"+
			"No player has joined this server for a long time. When the time is up, its world is archived and the server is released, so other users can claim it. "+
			"The archive is kept for %s and can be restored to a server you own on the panel's Archives page.\r\n"+
			"To keep the server, have any player join it before then; the countdown starts again.\r\n",
		server, zh, en, keptZH, keptEN)
	return w.notifier.SendNotice(ctx, email, subject, body)
}

// remainingText names a span in days, or in hours below one day, in Chinese and English.
func remainingText(d time.Duration) (zh, en string) {
	hours := max(1, int(d.Round(time.Hour)/time.Hour))
	n, zhUnit, enUnit := hours, "小时", "hour"
	if hours >= 24 {
		n, zhUnit, enUnit = int(d.Round(reaper.Day)/reaper.Day), "天", "day"
	}
	if n != 1 {
		enUnit += "s"
	}
	return fmt.Sprintf("%d %s", n, zhUnit), fmt.Sprintf("%d %s", n, enUnit)
}

// usableWarnings names the entries of warn_before that are never mailed and leaves them out.
func usableWarnings(c reaper.Config, stderr io.Writer) []time.Duration {
	usable := slices.Compact(slices.Sorted(slices.Values(c.WarnBefore)))
	if n, _ := slices.BinarySearch(usable, c.IdleBeforeReap); n < len(usable) {
		fmt.Fprintf(stderr, "felis: [archive] warn_before %v is ignored: an idle world is kept for only %d days\n", usable[n:], c.IdleBeforeReap/reaper.Day)
		usable = usable[:n]
	}
	if len(usable) > reaper.MaxWarnings {
		fmt.Fprintf(stderr, "felis: [archive] warn_before %v is ignored: at most %d warnings are sent\n", usable[reaper.MaxWarnings:], reaper.MaxWarnings)
		usable = usable[:reaper.MaxWarnings]
	}
	if len(usable) == 0 && len(c.WarnBefore) > 0 {
		return reaper.DefaultConfig().WarnBefore
	}
	return usable
}

// The idle deadline is fixed at 15 days; configured windows control warning and backup retention.
func reaperConfig(cfg *config.Config) (reaper.Config, error) {
	rc := reaper.DefaultConfig()
	if v := cfg.Archive.Retention; v != "" {
		d, err := parseSpanDuration(v)
		if err != nil {
			return rc, fmt.Errorf("[archive] retention %q: want a span such as 90d, at most 106751d", v)
		}
		rc.Retention = d
	}
	if len(cfg.Archive.WarnBefore) > 0 {
		offs := make([]time.Duration, 0, len(cfg.Archive.WarnBefore))
		for _, w := range cfg.Archive.WarnBefore {
			d, err := parseSpanDuration(w)
			if err != nil {
				return rc, fmt.Errorf("[archive] warn_before %q: %w", w, err)
			}
			offs = append(offs, d)
		}
		rc.WarnBefore = offs
	}
	if v := cfg.Archive.MaxLocalBytes; v != "" {
		b, err := parseByteSize(v)
		if err != nil {
			return rc, fmt.Errorf("[archive] max_local_bytes %q: %w", v, err)
		}
		rc.MaxLocalBytes = b
	}
	if v := cfg.Archive.ManualRetention; v != "" {
		d, err := parseSpanDuration(v)
		if err != nil || d <= 0 {
			return rc, fmt.Errorf("[archive] manual_retention %q: want a positive span such as 30d", v)
		}
		rc.ManualRetention = d
	}
	switch n := cfg.Archive.ManualKeep; {
	case n < 0:
		return rc, fmt.Errorf("[archive] manual_keep %d: want 1 or more", n)
	case n > 0:
		rc.ManualKeep = n
	}
	if v := cfg.Archive.ManualCooldown; v != "" {
		d, err := parseSpanDuration(v)
		if err != nil || d < 0 {
			return rc, fmt.Errorf("[archive] manual_cooldown %q: want a span such as 10m (0s for none)", v)
		}
		rc.ManualCooldown = d
	}
	if v := cfg.Archive.ScheduledEvery; v != "" {
		d, err := parseSpanDuration(v)
		if err != nil || d < 0 {
			return rc, fmt.Errorf("[archive] scheduled_every %q: want a span such as 1d (0s for none)", v)
		}
		rc.ScheduledEvery = d
	}
	switch n := cfg.Archive.ScheduledKeep; {
	case n < 0:
		return rc, fmt.Errorf("[archive] scheduled_keep %d: want 1 or more", n)
	case n > 0:
		rc.ScheduledKeep = n
	}
	switch n := cfg.Archive.TaskKeep; {
	case n < 0:
		return rc, fmt.Errorf("[archive] task_keep %d: want 1 or more", n)
	case n > 0:
		rc.TaskKeep = n
	default:
		rc.TaskKeep = rc.ScheduledKeep
	}
	if v := cfg.Archive.ScheduledRetention; v != "" {
		d, err := parseSpanDuration(v)
		if err != nil || d <= 0 {
			return rc, fmt.Errorf("[archive] scheduled_retention %q: want a positive span such as 90d", v)
		}
		rc.ScheduledRetention = d
	}
	rc.RequireOffsite = cfg.Offsite.Enabled()
	return rc, nil
}

// A nil cluster client supports retention-only mode and resolves no worlds.
func buildArchiver(ctx context.Context, cfg *config.Config, worldsRoot string, cl client.Client) (backup.WorldArchiver, error) {
	switch cfg.Archive.Store {
	case "tarLocal":
		t := &backup.TarLocal{BackupRoot: cfg.Archive.LocalPath}
		if cl != nil {
			t.Resolve = resolveWorldDir(ctx, cl, cfg.K8s.Namespace, worldsRoot)
		} else {
			t.Resolve = func(pvc string) (string, error) {
				return "", fmt.Errorf("resolve world PVC %s: this run has no worlds root (retention only)", pvc)
			}
		}
		return t, nil
	default:
		return nil, fmt.Errorf("[archive] store %q is not implemented in this build (only tarLocal)", cfg.Archive.Store)
	}
}

// Resolve only the bound PVC's explicit storage path; missing worlds fail rather than matching stale volumes.
func resolveWorldDir(ctx context.Context, cl client.Client, namespace, worldsRoot string) backup.PVCResolver {
	return func(pvc string) (string, error) {
		direct := filepath.Join(worldsRoot, pvc)
		if _, err := os.Stat(direct); err == nil {
			return direct, nil
		}
		var claim corev1.PersistentVolumeClaim
		if err := cl.Get(ctx, client.ObjectKey{Namespace: namespace, Name: pvc}, &claim); err != nil {
			return "", fmt.Errorf("resolve world PVC %s: %w", pvc, err)
		}
		if pv := claim.Spec.VolumeName; pv != "" {
			volDir := filepath.Join(worldsRoot, fmt.Sprintf("%s_%s_%s", pv, claim.Namespace, claim.Name))
			if _, err := os.Stat(volDir); err == nil {
				return volDir, nil
			}
		}
		return direct, nil
	}
}

func parseSpanDuration(s string) (time.Duration, error) { return config.ParseSpan(s) }

// parseByteSize parses a Kubernetes-style quantity into bytes; empty means unlimited (0).
func parseByteSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	units := []struct {
		suffix string
		mul    int64
	}{
		{"Gi", 1 << 30}, {"Mi", 1 << 20}, {"Ki", 1 << 10},
		{"G", 1_000_000_000}, {"M", 1_000_000}, {"K", 1_000},
	}
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			n, err := strconv.ParseFloat(strings.TrimSuffix(s, u.suffix), 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
				return 0, fmt.Errorf("invalid byte size %q", s)
			}
			scaled := n * float64(u.mul)
			if math.IsInf(scaled, 0) || scaled > float64(math.MaxInt64) {
				return 0, fmt.Errorf("byte size %q overflows int64", s)
			}
			return int64(scaled), nil
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("invalid byte size %q", s)
	}
	return v, nil
}

// Prefer the panel relay, then TOML; return nil when neither is configured.
func reaperNotifier(ctx context.Context, db *sql.DB, c config.SMTPConfig, stderr io.Writer) noticeNotifier {
	panel, err := mailsettings.Read(ctx, db)
	if err != nil {
		fmt.Fprintf(stderr, "felis reaper: the panel's mail settings are unreadable (%v); using [smtp]\n", err)
	}
	if panel != nil {
		return panel.SMTP()
	}
	if c.Host == "" {
		return nil
	}
	passRef := c.PasswordRef
	if passRef == "" {
		passRef = platform.SMTPPasswordEnv
	}
	password := os.Getenv(passRef)
	if c.Username != "" && password == "" {
		fmt.Fprintf(stderr, "felis reaper: warning: [smtp] username is set but credentials env %s is empty — warning emails will fail AUTH\n", passRef)
	}
	return smtpRelay(c, password)
}
