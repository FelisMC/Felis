package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	neturl "net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/offsite"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/retention"
	"github.com/jackc/pgx/v5/pgconn"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const dbUsage = `usage:
  felis db backup  [-config path] [-dir dir] [-label daily|manual|...] [-keep n] [-state-dir dir]
                   [-no-servers] [-metrics-file path] [-skip-unreachable]
  felis db restore [-config path] [-dir dir] [-yes] [-force] [-no-safety-backup] [-recover] <bundle>
  felis db restore-cluster [-config path] [-dir dir] -task id <bundle>
  felis db verify  [-dir dir] [-restorable] <bundle>
  felis db delete  [-dir dir] [-config path -record] <bundle>
  felis db list    [-dir dir]
  felis db check   [-dir dir] [-max-age 26h]
  felis db audit-export [-config path] [-since date] [-until date] [-out file]

On the controller host, "sudo felis db recover" lists the backups and replaces a damaged database with one of them.
`

// defaultKeep is the bundles kept per label; manual bundles are never pruned.
var defaultKeep = map[string]int{
	dbbackup.LabelDaily:      14,
	dbbackup.LabelPreMigrate: 10,
	dbbackup.LabelPreRestore: 5,
	dbbackup.LabelOffsite:    1,
}

// bundlesToKeep is how many of label's bundles are kept when -keep is not given; the panel sets the daily count in felis.toml.
func bundlesToKeep(db config.DatabaseConfig, label string) int {
	if label == dbbackup.LabelDaily && db.BackupKeep > 0 {
		return db.BackupKeep
	}
	return defaultKeep[label]
}

func cmdDB(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, dbUsage)
		return 2
	}
	if wantsHelp(args) {
		fmt.Fprint(stdout, dbUsage)
		return 0
	}
	verb, rest := args[0], args[1:]
	fs := flag.NewFlagSet("db "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, dbUsage) }
	dir := fs.String("dir", dbbackup.DefaultDir, "bundle directory")
	switch verb {
	case "backup":
		return dbBackup(fs, dir, rest, stdout, stderr)
	case "restore":
		return dbRestore(fs, dir, rest, stdout, stderr)
	case "restore-cluster":
		return dbRestoreCluster(fs, dir, rest, stdout, stderr)
	case "verify":
		return dbVerify(fs, dir, rest, stdout, stderr)
	case "delete":
		return dbDelete(fs, dir, rest, stdout, stderr)
	case "list":
		return dbList(fs, dir, rest, stdout, stderr)
	case "check":
		return dbCheck(fs, dir, rest, stdout, stderr)
	case "audit-export":
		return dbAuditExport(fs, rest, stdout, stderr)
	}
	fmt.Fprintf(stderr, "felis db: unknown verb %q\n%s", verb, dbUsage)
	return 2
}

// wantsHelp reports a help flag anywhere in args, or the verb help.
func wantsHelp(args []string) bool {
	return args[0] == "help" || slices.ContainsFunc(args, func(a string) bool {
		return a == "-h" || a == "--h" || a == "-help" || a == "--help"
	})
}

// parseWithArg accepts flags on either side of one positional argument and returns that argument.
func parseWithArg(fs *flag.FlagSet, args []string) (string, bool) {
	if err := fs.Parse(args); err != nil {
		return "", false
	}
	if fs.NArg() == 0 {
		return "", true
	}
	arg := fs.Arg(0)
	if err := fs.Parse(fs.Args()[1:]); err != nil {
		return "", false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(fs.Output(), "felis db: unexpected argument %q\n", fs.Arg(0))
		return "", false
	}
	return arg, true
}

func dbDatabaseURL(path string) (string, error) {
	db, err := dbDatabase(path)
	return db.URL, err
}

func dbDatabase(path string) (config.DatabaseConfig, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return config.DatabaseConfig{}, err
	}
	return cfg.Database, nil
}

