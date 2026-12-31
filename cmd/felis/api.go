package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/authfactor"
	"felis.lolicon.best/internal/backupjob"
	"felis.lolicon.best/internal/build"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/imagepin"
	"felis.lolicon.best/internal/imagepush"
	"felis.lolicon.best/internal/mail"
	"felis.lolicon.best/internal/mailsettings"
	"felis.lolicon.best/internal/metrics"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/netguard"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/panel"
	"felis.lolicon.best/internal/passkey"
	"felis.lolicon.best/internal/placement"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/reaper"
	"felis.lolicon.best/internal/registryprune"
	"felis.lolicon.best/internal/restore"
	"felis.lolicon.best/internal/retention"
	"felis.lolicon.best/internal/software"
	"felis.lolicon.best/internal/store"
	"felis.lolicon.best/internal/submit"
	"felis.lolicon.best/internal/watchdog"
	"felis.lolicon.best/internal/worldexport"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// mojangSessionServer is the only auth source marked Identity (UUIDs trusted verbatim); config cannot add another.
const mojangSessionServer = "https://sessionserver.mojang.com/session/minecraft/hasJoined"

// passkeyRelyingParty returns the WebAuthn rp id and its allowed origins, the two console hosts; empty id means no panel host.
func passkeyRelyingParty(cfg *config.Config, port int) (string, []string) {
	panel := defaultPanelHostname(cfg.Server.RootDomain, cfg.Auth.PanelHostname)
	if panel == "" {
		return "", nil
	}
	origins := []string{"https://" + panel, fmt.Sprintf("https://%s:%d", panel, port)}
	if admin := defaultAdminHostname(cfg.Server.RootDomain, cfg.Auth.AdminHostname); admin != "" && admin != panel {
		origins = append(origins, "https://"+admin, fmt.Sprintf("https://%s:%d", admin, port))
	}
	return cmp.Or(cfg.Auth.PasskeyDomain, panel), origins
}

// authSourcesFromConfig prepends Mojang when mojangEnabled is true; shared by `felis api` and `felis nano`.
func authSourcesFromConfig(configured []config.AuthSourceConfig, mojangEnabled bool) []api.AuthSource {
	extra := 0
	if mojangEnabled {
		extra = 1
	}
	sources := make([]api.AuthSource, 0, len(configured)+extra)
	if mojangEnabled {
		sources = append(sources, api.AuthSource{Tag: "mojang", URL: mojangSessionServer, Identity: true})
	}
	for _, s := range configured {
		sources = append(sources, api.AuthSource{Tag: s.Tag, Prefix: s.Prefix, URL: s.URL, APIURL: s.APIURL})
	}
	return sources
}

// cmdAPI runs felis-api: an internal face (per-caller service tokens) and an external face (session cookie).
func cmdAPI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("api", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml")
	internalAddr := fs.String("internal-addr", ":8081", "internal-face listen address (service token, no Zero Trust)")
	httpsAddr := fs.String("https-addr", "", "external HTTPS listen address (disabled unless --tls-cert and --tls-key are also set)")
	tlsCert := fs.String("tls-cert", "", "TLS certificate path for --https-addr")
	tlsKey := fs.String("tls-key", "", "TLS private key path for --https-addr")
	metricsAddr := fs.String("metrics-addr", "", "listen address serving only /metrics, for Prometheus (empty disables it)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if (*httpsAddr == "") != (*tlsCert == "" || *tlsKey == "") {
		fmt.Fprintln(stderr, "felis api: --https-addr requires both --tls-cert and --tls-key")
		return 2
	}

	limitHeapToCgroup()
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis api: %v\n", err)
		return 1
	}
	applyGameImageEnv(&cfg.Velocity, os.Getenv)
	// felis.toml keeps the port of the first install, and the chart passes the one the proxy listens on.
	if port, err := strconv.Atoi(os.Getenv("FELIS_GAME_PORT")); err == nil && port > 0 && port <= 65535 {
		cfg.Velocity.GamePort = port
	}

	auditRetention := logAuditRetention(cfg, stdout)
	ctx := ctrl.SetupSignalHandler()

	drv, err := openThroughRotation(cfg, *cfgPath, func(url string) (*store.PostgresDriver, error) {
		return openPodStore(ctx, url, "api", stderr)
	})
	if err != nil {
		fmt.Fprintf(stderr, "felis api: open database: %v\n", err)
		return 1
	}
	defer drv.Close()

	restCfg, scheme, cl, clientset, err := newAPIK8sClients()
	if err != nil {
		fmt.Fprintf(stderr, "felis api: %v\n", err)
		return 1
	}

	metrics.SetBuildInfo("api", version)

	internalAuth, err := loadAPIInternalTokens(stderr)
	if err != nil {
		fmt.Fprintf(stderr, "felis api: internal face tokens: %v\n", err)
		return 1
	}

	mailer, smtpPassword := hostMailer(cfg.SMTP, "felis api", stderr)

	buildCfg := buildConfig(cfg)
	buildCfg.FelisImage = os.Getenv("FELIS_IMAGE")
	buildJobs := build.NewK8sJobs(cl, buildCfg)
	builder := &build.Builder{
		Store:    build.NewPGStore(drv.DB()),
		Jobs:     buildJobs,
		Config:   buildCfg,
		Outcomes: build.NewK8sOutcomes(clientset, buildCfg),
	}
	go probeBuildUserNamespaces(ctx, buildJobs, buildCfg, stderr)

	submissions := newAPISubmissions(drv.DB(), builder, cfg, stderr)

	felisImage, backupPVC := os.Getenv("FELIS_IMAGE"), os.Getenv("FELIS_BACKUP_PVC")
	worldResolver := placement.Resolve(cl, cfg.K8s.Namespace)
	distribution, err := distributionManager(cl, cfg, felisImage)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if distribution != nil {
		worldResolver = distribution.Resolve
	}
	restorer, backuper, exporter := newAPIWorldServices(cl, clientset, drv.DB(), cfg, felisImage, backupPVC, worldResolver, distribution, stderr)
	files, diskFiles, fileStage, fileBrowser := newAPIFileEditor(cl, clientset, cfg, felisImage, worldResolver, storageLeft(cl, cfg.K8s.Namespace), stderr)

	repo := api.NewPGRepo(drv.DB())
	if err := api.RegisterStorePool(drv.DB()); err != nil {
		fmt.Fprintf(stderr, "felis api: store pool metrics unavailable: %v\n", err)
	}
	if err := api.RegisterDBBackupStatus(repo); err != nil {
		fmt.Fprintf(stderr, "felis api: database backup metrics unavailable: %v\n", err)
	}

	// A malformed [archive] key keeps the defaults here; the reaper Job fails on it and names it.
	rcfg, limitsErr := reaperConfig(cfg)
	if limitsErr != nil {
		fmt.Fprintf(stderr, "felis api: %v; using the default backup limits\n", limitsErr)
		rcfg = reaper.DefaultConfig()
	}
	rcfg.WarnBefore = usableWarnings(rcfg, stderr)
	archive := &api.ArchivePolicy{Repo: repo, Host: rcfg, HostErr: limitsErr, HostAudit: auditRetention}

	serverCache, serversSynced, err := startServerCache(ctx, restCfg, scheme, cfg.K8s.Namespace, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "felis api: MinecraftServer cache: %v\n", err)
		return 1
	}
	cluster := api.NewK8sCluster(cl, cfg.K8s.Namespace).WithServerCache(serverCache, serversSynced).WithDistributed(distribution != nil, os.Getenv("FELIS_CONTROLLER_NODE"))
	cluster.DiskWorldResolver = worldResolver
	cluster.ControllerHA = os.Getenv("FELIS_CONTROLLER_HA") == "true"
	cluster.NoNetworkPolicies = os.Getenv("FELIS_NETWORK_POLICIES") == "false"
	cluster.ExtraPortsPublicIP = cmp.Or(cfg.Velocity.PublicIP, os.Getenv("FELIS_PUBLIC_ADDRESS"))
	wireDistributionBackupRecorder(distribution, archive, drv.DB(), stdout, stderr)

	jobStatus := api.NewK8sJobStatus(cl, cfg.K8s.Namespace)
	a, err := buildAPIHandler(apiBuildDeps{
		cfg: cfg, db: drv.DB(), cl: cl, clientset: clientset, restCfg: restCfg,
		repo: repo, cluster: cluster, internalAuth: internalAuth, builder: builder,
		restorer: restorer, backuper: backuper, jobStatus: jobStatus,
		files: files, fileStage: fileStage, fileBrowser: fileBrowser,
		exporter: exporter, submissions: submissions, mailer: mailer,
		smtpPassword: smtpPassword, rcfg: rcfg, archive: archive, distribution: distribution,
		internalAddr: *internalAddr,
	}, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if !reportTOTPMigration(ctx, a, "felis api", stderr) || !assignPasskeyDomain(ctx, a, repo, cfg, "felis api", stderr) {
		return 1
	}

	externalHandler := a.WrapAdminEdgeGuard(panel.Handler(a.ExternalHandler(), cfg.Server.RootDomain,
		defaultPanelHostname(cfg.Server.RootDomain, cfg.Auth.PanelHostname),
		defaultAdminHostname(cfg.Server.RootDomain, cfg.Auth.AdminHostname),
		cfg.Velocity.GamePort, cfg.Velocity.GameVersion, version, panel.Topology{Distributed: distribution != nil, ControllerHA: distribution != nil && os.Getenv("FELIS_CONTROLLER_HA") == "true", NoLobby: cfg.Velocity.LobbyImage == ""}))
	var cert tls.Certificate
	if *httpsAddr != "" {
		cert, err = newInClusterNodeControl(cl, platform.ControlNamespace(), cfg).servingCertificate(ctx, cfg, *tlsCert, *tlsKey, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "felis api: panel certificate: %v\n", err)
			return 1
		}
	}
	servers, errc := startAPIListeners(*internalAddr, cfg.Server.Listen, *httpsAddr, *metricsAddr, cert, a, externalHandler, stdout)

	if fileStage != nil {
		go every(ctx, 10*time.Minute, func() {
			if n := fileStage.Expire(); n > 0 {
				fmt.Fprintf(stderr, "felis api: dropped %d upload session(s) left idle for %s\n", n, fileedit.SessionIdle)
			}
		})
	}
	if exporter != nil {
		// A stalled export Job blocks its server's start until the Job's deadline.
		go every(ctx, time.Minute, a.ExpireExports)
	}
	go every(ctx, auditFlushInterval, a.FlushAudit)
	defer a.CloseAudit()
	loops := newAPILeaderLoops(a, cfg, drv.DB(), cl, cluster, builder, submissions, archive, repo, jobStatus, rcfg, diskFiles, backuper, distribution, stderr)
	go leadLoops(ctx, clientset, platform.ControlNamespace(), loops, stderr)

	select {
	case <-ctx.Done():
		shutdownServers(servers, apiShutdownGrace, stderr)
		a.WaitAsyncMail()
		return 0
	case err := <-errc:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "felis api: listener exited: %v\n", err)
			return 1
		}
		return 0
	}
}