// Use PostgreSQL tools in the configured Deployment, otherwise local PATH and the database URL.
func dbTools(db config.DatabaseConfig) (dbbackup.Tools, error) {
	if db.Deployment == "" {
		return dbbackup.Tools{}, nil
	}
	ns, name, _ := strings.Cut(db.Deployment, "/")
	u, err := neturl.Parse(db.URL)
	if err != nil || u.User == nil || u.User.Username() == "" || strings.TrimPrefix(u.Path, "/") == "" {
		return dbbackup.Tools{}, errors.New("[database] url must name the role and the database to run the tools in the database's pod")
	}
	return dbbackup.Tools{
		Exec: []string{"k3s", "kubectl", "exec", "-i", "-n", ns, "deploy/" + name, "-c", platform.PostgresContainer, "--"},
		Conn: fmt.Sprintf("host=%s port=%d dbname=%s user=%s connect_timeout=15",
			platform.PostgresSocketDir, platform.PostgresPort,
			libpqQuote(strings.TrimPrefix(u.Path, "/")), libpqQuote(u.User.Username())),
	}, nil
}

// waitForDatabase waits for the first connection of tools that dial the database over the network.
func waitForDatabase(ctx context.Context, db config.DatabaseConfig, prog string, stderr io.Writer) error {
	if db.Deployment != "" {
		return nil
	}
	drv, err := dialPodStore(ctx, db.URL, prog, stderr)
	if err != nil {
		return err
	}
	return drv.Close()
}

// downDBWaits one-minute waits stay inside the five minutes Helm gives the pre-upgrade Job.
const downDBWaits = 3

// databaseUnreachable is false for a server that answered and refused the connection.
func databaseUnreachable(err error) bool {
	var connect *pgconn.ConnectError
	var refused *pgconn.PgError
	return errors.As(err, &connect) && !errors.As(err, &refused)
}

// libpqQuote renders v as a single-quoted libpq connection-string value.
func libpqQuote(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}