func logAuditRetention(cfg *config.Config, stdout io.Writer) time.Duration {
	auditRetention, _ := cfg.Audit.RetentionPeriod()
	if auditRetention == 0 {
		fmt.Fprintln(stdout, "felis api: audit rows are kept forever ([audit] retention = \"forever\")")
	} else {
		fmt.Fprintf(stdout, "felis api: audit rows older than %d days are deleted ([audit] retention; export them first with felis db audit-export)\n", int(auditRetention/(24*time.Hour)))
	}
	return auditRetention
}

func newAPIK8sClients() (*rest.Config, *runtime.Scheme, client.Client, *kubernetes.Clientset, error) {
	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(v1alpha1.AddToScheme(scheme))
	// The typed clientset is needed for pods/log streaming, which client.Client lacks.
	restCfg, err := ctrl.GetConfig()
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("load k8s config: %w", err)
	}
	cl, err := client.New(restCfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("build k8s client: %w", err)
	}
	clientset, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("build k8s clientset: %w", err)
	}
	return restCfg, scheme, cl, clientset, nil
}

func loadAPIInternalTokens(stderr io.Writer) (api.CallerTokens, error) {
	internalAuth, err := internalCallerTokens(os.Getenv)
	if err != nil {
		return nil, err
	}
	for _, ct := range naming.CallerTokens {
		if internalAuth[api.Caller(ct.Caller)] == "" {
			fmt.Fprintf(stderr, "felis api: warning: %s unset — the internal face turns the %s caller away\n", ct.APIEnv, ct.Caller)
		}
	}
	return internalAuth, nil
}

func newAPISubmissions(db *sql.DB, builder *build.Builder, cfg *config.Config, stderr io.Writer) *submit.Manager {
	// Build Pods fetch contexts through the internal API without uploads mounts or object-store credentials.
	contextBase := cfg.Registry.UserUploadsContext
	var blobs submit.Blobs
	switch {
	case isLocalUploadsPath(contextBase):
		// ContextStore and Base share one plain path so context_ref matches the write location.
		contextBase = strings.TrimPrefix(contextBase, "file://")
		blobs = &submit.LocalContextStore{Base: contextBase}
	case strings.HasPrefix(strings.ToLower(contextBase), "s3://"):
		if s3, err := newS3UploadsStore(cfg.Registry); err != nil {
			fmt.Fprintf(stderr, "felis api: S3 user-uploads store not configured (%v) — modpack upload transport disabled (POST /api/v1/me/submissions/{id}/context returns 503)\n", err)
		} else {
			blobs = s3
		}
	default:
		fmt.Fprintf(stderr, "felis api: user-uploads context %q is neither a local path nor an s3:// base — modpack upload transport disabled (POST /api/v1/me/submissions/{id}/context returns 503)\n", contextBase)
	}
	submissions := &submit.Manager{
		Store:          submit.NewPGStore(db),
		Builds:         builder,
		Registry:       cfg.Registry.URL,
		ContextStore:   contextBase,
		ContextBaseURL: internalAPIBaseURL(),
		Blobs:          blobs,
	}
	if blobs != nil {
		submissions.Parts = &submit.PartStore{Dir: uploadPartsDir(contextBase)}
	}
	if v := cfg.Registry.UserUploadsMaxBytes; v != "" {
		if n, err := parseByteSize(v); err != nil || n <= 0 {
			fmt.Fprintf(stderr, "felis api: [registry] user_uploads_max_bytes %q is not a positive size such as 4Gi; keeping the default\n", v)
		} else {
			submissions.MaxStoredBytesTotal = n
		}
	}
	if n, err := contextMaxBytes(cfg); err != nil {
		fmt.Fprintf(stderr, "felis api: [registry] context_max_bytes %q is not a positive size such as 512Mi; keeping the default\n", cfg.Registry.ContextMaxBytes)
	} else {
		submissions.MaxContextBytes = n
	}
	return submissions
}

func newAPIWorldServices(cl client.Client, clientset *kubernetes.Clientset, db *sql.DB, cfg *config.Config, felisImage, backupPVC string, worldResolver func(context.Context, string) (placement.World, error), distribution *distributed.Manager, stderr io.Writer) (api.Restorer, api.Backuper, api.Exporter) {
	// The restore and backup executors need FELIS_IMAGE and FELIS_BACKUP_PVC; without them the endpoints return 503.
	if felisImage == "" || backupPVC == "" {
		fmt.Fprintln(stderr, "felis api: restore executor disabled (needs FELIS_IMAGE and FELIS_BACKUP_PVC) — restore endpoint returns 503")
		fmt.Fprintln(stderr, "felis api: backup executor disabled (needs FELIS_IMAGE and FELIS_BACKUP_PVC) — backup endpoint returns 503")
		fmt.Fprintln(stderr, "felis api: world export disabled (needs FELIS_IMAGE and FELIS_BACKUP_PVC) — export endpoints return 503")
		return nil, nil, nil
	}
	rcfg := restoreConfig(cfg, felisImage, backupPVC)
	rcfg.ResolveWorld, rcfg.ArchiveBytes = worldResolver, archiveBytes(db)
	var rjobs restore.Jobs = restore.NewK8sJobs(cl)
	if distribution != nil {
		rjobs = distribution
	}
	restorer := &restore.Restorer{Jobs: rjobs, Config: rcfg}

	bcfg := backupConfig(cfg, felisImage, backupPVC)
	bcfg.ResolveWorld, bcfg.WorldBytes = worldResolver, worldBytes(cl, cfg.K8s.Namespace)
	var bjobs backupjob.Jobs = backupjob.NewK8sJobs(cl)
	if distribution != nil {
		bjobs = distribution
	}
	backuper := &backupjob.Backuper{Jobs: bjobs, Config: bcfg}

	ecfg := exportConfig(cfg, felisImage, backupPVC)
	ecfg.ResolveWorld = worldResolver
	ecfg.BesideArchive = distribution != nil && distribution.HA
	exporter := worldexport.New(clientset, ecfg)
	return restorer, backuper, exporter
}

// archiveBytes is the recorded size of an archive, zero when none can be read.
func archiveBytes(db *sql.DB) func(context.Context, string) int64 {
	return func(ctx context.Context, ref string) int64 {
		var size int64
		if err := db.QueryRowContext(ctx, `SELECT COALESCE(max(size_bytes), 0) FROM world_backups WHERE backup_ref = $1`, ref).Scan(&size); err != nil {
			return 0
		}
		return size
	}
}

// worldBytes is the size of a world in its last complete disk scan, zero when it has none.
func worldBytes(cl client.Client, namespace string) func(context.Context, string) int64 {
	return func(ctx context.Context, name string) int64 {
		var ms v1alpha1.MinecraftServer
		if cl.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &ms) != nil {
			return 0
		}
		sample, ok := v1alpha1.ServerDiskSample(&ms)
		if !ok || sample.Coverage != v1alpha1.DiskCoverageComplete {
			return 0
		}
		return sample.UsedBytes
	}
}

// storageLeft is a server's storage allotment minus its last disk scan, unknown before the first successful scan.
func storageLeft(cl client.Client, namespace string) func(context.Context, string) fileedit.StorageSample {
	return func(ctx context.Context, name string) fileedit.StorageSample {
		var ms v1alpha1.MinecraftServer
		if cl.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &ms) != nil {
			return fileedit.StorageSample{}
		}
		sample, ok := v1alpha1.ServerDiskSample(&ms)
		limit := v1alpha1.DiskQuotaBytes(&ms)
		if !ok || limit <= 0 || sample.Coverage == v1alpha1.DiskCoverageNone {
			return fileedit.StorageSample{}
		}
		left := limit - sample.UsedBytes
		return fileedit.StorageSample{Left: &left, At: sample.SampledAt, Staged: sample.Staged}
	}
}

func newAPIFileEditor(
	cl client.Client, clientset *kubernetes.Clientset, cfg *config.Config, felisImage string,
	worldResolver func(context.Context, string) (placement.World, error),
	storageLeft func(context.Context, string) fileedit.StorageSample,
	stderr io.Writer,
) (api.FileEditor, *fileedit.Editor, *fileedit.Stage, *fileedit.Browser) {
	// The file editor needs only FELIS_IMAGE; the upload stage starts empty because a previous process's staged files are orphaned.
	if felisImage == "" {
		fmt.Fprintln(stderr, "felis api: file editor disabled (needs FELIS_IMAGE) — file endpoints return 503")
		return nil, nil, nil, nil
	}
	fcfg := fileEditConfig(cfg, felisImage)
	fcfg.ResolveWorld, fcfg.StorageLeft = worldResolver, storageLeft
	fileBrowser := &fileedit.Browser{BaseURL: internalAPIBaseURL()}
	runner := fileedit.NewK8sRunner(clientset)
	runner.Browser = fileBrowser
	runner.Admit = api.NewK8sCluster(cl, cfg.K8s.Namespace).CheckFileAccess
	fileStage := &fileedit.Stage{Dir: fileStagingDir()}
	if err := fileStage.Sweep(); err != nil {
		fmt.Fprintf(stderr, "felis api: %v — file uploads return 503\n", err)
		fileStage = nil
	}
	if fileStage != nil {
		fcfg.StageWrite = func(content []byte) (fileedit.UploadSource, func(), error) {
			sum := sha256.Sum256(content)
			// Editor saves are capped at fileedit.MaxWriteBytes and dropped after the write, so they share one budget.
			st, drop, err := fileStage.Put("", bytes.NewReader(content), int64(len(content)), sum[:])
			if err != nil {
				return fileedit.UploadSource{}, nil, err
			}
			return fileedit.UploadSource{
				URL:   internalAPIBaseURL() + "/api/v1/internal/file-uploads/" + st.ID,
				Token: st.Token, Size: st.Size, SHA256: st.SHA256,
			}, drop, nil
		}
	}
	diskFiles := &fileedit.Editor{
		Runner: diskAwareRunner{Runner: runner, nodes: cl, resolve: worldResolver},
		Config: fcfg,
	}
	return diskFiles, diskFiles, fileStage, fileBrowser
}