func dbBackup(fs *flag.FlagSet, dir *string, args []string, stdout, stderr io.Writer) int {
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml")
	label := fs.String("label", dbbackup.LabelManual, "bundle label; daily/pre-migrate/pre-restore bundles are pruned, manual ones never")
	keep := fs.Int("keep", -1, "bundles of this label to keep (default: daily 14, pre-migrate 10, pre-restore 5, offsite 1, manual all)")
	stateDir := fs.String("state-dir", dbbackup.DefaultStateDir, `host state directory to bundle ("" for none)`)
	noServers := fs.Bool("no-servers", false, "leave the MinecraftServer objects out of the bundle")
	metrics := fs.String("metrics-file", "", "node-exporter textfile to rewrite on success (e.g. /var/lib/node_exporter/textfile_collector/felis_db_backup.prom)")
	skipUnreachable := fs.Bool("skip-unreachable", false, "succeed without a bundle when nothing answers at the database's address for three minutes")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprint(stderr, dbUsage)
		return 2
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis db backup: %v\n", err)
		return 1
	}
	db := cfg.Database
	tools, err := dbTools(db)
	if err != nil {
		fmt.Fprintf(stderr, "felis db backup: %v\n", err)
		return 1
	}
	if *keep < 0 {
		*keep = bundlesToKeep(db, *label)
	}
	o := dbbackup.BackupOptions{
		DatabaseURL: db.URL, Tools: tools, Dir: *dir, Label: *label, Keep: *keep,
		StateDir: *stateDir, Version: version, Log: stderr,
		MetricsFile: *metrics, Record: true,
	}
	if !*noServers {
		o.ExportServers = serverExport(cfg.K8s.Namespace)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	err = waitForDatabase(ctx, db, "db backup", stderr)
	for wait := 1; *skipUnreachable && databaseUnreachable(err) && wait < downDBWaits; wait++ {
		err = waitForDatabase(ctx, db, "db backup", stderr)
	}
	if err != nil {
		fmt.Fprintf(stderr, "felis db backup: %v\n", err)
		if *skipUnreachable && databaseUnreachable(err) {
			fmt.Fprintln(stderr, "felis db backup: nothing answers at the database's address, so no bundle was written")
			return 0
		}
		return 1
	}
	path, err := dbbackup.Backup(ctx, o)
	if errors.Is(err, dbbackup.ErrServersMissing) {
		// Return failure for incomplete server exports while preserving the usable database bundle.
		fmt.Fprintf(stdout, "felis db backup: wrote %s\n", path)
		fmt.Fprintf(stderr, "felis db backup: %v\n  a restore from %s brings back the database but no servers; check `sudo k3s kubectl get minecraftservers -A`, then run `felis db backup` again\n", err, filepath.Base(path))
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "felis db backup: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "felis db backup: wrote %s\n", path)
	return 0
}

// resolveBundle accepts a path, or a bare bundle name looked up in dir.
func resolveBundle(dir, arg string) string {
	if strings.ContainsRune(arg, os.PathSeparator) {
		return arg
	}
	if _, err := os.Stat(arg); err == nil {
		return arg
	}
	return filepath.Join(dir, arg)
}

// findBundle resolves arg and explains a bare name whose directory this Pod does not mount.
func findBundle(dir, arg string) (string, error) {
	bundle := resolveBundle(dir, arg)
	if bundle == arg {
		return bundle, nil
	}
	return bundle, requireBundleDir(dir)
}

func dbRestore(fs *flag.FlagSet, dir *string, args []string, stdout, stderr io.Writer) int {
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml")
	yes := fs.Bool("yes", false, "replace the database's contents (required)")
	force := fs.Bool("force", false, "restore even while other clients are connected")
	noSafety := fs.Bool("no-safety-backup", false, "skip the bundle of the current database taken first")
	stateDir := fs.String("state-dir", dbbackup.DefaultStateDir, "host state directory for the safety bundle")
	intoEmpty := fs.Bool("recover", false, "restore into the empty database that took the place of a damaged one (used by the host's felis db recover)")
	arg, ok := parseWithArg(fs, args)
	if !ok {
		return 2
	}
	if arg == "" {
		fmt.Fprint(stderr, dbUsage)
		return 2
	}
	bundle, err := findBundle(*dir, arg)
	if err != nil {
		fmt.Fprintf(stderr, "felis db restore: %v\n", err)
		return 1
	}
	m, err := dbbackup.Verify(bundle)
	if err != nil {
		fmt.Fprintf(stderr, "felis db restore: %v\n", err)
		return 1
	}
	if !*yes {
		fmt.Fprintf(stderr, "felis db restore: this replaces every table in the felis database with %s (%s, taken %s, schema %d, holding %s).\n",
			filepath.Base(bundle), m.Label, m.CreatedAt.Format(time.RFC3339), m.SchemaVersion, m.Counts.String())
		fmt.Fprintln(stderr, "Scale felis-api and felis-operator to 0 first, then re-run with -yes.")
		return 2
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis db restore: %v\n", err)
		return 1
	}
	db := cfg.Database
	tools, err := dbTools(db)
	if err != nil {
		fmt.Fprintf(stderr, "felis db restore: %v\n", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Minute)
	defer cancel()
	opts := dbbackup.RestoreOptions{
		DatabaseURL: db.URL, Tools: tools, Bundle: bundle, Dir: *dir, Force: *force || *intoEmpty, SkipSafetyBackup: *noSafety || *intoEmpty,
		Safety: dbbackup.BackupOptions{Keep: defaultKeep[dbbackup.LabelPreRestore], StateDir: *stateDir,
			Version: version, ExportServers: serverExport(cfg.K8s.Namespace)},
		Log: stderr,
	}
	if *intoEmpty {
		opts.Reconcile = dbbackup.ReconcileInstall
		if err := waitForDatabase(ctx, db, "db restore", stderr); err != nil {
			fmt.Fprintf(stderr, "felis db restore: %v\n", err)
			return 1
		}
	}
	_, safety, err := dbbackup.Restore(ctx, opts)
	if err != nil {
		fmt.Fprintf(stderr, "felis db restore: %v\n", err)
		if errors.Is(err, dbbackup.ErrClientsConnected) {
			fmt.Fprintf(stderr, "  sudo k3s kubectl -n %s scale deployment felis-api felis-operator --replicas=0\n", platform.ControlNamespace())
		}
		if errors.Is(err, dbbackup.ErrSafetyBackup) {
			fmt.Fprintln(stderr, "  nothing was restored; add -no-safety-backup to restore without a safety backup")
		}
		return 1
	}
	fmt.Fprintf(stdout, "felis db restore: restored %s (schema %d)\n", filepath.Base(bundle), m.SchemaVersion)
	if *intoEmpty {
		return 0
	}
	if safety != "" {
		fmt.Fprintf(stdout, "  the database as it was before is in %s\n", safety)
	}
	// Apply newer migrations after restore unless rolling back to the bundle's original release.
	fmt.Fprintf(stdout, "  next: felis migrate up -config %s (skip it when rolling back to felis %s, which wrote this bundle)\n", *cfgPath, orUnknown(m.FelisVersion))
	fmt.Fprintf(stdout, "        sudo k3s kubectl -n %s scale deployment felis-api felis-operator --replicas=1\n", platform.ControlNamespace())
	return 0
}

func dbVerify(fs *flag.FlagSet, dir *string, args []string, stdout, stderr io.Writer) int {
	restorable := fs.Bool("restorable", false, "also fail for a bundle of a newer Felis, which this one cannot restore")
	arg, ok := parseWithArg(fs, args)
	if !ok {
		return 2
	}
	if arg == "" {
		fmt.Fprint(stderr, dbUsage)
		return 2
	}
	bundle, err := findBundle(*dir, arg)
	if err != nil {
		fmt.Fprintf(stderr, "felis db verify: %v\n", err)
		return 1
	}
	m, err := dbbackup.Verify(bundle)
	if err != nil {
		fmt.Fprintf(stderr, "felis db verify: %v\n", err)
		return 1
	}
	printVerifiedBundle(stdout, filepath.Base(bundle), m)
	if !*restorable {
		return 0
	}
	if err := dbbackup.CheckSchema(m); err != nil {
		fmt.Fprintf(stderr, "felis db verify: %v\n", err)
		return 1
	}
	return 0
}

func printVerifiedBundle(w io.Writer, name string, m dbbackup.Manifest) {
	fmt.Fprintf(w, "%s: ok\n  taken   %s (%s)\n  felis   %s\n  schema  %d\n  holds   %s\n  %s\n",
		name, m.CreatedAt.Format(time.RFC3339), m.Label, orUnknown(m.FelisVersion), m.SchemaVersion,
		m.Counts.String(), orUnknown(m.PGDumpVersion))
	for _, f := range m.Files {
		if f.Link != "" {
			fmt.Fprintf(w, "  %-40s -> %s\n", f.Name, f.Link)
			continue
		}
		fmt.Fprintf(w, "  %-40s %d bytes\n", f.Name, f.Size)
	}
	if m.ServersError != "" {
		fmt.Fprintf(w, "  (no MinecraftServer objects: %s)\n", m.ServersError)
	}
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// requireBundleDir tells a directory this Pod does not mount from one that holds no backups.
func requireBundleDir(dir string) error {
	_, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s does not exist here: the backups are on the felis-backups volume, which only the backup Jobs mount.\n"+
			"The panel lists and restores them under Maintenance & Backups → Backups.\n"+
			"If the database is damaged and the panel does not open, run on the host: sudo felis db recover", dir)
	}
	return err
}

func dbList(fs *flag.FlagSet, dir *string, args []string, stdout, stderr io.Writer) int {
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := requireBundleDir(*dir); err != nil {
		fmt.Fprintf(stderr, "felis db list: %v\n", err)
		return 1
	}
	all, err := dbbackup.List(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "felis db list: %v\n", err)
		return 1
	}
	if len(all) == 0 {
		fmt.Fprintf(stdout, "no database backups in %s\n", *dir)
		return 0
	}
	now := time.Now()
	for _, b := range all {
		fmt.Fprintf(stdout, "%-50s %-12s %10s  %s ago\n", b.Name, b.Label, offsite.HumanBytes(b.Size), dbbackup.Age(now.Sub(b.Created)))
	}
	return 0
}

// dbAuditExport writes audit rows as JSON lines, so an install can keep them past [audit] retention.
func dbAuditExport(fs *flag.FlagSet, args []string, stdout, stderr io.Writer) int {
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml")
	sinceFlag := fs.String("since", "", "first day (or RFC 3339 instant) to export, inclusive; empty starts at the oldest row")
	untilFlag := fs.String("until", "", "day (or RFC 3339 instant) to stop before, exclusive; empty runs to the newest row")
	out := fs.String("out", "", "file to write (created 0600, never overwritten); empty writes to stdout")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprint(stderr, dbUsage)
		return 2
	}
	since, err := parseExportBound(*sinceFlag)
	if err != nil {
		fmt.Fprintf(stderr, "felis db audit-export: -since: %v\n", err)
		return 2
	}
	until, err := parseExportBound(*untilFlag)
	if err != nil {
		fmt.Fprintf(stderr, "felis db audit-export: -until: %v\n", err)
		return 2
	}
	if !since.IsZero() && !until.IsZero() && !until.After(since) {
		fmt.Fprintf(stderr, "felis db audit-export: -until %s is not after -since %s\n", *untilFlag, *sinceFlag)
		return 2
	}
	url, err := dbDatabaseURL(*cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "felis db audit-export: %v\n", err)
		return 1
	}
	var w io.Writer = stallWriter{stdout, 10 * time.Minute}
	var f *os.File
	if *out != "" {
		if f, err = os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err != nil {
			fmt.Fprintf(stderr, "felis db audit-export: %v\n", err)
			return 1
		}
		w = f
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	n, err := exportAudit(ctx, url, since, until, w)
	if f != nil {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil && f != nil {
		os.Remove(*out)
		fmt.Fprintf(stderr, "felis db audit-export: %v (the incomplete %s was removed)\n", err, *out)
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "felis db audit-export: %v (%d rows written)\n", err, n)
		return 1
	}
	fmt.Fprintf(stderr, "felis db audit-export: %d audit rows written\n", n)
	return 0
}