func wireDistributionBackupRecorder(distribution *distributed.Manager, archive *api.ArchivePolicy, db *sql.DB, stdout, stderr io.Writer) {
	if distribution == nil {
		return
	}
	distribution.Record = func(ctx context.Context, b distributed.Backup) error {
		limits, err := archive.Limits(ctx)
		if err != nil {
			return fmt.Errorf("the panel's backup limits are unreadable: %w", err)
		}
		keep, ret, ok := backupPolicy(b.Reason, limits)
		if !ok {
			return fmt.Errorf("unknown backup reason %s", b.Reason)
		}
		// The settings may name software that the archived world has not run with yet.
		installed := (*reaper.Software)(b.Receipt.Software)
		if installed == nil {
			var ms v1alpha1.MinecraftServer
			if err := distribution.Client.Get(ctx, client.ObjectKey{Namespace: distribution.Namespace, Name: b.Server}, &ms); err != nil {
				fmt.Fprintf(stderr, "felis api: backup %s of %s names no software: %v\n", b.ID, b.Server, err)
			}
			installed = reaper.SoftwareOf(ms.Spec.Software)
		}
		st := reaper.NewPGStore(db)
		rec := reaper.BackupRecord{
			ID: "bk-" + b.ID, ServerName: b.Server, FormerOwner: b.Owner, BackupRef: b.Receipt.Ref, SizeBytes: b.Receipt.Size, SHA256: b.Receipt.SHA256,
			SkippedEntries: b.Receipt.SkippedEntries,
			Reason:         b.Reason, TakenAt: b.TakenAt, ExpiresAt: time.Now().Add(ret), Software: installed,
		}
		if err := st.InsertBackup(ctx, rec); err != nil {
			return err
		}
		if archive.HostErr != nil {
			fmt.Fprintf(stderr, "felis api: older backups of %s are kept until felis.toml is corrected: %v\n", b.Server, archive.HostErr)
			return nil
		}
		pruneBackups(ctx, st, distribution.Archive, b.Server, b.Owner, b.Reason, keep, b.Protect, stdout, stderr)
		return nil
	}
	distribution.Damaged = func(ctx context.Context, ref string) error {
		return api.NewPGRepo(db).MarkBackupsCorrupt(ctx, []string{ref})
	}
}

type apiBuildDeps struct {
	cfg          *config.Config
	db           *sql.DB
	cl           client.Client
	clientset    *kubernetes.Clientset
	restCfg      *rest.Config
	repo         *api.PGRepo
	cluster      *api.K8sCluster
	internalAuth api.CallerTokens
	builder      *build.Builder
	restorer     api.Restorer
	backuper     api.Backuper
	jobStatus    *api.K8sJobStatus
	files        api.FileEditor
	fileStage    *fileedit.Stage
	fileBrowser  *fileedit.Browser
	exporter     api.Exporter
	submissions  *submit.Manager
	mailer       api.OTPMailer
	smtpPassword string
	rcfg         reaper.Config
	archive      *api.ArchivePolicy
	distribution *distributed.Manager
	internalAddr string
}

func buildAPIHandler(d apiBuildDeps, stderr io.Writer) (*api.API, error) {
	cfg := d.cfg
	if d.cl != nil {
		dropManagedProxyTrustInTunnelMode(&cfg.Auth)
	}
	a := &api.API{
		Version:                 version,
		NoLobby:                 cfg.Velocity.LobbyImage == "",
		LobbyImage:              cfg.Velocity.LobbyImage,
		LobbyDisabledByDefault:  !cfg.Velocity.DefaultUseLobby(),
		LobbyEULAAccepted:       cfg.Velocity.DefaultUseLobby() || os.Getenv("FELIS_LOBBY_EULA") == "true",
		DefaultMode:             cfg.Features.EffectiveMode(),
		CustomImagesByDefault:   cfg.Features.DefaultCustomImages(),
		AllowSubmissionsDefault: cfg.Features.DefaultAllowSubmissions(),
		Repo:                    d.repo,
		Cluster:                 d.cluster,
		Console:                 api.NewK8sConsole(d.cl, d.clientset, d.restCfg, cfg.K8s.Namespace),
		Usage:                   api.NewUsageSampler(d.cluster.ReadPodUsage),
		Logs:                    api.NewK8sLogStreamer(d.clientset, cfg.K8s.Namespace),
		BuildLogs:               api.NewK8sBuildLogStreamer(d.clientset, cfg.Registry.BuildNamespace),
		Internal:                d.internalAuth,
		FactorSecretKey:         deriveFactorSecretKey(),
		LegacyFactorKeys:        deriveLegacyFactorKeys(d.internalAuth),
		Builder:                 d.builder,
		Images:                  imagePinner(cfg.Registry.URL),
		Software:                &software.Resolver{HTTP: software.CatalogClient(downloadProxy()), CacheTTL: 10 * time.Minute},
		RuntimeRegistry:         cfg.Registry.URL,
		TunnelEntry:             os.Getenv("FELIS_TUNNEL_ENTRY"),
		Restorer:                d.restorer,
		Backuper:                d.backuper,
		JobStatus:               d.jobStatus,
		RestoreChains:           d.jobStatus,
		Files:                   d.files,
		FileOpJobs:              d.cluster,
		FileStage:               d.fileStage,
		FileBrowser:             d.fileBrowser,
		InternalBaseURL:         internalAPIBaseURL(),
		Exporter:                d.exporter,
		Submissions:             d.submissions,
		Mailer:                  d.mailer,
		Schedules:               d.repo,
		ClockUnsynced:           watchdog.ClockUnsynced,
		RootDomain:              cfg.Server.RootDomain,
		AdminHostname:           cfg.Auth.AdminHostname,
		PanelHostname:           cfg.Auth.PanelHostname,
		PasskeyDomain:           cfg.Auth.PasskeyDomain,
		PanelPort:               panelLinkPort(cfg.Auth),
		HostAddress:             consoleAddress(),
		WakeCooldown:            30 * time.Second,
		BackupCooldown:          d.rcfg.ManualCooldown,
		BackupStoreCap:          d.rcfg.MaxLocalBytes,
		ArchivePolicy:           d.archive,
		AuditExport: func(ctx context.Context, since, until time.Time, w io.Writer) (int, error) {
			return retention.ExportAudit(ctx, d.db, since, until, w)
		},
		SubmitCreateCooldown:        30 * time.Second,
		SubmitUploadCooldown:        15 * time.Second,
		MaxStreamsPerPrincipal:      16,
		AuthDoorLimit:               api.RateLimit{Burst: 20, PerMinute: 20},
		ClientIPHeader:              cfg.Auth.EffectiveClientIPHeader(),
		TrustedProxies:              cfg.Auth.MustTrustedProxies(),
		RequireTrustedProxyForAdmin: cfg.Auth.AccessJWTAud != "",
		MailLimit:                   api.MailRateLimit(cfg.SMTP.MaxPerHour),
		UnauthMailLimit:             api.UnauthMailRateLimit(cfg.SMTP.MaxPerHour),
	}
	if cfg.Auth.AccessJWTAud != "" && d.cl != nil && !cfg.Auth.HasNonLoopbackTrustedProxy() {
		a.TrustedPeerCheck = newCloudflaredPeerCache(d.cl, platform.ControlNamespace()).Contains
	}
	wireAdminAuth(a, cfg, d.repo, "felis api", stderr)
	if err := checkTrustedProxyConfig(cfg.Auth, a.TrustedPeerCheck != nil, "felis api"); err != nil {
		if inClusterPod() {
			return nil, err
		}
		fmt.Fprintln(stderr, "WARNING:", err)
	}
	if d.cl != nil && cfg.Auth.AccessJWTAud == "" && !cfg.Auth.DirectAccess() {
		a.TrustedPeerCheck = (&nodeProxies{cl: d.cl}).Contains
	}
	if a.ClientIPHeader != "" {
		fmt.Fprintf(stderr, "felis api: sign-in rate limit keys on the %s header\n", a.ClientIPHeader)
	} else {
		fmt.Fprintln(stderr, "felis api: sign-in rate limit keys on the TCP peer ([auth] client_ip_header unset)")
	}

	a.AuthSources = authSourcesFromConfig(cfg.AuthSources, cfg.Auth.DefaultMojang())
	defaults := authSourcesFromConfig(cfg.AuthSources, true)
	a.AuthSourceSettings = &api.AuthSourceSettings{Repo: d.repo, Defaults: defaults, DefaultMojangDisabled: !cfg.Auth.DefaultMojang()}
	a.MailSettings = &api.MailSettings{Repo: d.repo, Host: hostMailSettings(cfg.SMTP, d.smtpPassword), NewMailer: func(s mailsettings.Settings) api.OTPMailer { return s.SMTP() }}
	fmt.Fprintf(stderr, "felis api: hasJoined multiplexer active — Mojang enabled=%t + %d default third-party source(s); panel settings take precedence\n", cfg.Auth.DefaultMojang(), len(cfg.AuthSources))

	if rpID, origins := passkeyRelyingParty(cfg, setupPanelNodePort()); rpID == "" {
		fmt.Fprintln(stderr, "felis api: passkey verifier disabled (no panel host: set server.root_domain or auth.panel_hostname) — passkey endpoints return 503")
	} else if pv, err := passkey.New(rpID, "Felis", origins); err != nil {
		fmt.Fprintf(stderr, "felis api: passkey verifier disabled: %v — passkey endpoints return 503\n", err)
	} else {
		a.Passkey = pv
	}

	if d.distribution != nil {
		a.Distribution, a.WorldLoss = d.distribution, d.distribution
	}
	if d.cl != nil {
		a.FreeMemory = clusterFreeMemory(d.clientset)
		a.Usage.ReadIO = newClusterNodeIO(d.clientset, platform.ControlNamespace()).sample
		a.InstalledAt = watchdog.Cluster{Client: d.cl, ControlNamespace: platform.ControlNamespace()}.InstalledAt
		nc := newInClusterNodeControl(d.cl, platform.ControlNamespace(), d.cfg)
		nc.db, nc.dbCronJob, nc.watchdogCM = d.db, os.Getenv("FELIS_DB_BACKUP_CRONJOB"), os.Getenv("FELIS_WATCHDOG_CONFIGMAP")
		nc.offsiteCronJob = os.Getenv("FELIS_OFFSITE_CRONJOB")
		nc.noNetworkPolicies = os.Getenv("FELIS_NETWORK_POLICIES") == "false"
		nc.artifactDir = "/tmp/felis-support"
		nc.podLogs = podLogReader(d.clientset, 2000, 2<<20)
		nc.auditRestored = func(ctx context.Context, t nodecontrol.Task) error { return api.AuditRestoredTask(ctx, d.repo, t) }
		if token := os.Getenv("FELIS_OPS_TOKEN"); d.backuper != nil && token != "" {
			baseURL, err := loopbackURL(d.internalAddr)
			if err != nil {
				return nil, err
			}
			nc.worldBackup = &worldBackupRoute{baseURL: baseURL, token: token}
		}
		a.NodeControl = nc
		a.MirrorBuildTools = nc.startBuildToolsMirror
		d.cluster.NodeMaintenanceGuard = api.NodeMaintenanceGuard(a.NodeControl)
		// Reading the tasks resumes the restore or rebuild that replaced the previous pod.
		go nc.List(context.Background())
	}
	return a, nil
}