// stallWriter ends the process when one write takes longer than limit.
type stallWriter struct {
	w     io.Writer
	limit time.Duration
}

func (s stallWriter) Write(p []byte) (int, error) {
	t := time.AfterFunc(s.limit, func() { os.Exit(1) })
	defer t.Stop()
	return s.w.Write(p)
}

func exportAudit(ctx context.Context, url string, since, until time.Time, w io.Writer) (int, error) {
	drv, err := openStore(ctx, url)
	if err != nil {
		return 0, fmt.Errorf("open database: %w", err)
	}
	defer drv.Close()
	return retention.ExportAudit(ctx, drv.DB(), since, until, w)
}

// parseExportBound reads a day (midnight UTC) or an RFC 3339 instant; empty is an open bound.
func parseExportBound(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.DateOnly, v); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("%q is neither a day (2026-01-31) nor an RFC 3339 instant (2026-01-31T12:00:00Z)", v)
}

// dbCheck exits 1 when the newest daily bundle is missing or older than -max-age.
func dbCheck(fs *flag.FlagSet, dir *string, args []string, stdout, stderr io.Writer) int {
	maxAge := fs.Duration("max-age", dbbackup.StaleAfter, "oldest acceptable newest daily bundle")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := requireBundleDir(*dir); err != nil {
		fmt.Fprintf(stderr, "felis db check: %v\n", err)
		return 1
	}
	b, err := dbbackup.Check(*dir, *maxAge, time.Now())
	if err != nil {
		fmt.Fprintf(stderr, "felis db check: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "felis db check: ok, newest daily backup %s (%s ago)\n", b.Name, dbbackup.Age(time.Since(b.Created)))
	return 0
}

// A backup waits out a cluster that is briefly away, such as an apiserver restart, before its bundle goes without the MinecraftServer objects.
const (
	serverExportTries = 3
	serverExportRetry = 10 * time.Second
)

// serverExport is dbbackup's ExportServers: the MinecraftServer objects of ns, tried serverExportTries times.
func serverExport(ns string) func(context.Context) ([]byte, error) {
	return func(ctx context.Context) ([]byte, error) {
		for try := 1; ; try++ {
			out, err := listMinecraftServers(ctx, ns)
			if err == nil {
				return out, nil
			}
			if try == serverExportTries || waitCtx(ctx, serverExportRetry) != nil {
				return nil, fmt.Errorf("%w (tried %d times)", err, try)
			}
		}
	}
}

func listMinecraftServers(ctx context.Context, ns string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cl, err := buildSystemServerClient()
	if err != nil {
		return nil, err
	}
	var list unstructured.UnstructuredList
	list.SetGroupVersionKind(v1alpha1.GroupVersion.WithKind("MinecraftServerList"))
	if err := cl.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("list minecraftservers in %s: %w", ns, err)
	}
	raw, err := list.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return cleanServerList(raw)
}

// cleanServerList drops status and the server-assigned metadata, so the list can be applied again.
func cleanServerList(raw []byte) ([]byte, error) {
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("parse MinecraftServer list: %w", err)
	}
	for _, it := range list.Items {
		delete(it, "status")
		if md, ok := it["metadata"].(map[string]any); ok {
			for _, k := range []string{"resourceVersion", "uid", "creationTimestamp", "generation", "managedFields", "selfLink"} {
				delete(md, k)
			}
		}
	}
	if list.Items == nil {
		list.Items = []map[string]any{}
	}
	return json.MarshalIndent(map[string]any{"apiVersion": "v1", "kind": "List", "items": list.Items}, "", "  ")
}