// wireAdminAuth verifies Cloudflare Access assertions when configured and gates the admin face on its edge check.
func wireAdminAuth(a *api.API, cfg *config.Config, repo api.Repo, prog string, stderr io.Writer) {
	if cfg.Auth.AccessTeamDomain != "" && cfg.Auth.HasExplicitAccessAUD() {
		a.AdminAccessVerifier = api.NewCloudflareAccessVerifier(cfg.Auth.AccessTeamDomain, cfg.Auth.AccessJWTAud)
	} else if cfg.Auth.HasExplicitAccessAUD() {
		fmt.Fprintf(stderr, "%s: warning: [auth] access_jwt_aud is set without [auth] access_team_domain — origin does not verify Cf-Access-Jwt-Assertion signatures\n", prog)
	}
	a.External = api.SessionAuth{
		Repo:           repo,
		RootDomain:     cfg.Server.RootDomain,
		PanelHostname:  cfg.Auth.PanelHostname,
		AdminHostname:  cfg.Auth.AdminHostname,
		AdminEdgeCheck: a.AdminEdgeAllowed,
	}
}

func checkTrustedProxyConfig(auth config.AuthConfig, hasPeerCheck bool, prog string) error {
	if auth.EffectiveClientIPHeader() == "" || hasPeerCheck || auth.HasNonLoopbackTrustedProxy() {
		return nil
	}
	return fmt.Errorf("%s: [auth] client_ip_header %q is set without non-loopback [auth] trusted_proxies; non-loopback reverse proxies fall back to a shared rate-limit bucket", prog, auth.EffectiveClientIPHeader())
}

func startAPIListeners(internalAddr, externalAddr, httpsAddr, metricsAddr string, cert tls.Certificate, a *api.API, externalHandler http.Handler, stdout io.Writer) ([]*http.Server, chan error) {
	internalSrv := newAPIServer(internalAddr, a.InternalHandler())
	externalSrv := newAPIServer(externalAddr, externalHandler)
	errc := make(chan error, 4)
	go func() { errc <- internalSrv.ListenAndServe() }()
	go func() { errc <- externalSrv.ListenAndServe() }()

	servers := []*http.Server{internalSrv, externalSrv}
	addrs := fmt.Sprintf("internal=%s external=%s", internalAddr, externalAddr)
	if httpsAddr != "" {
		httpsSrv := newAPIServer(httpsAddr, externalHandler)
		httpsSrv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
		go func() { errc <- httpsSrv.ListenAndServeTLS("", "") }()
		servers = append(servers, httpsSrv)
		addrs += " https=" + httpsAddr
	}
	if metricsAddr != "" {
		metricsSrv := newAPIServer(metricsAddr, api.MetricsHandler())
		go func() { errc <- metricsSrv.ListenAndServe() }()
		servers = append(servers, metricsSrv)
		addrs += " metrics=" + metricsAddr
	}
	fmt.Fprintf(stdout, "felis api: %s\n", addrs)
	for _, srv := range servers {
		srv.RegisterOnShutdown(a.CloseStreams)
	}
	return servers, errc
}

func newAPILeaderLoops(a *api.API, cfg *config.Config, db *sql.DB, cl client.Client, cluster *api.K8sCluster, builder *build.Builder, submissions *submit.Manager, archive *api.ArchivePolicy, repo *api.PGRepo, jobStatus *api.K8sJobStatus, rcfg reaper.Config, diskFiles *fileedit.Editor, backuper api.Backuper, distribution *distributed.Manager, stderr io.Writer) func(context.Context) {
	// These loops run only in the felis-api instance holding the lease (leadLoops).
	return func(ctx context.Context) {
		loop := func(interval time.Duration, name string, run func(context.Context) error) {
			go every(ctx, interval, func() {
				if err := run(ctx); err != nil {
					fmt.Fprintf(stderr, "felis api: %s: %v\n", name, err)
				}
			})
		}
		if nc, ok := a.NodeControl.(*inClusterNodeControl); ok {
			// The proxy hands players the panel port, so that port is put back before keepPlayerEntry reads it.
			if err := nc.keepPanelSettings(ctx); err != nil {
				fmt.Fprintf(stderr, "felis api: panel settings: %v\n", err)
			}
			loop(time.Minute, "panel settings", nc.keepPanelSettings)
			loop(time.Minute, "tunnel after an upgrade", nc.refreshTunnel)
			loop(time.Minute, "unfinished settings change", nc.settleChanges)
		}
		go keepPlayerEntry(ctx, cl, cfg, stderr)
		go keepServersRecorded(ctx, cl, db, cfg.K8s.Namespace, stderr)
		go sampleUsage(ctx, a, stderr)
		loop(time.Minute, "player activity", func(ctx context.Context) error { return recordPlayed(ctx, cluster, repo) })
		loop(time.Minute, "server sizes", (&api.SizeSweep{Cluster: cluster, Repo: repo}).Run)
		loop(time.Minute, "lobby switch", a.SettleLobbySwitch)
		loop(time.Minute, "game ports open to programs", a.SyncProgramAccess)
		loop(time.Minute, "CronJob dates", func(ctx context.Context) error {
			return releaseCronJobs(ctx, cl, []string{platform.ControlNamespace(), cmp.Or(cfg.K8s.Namespace, platform.DefaultMinecraftNamespace)}, stderr)
		})
		if diskFiles != nil {
			go newDiskSampler(cluster, diskFiles, a, stderr).run(ctx)
			loop(15*time.Second, "background file operations", a.SettleFileOps)
			loop(15*time.Second, "tags of the mods", (&api.ModTagSweep{Cluster: cluster, Files: diskFiles, Changes: a.FileChanges, Repo: repo}).Run)
		}
		loop(15*time.Second, "build reconcile", func(ctx context.Context) error {
			_, err := builder.SyncAll(ctx)
			return err
		})
		loop(time.Minute, "approved submissions", submissions.StartApproved)
		loop(5*time.Second, "restore chains", a.SettleRestoreChains)
		loop(5*time.Second, "finished restores", a.RecordRestores)
		loop(5*time.Second, "damaged backups", func(ctx context.Context) error {
			refs, err := jobStatus.CorruptBackupRefs(ctx)
			if err != nil || len(refs) == 0 {
				return err
			}
			return repo.MarkBackupsCorrupt(ctx, refs)
		})
		loop(2*time.Second, "live backups", a.SettleLiveBackups)
		loop(time.Minute, "jobs that never started", func(ctx context.Context) error { return jobStatus.EndUnstartedJobs(ctx, time.Now()) })
		loop(15*time.Second, "scheduled tasks", a.RunSchedules)
		loop(15*time.Second, "lifecycle mail", a.NotifyServerEvents)
		loop(15*time.Second, "mail about failed tasks", a.MailFailedTasks)
		if backuper != nil {
			scheduler := &api.BackupScheduler{API: a, Store: repo, Jobs: jobStatus, Every: rcfg.ScheduledEvery}
			loop(2*time.Minute, "scheduled backups", scheduler.Tick)
		} else {
			fmt.Fprintln(stderr, "felis api: scheduled backups off (needs the backup executor)")
		}
		if pruner := registryPruner(cfg, builder.Store, cluster, stderr); pruner != nil {
			go pruner.Loop(ctx, registryPruneInterval)
		}
		go reapRejectedContexts(ctx, submissions, stderr)
		go retention.Loop(ctx, db, func(ctx context.Context) retention.Policy {
			return retention.Policy{Audit: archive.Audit(ctx)}
		}, retentionInterval, slog.Default())
		if distribution != nil {
			go reconcileDistribution(ctx, distribution, stderr)
			loop(30*time.Second, "failover", a.FailoverTick)
		}
	}
}

const (
	apiReadHeaderTimeout = 10 * time.Second // header phase only, so SSE streams are unaffected (Slowloris guard)
	apiIdleTimeout       = 120 * time.Second
	apiShutdownGrace     = 20 * time.Second // listener drain after SIGTERM; the pod gets 30s before SIGKILL
	auditFlushInterval   = 10 * time.Second
)

func shutdownServers(servers []*http.Server, grace time.Duration, stderr io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	var wg sync.WaitGroup
	for _, srv := range servers {
		wg.Go(func() {
			if err := srv.Shutdown(ctx); err != nil {
				fmt.Fprintf(stderr, "felis api: shutdown %s: %v\n", srv.Addr, err)
			}
		})
	}
	wg.Wait()
}

// newAPIServer leaves the read and write timeouts unset because the faces stream SSE for the life of a client.
func newAPIServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: apiReadHeaderTimeout,
		IdleTimeout:       apiIdleTimeout,
	}
}

func buildConfig(cfg *config.Config) build.Config {
	nodeSelector, tolerations := platform.ControllerPlacement(
		os.Getenv("FELIS_CONTROLLER_NODE"),
		os.Getenv("FELIS_DISTRIBUTED") == "true",
		os.Getenv("FELIS_CONTROLLER_HA") == "true",
	)
	return build.Config{
		Namespace:             cfg.Registry.BuildNamespace,
		RegistryURL:           cfg.Registry.URL,
		BuildKitImage:         cfg.Registry.BuildKitImage,
		BuildKitRootlessImage: cfg.Registry.BuildKitRootlessImage,
		TrivyImage:            cfg.Registry.TrivyImage,
		CPULimit:              cfg.Registry.BuildCPULimit,
		MemLimit:              cfg.Registry.BuildMemLimit,
		DiskLimit:             cfg.Registry.BuildDiskLimit,
		UserNamespaces:        cfg.Registry.BuildUserNamespaces,
		UserNamespacesProbe:   new(atomic.Pointer[bool]),
		RuntimeClass:          cfg.Registry.BuildRuntimeClass,
		MaxConcurrent:         cfg.Registry.MaxConcurrentBuilds,
		TrivyDBRepository:     cfg.Registry.TrivyDBRepository,
		TrivyJavaDBRepository: cfg.Registry.TrivyJavaDBRepository,
		ScanFailOn:            cfg.Registry.ScanFailOn,
		ScanFailUnfixed:       cfg.Registry.ScanFailUnfixed,
		ScanAccept:            cfg.Registry.ScanAccept,
		ContextOrigin:         internalAPIBaseURL(),
		NodeSelector:          nodeSelector,
		Tolerations:           tolerations,
		RegistryBuildToken:    os.Getenv(platform.RegistryBuildTokenEnv),
	}
}

// probeBuildUserNamespaces settles build_user_namespaces = "auto" with one hostUsers: false probe pod; builds stay queued until it stores a verdict.
func probeBuildUserNamespaces(ctx context.Context, jobs *build.K8sJobs, cfg build.Config, stderr io.Writer) {
	if mode := cfg.UserNamespaces; mode != "" && mode != build.UserNamespacesAuto {
		return
	}
	if cfg.FelisImage == "" {
		cfg.UserNamespacesProbe.Store(new(false))
		fmt.Fprintln(stderr, "felis api: FELIS_IMAGE unset — builds use rootless BuildKit")
		return
	}
	for withoutPod := 0; ; {
		ok, err := jobs.ProbeUserNamespaces(ctx, cfg.FelisImage)
		if errors.Is(err, build.ErrProbeWithoutPod) {
			withoutPod++
		} else {
			withoutPod = 0
		}
		if err == nil || withoutPod == usernsProbesWithoutPod {
			cfg.UserNamespacesProbe.Store(&ok)
			reportUserNamespaces(ok, stderr)
			return
		}
		if ctx.Err() != nil {
			return
		}
		fmt.Fprintf(stderr, "felis api: builds stay queued, the user namespace probe runs again in %s: %v\n", usernsProbeRetry, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(usernsProbeRetry):
		}
	}
}