// dbDelete refuses the newest bundle, the latest restore point.
func dbDelete(fs *flag.FlagSet, dir *string, args []string, stdout, stderr io.Writer) int {
	cfgPath := fs.String("config", "/etc/felis/felis.toml", "path to felis.toml")
	record := fs.Bool("record", false, "refresh the list of backups the panel reads from the database")
	arg, ok := parseWithArg(fs, args)
	if !ok {
		return 2
	}
	if arg == "" {
		fmt.Fprint(stderr, dbUsage)
		return 2
	}
	if err := requireBundleDir(*dir); err != nil {
		fmt.Fprintf(stderr, "felis db delete: %v\n", err)
		return 1
	}
	err := dbbackup.Delete(*dir, arg)
	gone := *record && errors.Is(err, dbbackup.ErrNoBundle)
	if err != nil && !gone {
		fmt.Fprintf(stderr, "felis db delete: %v\n", err)
		return 1
	}
	if gone {
		fmt.Fprintf(stdout, "%s was already gone from %s\n", arg, *dir)
	} else {
		fmt.Fprintf(stdout, "deleted %s from %s\n", arg, *dir)
	}
	if !*record {
		return 0
	}
	if err := recordNewestBackup(*cfgPath, *dir, stderr); err != nil {
		fmt.Fprintf(stderr, "felis db delete: refresh the panel's list of backups: %v\n", err)
		return 1
	}
	return 0
}

func recordNewestBackup(cfgPath, dir string, stderr io.Writer) error {
	db, err := dbDatabase(cfgPath)
	if err != nil {
		return err
	}
	tools, err := dbTools(db)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := waitForDatabase(ctx, db, "db delete", stderr); err != nil {
		return err
	}
	return dbbackup.RecordNewest(ctx, db.URL, tools, dir)
}