const (
	usernsProbeRetry = time.Minute
	// usernsProbesWithoutPod consecutive probes whose Job makes no pod count as a refusal by the cluster.
	usernsProbesWithoutPod = 3
)

func reportUserNamespaces(supported bool, stderr io.Writer) {
	if supported {
		fmt.Fprintln(stderr, "felis api: build pods run in a user namespace (hostUsers: false)")
		return
	}
	fmt.Fprintln(stderr, "felis api: builds use rootless BuildKit: this node cannot start a pod with hostUsers: false")
}

// deriveFactorSecretKey loads only the dedicated factor key, never a rotatable service token; without it TOTP enrollment is refused.
func deriveFactorSecretKey() []byte {
	for _, s := range []string{strings.TrimSpace(os.Getenv("FELIS_FACTOR_KEY")), readFactorKeyFile()} {
		if len(s) >= 32 {
			return authfactor.DeriveKey([]byte(s))
		}
	}
	return nil
}

// readFactorKeyFile returns "" when this host or pod has no factor key file.
func readFactorKeyFile() string {
	raw, err := os.ReadFile(cmp.Or(strings.TrimSpace(os.Getenv("FELIS_FACTOR_KEY_FILE")), "/etc/felis/factor.key"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// reportTOTPMigration moves legacy TOTP secrets onto the factor key and names the users whose secrets no key opens.
func reportTOTPMigration(ctx context.Context, a *api.API, prog string, stderr io.Writer) bool {
	migrated, unreadable, err := a.MigrateLegacyTOTPSecrets(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "%s: totp factor key migration failed: %v\n", prog, err)
		return false
	}
	if migrated > 0 {
		fmt.Fprintf(stderr, "%s: re-encrypted %d legacy TOTP secret(s) onto dedicated factor key\n", prog, migrated)
	}
	if len(unreadable) > 0 {
		fmt.Fprintf(stderr, "%s: the TOTP secrets of user(s) %s do not open with this host's factor key; they sign in another way and enroll their authenticator app again\n", prog, strings.Join(unreadable, ", "))
	}
	return true
}

// assignPasskeyDomain records the current domain on passkeys that predate the domain column.
func assignPasskeyDomain(ctx context.Context, a *api.API, repo *api.PGRepo, cfg *config.Config, prog string, stderr io.Writer) bool {
	if a.Passkey == nil {
		return true
	}
	domain, _ := passkeyRelyingParty(cfg, 0)
	if err := repo.AssignPasskeyDomain(ctx, domain); err != nil {
		fmt.Fprintf(stderr, "%s: record the passkey domain: %v\n", prog, err)
		return false
	}
	return true
}

// deriveLegacyFactorKeys returns the decrypt-only keys that let startup re-encrypt TOTP rows sealed with old service tokens.
func deriveLegacyFactorKeys(tokens api.CallerTokens) [][]byte {
	var keys [][]byte
	for _, caller := range []api.Caller{api.CallerOps, api.CallerVelocity} {
		if s := strings.TrimSpace(tokens[caller]); len(s) >= 32 {
			keys = append(keys, authfactor.DeriveKey([]byte(s)))
		}
	}
	return keys
}

func internalAPIBaseURL() string {
	if base := os.Getenv(naming.EnvAPIBaseURL); base != "" {
		return base
	}
	return platform.InternalAPIBaseURL(platform.ControlNamespace())
}

var uploadsSchemeRE = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*://`)

func isLocalUploadsPath(base string) bool {
	if strings.HasPrefix(base, "file://") {
		return true
	}
	return !uploadsSchemeRE.MatchString(base)
}

func newS3UploadsStore(reg config.RegistryConfig) (submit.Blobs, error) {
	accessRef, secretRef := reg.S3.AccessKeyRef, reg.S3.SecretKeyRef
	if accessRef == "" {
		accessRef = platform.UploadsS3AccessKeyEnv
	}
	if secretRef == "" {
		secretRef = platform.UploadsS3SecretKeyEnv
	}
	accessKey, secretKey := os.Getenv(accessRef), os.Getenv(secretRef)
	if accessKey == "" || secretKey == "" {
		return nil, fmt.Errorf("credentials env %s/%s are empty", accessRef, secretRef)
	}
	return submit.NewS3ContextStore(submit.S3StoreConfig{
		Base:      reg.UserUploadsContext,
		Endpoint:  reg.S3.Endpoint,
		Region:    reg.S3.Region,
		AccessKey: accessKey,
		SecretKey: secretKey,
	})
}

// restoreConfig needs BackupRoot equal to [archive] local_path because tarLocal refs are absolute.
func restoreConfig(cfg *config.Config, image, backupPVC string) restore.Config {
	return restore.Config{
		Namespace:    cfg.K8s.Namespace,
		Image:        image,
		BackupPVC:    backupPVC,
		ArchiveStore: cfg.Archive.Store,
		BackupRoot:   cfg.Archive.LocalPath,
	}
}

func backupConfig(cfg *config.Config, image, backupPVC string) backupjob.Config {
	return backupjob.Config{
		Namespace:  cfg.K8s.Namespace,
		Image:      image,
		BackupPVC:  backupPVC,
		BackupRoot: cfg.Archive.LocalPath,
	}
}

func exportConfig(cfg *config.Config, image, backupPVC string) worldexport.Config {
	return worldexport.Config{
		Namespace:  cfg.K8s.Namespace,
		Image:      image,
		BackupPVC:  backupPVC,
		BackupRoot: cfg.Archive.LocalPath,
	}
}

func fileEditConfig(cfg *config.Config, image string) fileedit.Config {
	return fileedit.Config{
		Namespace:  cfg.K8s.Namespace,
		Image:      image,
		RunAsUser:  1000,
		RunAsGroup: 1000,
	}
}

// every calls fn once per interval until ctx ends.
func every(ctx context.Context, interval time.Duration, fn func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}

func reapRejectedContexts(ctx context.Context, m *submit.Manager, stderr io.Writer) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		n, err := m.ReapRejected(ctx, submit.RejectedContextRetention)
		if err != nil {
			fmt.Fprintf(stderr, "felis api: reap rejected uploads: %v\n", err)
		}
		if n > 0 {
			fmt.Fprintf(stderr, "felis api: deleted the uploaded contexts of %d rejected submission(s)\n", n)
		}
		n, err = m.ReapStaleParts(submit.StalePartRetention)
		if err != nil {
			fmt.Fprintf(stderr, "felis api: reap abandoned uploads: %v\n", err)
		}
		if n > 0 {
			fmt.Fprintf(stderr, "felis api: deleted %d abandoned chunked upload(s)\n", n)
		}
		n, err = m.ReapStaleCopies(submit.StalePartRetention)
		if err != nil {
			fmt.Fprintf(stderr, "felis api: reap interrupted uploads: %v\n", err)
		}
		if n > 0 {
			fmt.Fprintf(stderr, "felis api: deleted %d interrupted upload(s)\n", n)
		}
		if err := m.ReapRemoved(ctx); err != nil {
			fmt.Fprintf(stderr, "felis api: reap the uploads of removed submissions: %v\n", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

const retentionInterval = 6 * time.Hour

const registryPruneInterval = 6 * time.Hour

func registryPruner(cfg *config.Config, store imageRefStore, servers serverLister, stderr io.Writer) *registryprune.Pruner {
	if cfg.Registry.URL == "" {
		return nil
	}
	token := os.Getenv(platform.RegistryPruneTokenEnv)
	if token == "" {
		fmt.Fprintf(stderr, "felis api: registry pruner disabled (%s unset) — images nothing uses are never deleted from the registry\n", platform.RegistryPruneTokenEnv)
		return nil
	}
	static := append([]string{os.Getenv("FELIS_IMAGE")}, buildConfig(cfg).ToolRefs()...)
	return &registryprune.Pruner{
		Registry: &registryprune.Client{Endpoint: "http://" + cfg.Registry.URL, Token: token},
		Host:     cfg.Registry.URL,
		Refs: func(ctx context.Context) ([]string, error) {
			return inUseImageRefs(ctx, store, servers, static)
		},
		Log: slog.New(slog.NewTextHandler(stderr, nil)),
	}
}

type imageRefStore interface {
	ListImages(ctx context.Context) ([]build.Image, error)
	ListUnfinishedBuilds(ctx context.Context) ([]build.Build, error)
}

type serverLister interface {
	ListServers(ctx context.Context) ([]api.ServerInfo, error)
	PodImages(ctx context.Context) ([]string, error)
}

// Include running Pods' images; any failed source aborts pruning rather than returning partial references.
func inUseImageRefs(ctx context.Context, store imageRefStore, servers serverLister, static []string) ([]string, error) {
	refs := append([]string(nil), static...)
	images, err := store.ListImages(ctx)
	if err != nil {
		return nil, fmt.Errorf("image whitelist: %w", err)
	}
	for _, img := range images {
		refs = append(refs, img.ImageRef)
	}
	srvs, err := servers.ListServers(ctx)
	if err != nil {
		return nil, fmt.Errorf("servers: %w", err)
	}
	for _, s := range srvs {
		refs = append(refs, s.Image)
	}
	podImages, err := servers.PodImages(ctx)
	if err != nil {
		return nil, fmt.Errorf("game pods: %w", err)
	}
	refs = append(refs, podImages...)
	builds, err := store.ListUnfinishedBuilds(ctx)
	if err != nil {
		return nil, fmt.Errorf("running builds: %w", err)
	}
	for _, b := range builds {
		refs = append(refs, b.ImageRef)
	}
	return refs, nil
}

func imagePinner(registry string) api.ImagePinner {
	if registry == "" {
		return nil
	}
	external := &imagepush.Source{Client: &http.Client{Transport: &http.Transport{
		Proxy:       http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{Control: netguard.RefuseLinkLocal}).DialContext,
	}}}
	return imagepin.Resolver{Registry: registry, External: external.Resolve}
}

func internalCallerTokens(getenv func(string) string) (api.CallerTokens, error) {
	tokens := map[api.Caller]string{}
	for _, ct := range naming.CallerTokens {
		tokens[api.Caller(ct.Caller)] = strings.TrimSpace(getenv(ct.APIEnv))
	}
	return api.NewCallerTokens(tokens)
}

// hostMailer is the relay [smtp] names, or nil when there is none, so code-mailing endpoints answer 503 mail_unavailable until one is saved in the panel.
func hostMailer(c config.SMTPConfig, prog string, stderr io.Writer) (api.OTPMailer, string) {
	if c.Host == "" {
		fmt.Fprintf(stderr, "%s: no [smtp] in felis.toml — email codes go through the relay saved in the panel (Platform settings → Mail delivery); while there is none, email sign-in and verification answer 503 mail_unavailable\n", prog)
		return nil, ""
	}
	passRef := c.PasswordRef
	if passRef == "" {
		passRef = platform.SMTPPasswordEnv
	}
	password := os.Getenv(passRef)
	if c.Username != "" && password == "" {
		fmt.Fprintf(stderr, "%s: warning: [smtp] username is set but credentials env %s is empty — OTP sends will fail AUTH\n", prog, passRef)
	}
	if !c.TLSRequired() {
		fmt.Fprintf(stderr, "%s: warning: [smtp] %s may be sent codes without TLS (require_tls off or a relay on this host)\n", prog, c.Host)
	}
	return smtpRelay(c, password), password
}

// smtpRelay builds the [smtp] relay with the TLS posture from config.SMTPConfig.TLSRequired; shared by api, reaper and watchdog.
func smtpRelay(c config.SMTPConfig, password string) *mail.SMTP {
	return &mail.SMTP{
		Host:       c.Host,
		Port:       c.Port,
		From:       c.From,
		Username:   c.Username,
		Password:   password,
		RequireTLS: c.TLSRequired(),
	}
}

// startServerCache returns without waiting; reads block until the first list, and /readyz stays not-ready until then.
func startServerCache(ctx context.Context, cfg *rest.Config, scheme *runtime.Scheme, namespace string, stderr io.Writer) (cache.Cache, func() bool, error) {
	c, err := cache.New(cfg, cache.Options{
		Scheme:                      scheme,
		DefaultNamespaces:           map[string]cache.Config{namespace: {}},
		DefaultTransform:            cache.TransformStripManagedFields(),
		ReaderFailOnMissingInformer: true,
	})
	if err != nil {
		return nil, nil, err
	}
	if err := c.IndexField(ctx, &v1alpha1.MinecraftServer{}, api.SubdomainIndex, api.SubdomainOf); err != nil {
		return nil, nil, fmt.Errorf("index %s: %w", api.SubdomainIndex, err)
	}
	inf, err := c.GetInformer(ctx, &v1alpha1.MinecraftServer{})
	if err != nil {
		return nil, nil, err
	}
	go func() {
		if err := c.Start(ctx); err != nil {
			fmt.Fprintf(stderr, "felis api: MinecraftServer cache stopped: %v\n", err)
		}
	}()
	return c, inf.HasSynced, nil
}

// uploadPartsDir is where chunked uploads are staged: beside a local store's contexts, else the uploads volume, else /tmp.
func uploadPartsDir(contextBase string) string {
	if isLocalUploadsPath(contextBase) {
		return filepath.Join(strings.TrimPrefix(contextBase, "file://"), ".parts")
	}
	if fi, err := os.Stat(platform.UploadsLocalPath); err == nil && fi.IsDir() {
		return filepath.Join(platform.UploadsLocalPath, ".parts")
	}
	return filepath.Join(os.TempDir(), "felis-upload-parts")
}

func fileStagingDir() string {
	if fi, err := os.Stat(platform.UploadsLocalPath); err == nil && fi.IsDir() {
		return filepath.Join(platform.UploadsLocalPath, ".file-staging")
	}
	return filepath.Join(os.TempDir(), "felis-file-staging")
}

// contextMaxBytes resolves [registry] context_max_bytes; 0 keeps the submit package default (1 GiB).
func contextMaxBytes(cfg *config.Config) (int64, error) {
	v := cfg.Registry.ContextMaxBytes
	if v == "" {
		return 0, nil
	}
	n, err := parseByteSize(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("not a positive size: %q", v)
	}
	return n, nil
}

func hostMailSettings(c config.SMTPConfig, password string) *mailsettings.Settings {
	if c.Host == "" {
		return nil
	}
	return &mailsettings.Settings{Host: c.Host, Port: c.Port, From: c.From, Username: c.Username, Password: password, RequireTLS: c.TLSRequired(), MaxPerHour: c.MaxPerHour}
}
