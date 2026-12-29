package main

import (
	"archive/tar"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"felis.lolicon.best/internal/api"
	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/backup"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/distributed"
	"felis.lolicon.best/internal/maintenance"
	"felis.lolicon.best/internal/store"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Persist restore steps for retry; domain and tunnel migration remain operator actions.

const restoreStateFile = "state.json"

// The steps, in order.
const (
	stepFetchDB       = "fetch_db"
	stepImages        = "images"
	stepUploads       = "uploads"
	stepDatabase      = "database"
	stepOldWorlds     = "old_worlds"
	stepStart         = "start"
	stepServers       = "servers"
	stepWorlds        = "worlds"
	stepRestoreWorlds = "restore_worlds"
	stepTakeOver      = "take_over"
)

const (
	// restoredOlder stands for the backup of a server whose remaining backups are all older than its last restore.
	restoredOlder = "older"
	// keptWorld stands for the backup of a server that was used since an earlier run brought it back.
	keptWorld = "kept"
)

// restoreState is the progress record.
type restoreState struct {
	Task   string          `json:"task,omitempty"` // the panel task that worked on the rebuild last
	Bucket string          `json:"bucket,omitempty"`
	Bundle string          `json:"bundle,omitempty"`
	Done   map[string]bool `json:"done"`
	// Replacing is the task that began to replace the database.
	Replacing string `json:"replacing,omitempty"`
	// WorldOwners maps each server to the owner of its world on this host, until the worlds of servers that changed hands are removed.
	WorldOwners map[string]string `json:"world_owners,omitempty"`
	// Incomplete maps a done fetch to its report of the copies that are missing or damaged in the bucket.
	Incomplete map[string]string `json:"incomplete,omitempty"`
	// Restored maps each server to the backup it came back from ("none" without one), and Failed to why it did not.
	Servers  []string          `json:"servers,omitempty"`
	Restored map[string]string `json:"restored,omitempty"`
	Failed   map[string]string `json:"failed,omitempty"`
	// LeftAt is when a run first ended after it replaced the database.
	LeftAt time.Time `json:"left_at,omitzero"`
}

func newRestoreState() *restoreState {
	return &restoreState{Done: map[string]bool{}, Incomplete: map[string]string{}, Restored: map[string]string{}, Failed: map[string]string{}}
}

func loadRestoreState(dir string) (*restoreState, error) {
	st := newRestoreState()
	raw, err := os.ReadFile(filepath.Join(dir, restoreStateFile))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, fmt.Errorf("the progress record %s does not parse: %w", filepath.Join(dir, restoreStateFile), err)
	}
	if st.Done == nil {
		st.Done = map[string]bool{}
	}
	if st.Incomplete == nil {
		st.Incomplete = map[string]string{}
	}
	if st.Restored == nil {
		st.Restored = map[string]string{}
	}
	if st.Failed == nil {
		st.Failed = map[string]string{}
	}
	// Servers are only brought back on a started platform, also where the record does not name the start.
	st.Done[stepStart] = st.Done[stepStart] || st.Done[stepServers]
	return st, nil
}

func (st *restoreState) save(dir string) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, restoreStateFile+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, restoreStateFile))
}

// leave records the end of an unfinished run, from which on people can use the servers it brought back.
func (st *restoreState) leave(dir string) error {
	if !st.Done[stepDatabase] || !st.LeftAt.IsZero() {
		return nil
	}
	st.LeftAt = time.Now()
	return st.save(dir)
}

type restoreOptions struct {
	dir      string
	task     string
	bucket   string // the bucket's endpoint, name and prefix
	bundle   string // a bundle name, or "" for the newest
	takeOver bool
	force    bool
}

// startsOver reports whether o asks for a new rebuild; a retried pod of the recorded task never does.
func (st *restoreState) startsOver(o restoreOptions) bool {
	if st.Task == o.task {
		return false
	}
	if st.Bucket != "" && st.Bucket != o.bucket {
		return true
	}
	worldsBack := st.Done[stepRestoreWorlds]
	finished := len(st.Incomplete) == 0 && (st.Done[stepTakeOver] || worldsBack && !o.takeOver)
	otherBundle := o.bundle != "" && o.bundle != st.Bundle
	return finished || o.force && (worldsBack || otherBundle)
}

// admitRebuild settles whether the recorded rebuild goes on or a new one starts, and refuses to replace servers unless o forces it.
func admitRebuild(ctx context.Context, r *clusterRestoreRunner, o restoreOptions, st *restoreState) error {
	over := st.startsOver(o)
	if !over && st.Task != o.task && st.Done[stepDatabase] {
		var err error
		if over, err = replacesRestoredBundle(ctx, r, o, st); err != nil {
			return err
		}
	}
	if over {
		owners := st.WorldOwners
		*st = *newRestoreState()
		st.WorldOwners = owners
	}
	// A retried pod may find the servers its predecessor restored.
	if !st.Done[stepDatabase] && !o.force && st.Replacing != o.task {
		n, err := r.serverCount(ctx)
		if err != nil {
			return fmt.Errorf("read this install's database: %w", err)
		}
		if n > 0 {
			return fmt.Errorf("this install already holds %d servers, which a rebuild replaces; turn on \"Overwrite existing servers\" to replace them", n)
		}
	}
	if st.Task == o.task {
		return nil
	}
	for name := range st.Incomplete {
		delete(st.Done, name)
	}
	clear(st.Incomplete)
	if !st.Done[stepDatabase] {
		delete(st.Done, stepFetchDB)
	}
	// The registry cleanup removes images that no server uses, so those of an earlier task may be gone.
	if !st.Done[stepServers] {
		delete(st.Done, stepImages)
	}
	st.Task, st.Bucket = o.task, o.bucket
	return st.save(o.dir)
}

// replacesRestoredBundle reports whether a new task drops the bundle the database was restored from for a newer one, which takes o.force.
func replacesRestoredBundle(ctx context.Context, r *clusterRestoreRunner, o restoreOptions, st *restoreState) (bool, error) {
	if o.bundle == st.Bundle {
		return false, nil
	}
	if o.bundle != "" {
		return false, fmt.Errorf("the database was already restored from %s; turn on \"Overwrite existing servers\" to start over from %s", st.Bundle, o.bundle)
	}
	newest, err := r.newestBundle(ctx)
	if err != nil {
		fmt.Fprintf(r.stdout, "felis restore-host: the bucket's newest database backup is unknown, so the rebuild goes on from %s: %v\n", st.Bundle, err)
		return false, nil
	}
	newestAt, _, _ := dbbackup.ParseBundleName(newest)
	restoredAt, _, _ := dbbackup.ParseBundleName(st.Bundle)
	if !newestAt.After(restoredAt) || o.force {
		return newestAt.After(restoredAt), nil
	}
	return false, fmt.Errorf("the database was already restored from %s, and the bucket now holds the newer %s; "+
		"enter %s as the database backup to go on from it, or turn on \"Overwrite existing servers\" to start over from the newest", st.Bundle, newest, st.Bundle)
}

// runRestoreHost runs every step not yet done, recording each.
func runRestoreHost(ctx context.Context, r *clusterRestoreRunner, o restoreOptions, st *restoreState, stdout io.Writer) error {
	if err := admitRebuild(ctx, r, o, st); err != nil {
		return err
	}
	step := func(name, title string, do func() error) error {
		if st.Done[name] {
			fmt.Fprintf(stdout, "felis restore-host: %s: done earlier\n", title)
			return nil
		}
		fmt.Fprintf(stdout, "felis restore-host: %s\n", title)
		if err := do(); err != nil {
			return fmt.Errorf("%s: %w", title, err)
		}
		st.Done[name] = true
		return st.save(o.dir)
	}
	fetch := func(name, title, verb string, args ...string) error {
		return step(name, title, func() error {
			missing, err := r.fetch(ctx, verb, args...)
			if missing != "" {
				st.Incomplete[name] = missing
			}
			return err
		})
	}
	if err := fetchRebuildBundle(ctx, r, o, st); err != nil {
		return err
	}
	bundle := filepath.Join(o.dir, st.Bundle)
	if err := fetch(stepImages, "pushing the user images back into the registry", "fetch-images", "-bundle", st.Bundle); err != nil {
		return err
	}
	if err := fetch(stepUploads, "putting the submission uploads back", "fetch-uploads", "-bundle", st.Bundle); err != nil {
		return err
	}
	if err := step(stepDatabase, "restoring the database", func() error {
		noted := st.WorldOwners
		st.Replacing = o.task
		if err := st.noteWorldOwners(ctx, r); err != nil {
			return err
		}
		if err := st.save(o.dir); err != nil {
			return err
		}
		if err := r.restoreDatabase(ctx, bundle); err != nil {
			// Servers can change hands before the next run, which reads the owners again.
			st.WorldOwners = noted
			return errors.Join(err, st.save(o.dir))
		}
		return nil
	}); err != nil {
		return err
	}
	if err := step(stepOldWorlds, "removing the worlds of servers that changed hands", func() error {
		now, err := r.worldOwners(ctx)
		if err != nil {
			return fmt.Errorf("read the owners in the restored database: %w", err)
		}
		if err := r.removeForeignWorlds(ctx, st.WorldOwners, now); err != nil {
			return err
		}
		st.WorldOwners = nil
		return nil
	}); err != nil {
		return err
	}
	if err := step(stepStart, "starting the platform on the restored database", func() error {
		return r.startPlatform(ctx, bundle)
	}); err != nil {
		return err
	}
	if err := step(stepServers, "bringing the servers back", func() error {
		return restoreMinecraftServers(ctx, r, bundle, st)
	}); err != nil {
		return err
	}
	if err := fetch(stepWorlds, "fetching the world archives from the bucket", "fetch-worlds"); err != nil {
		return err
	}
	if err := step(stepRestoreWorlds, "restoring each server's newest backup", func() error {
		return restoreAllServerWorlds(ctx, r, o.dir, st, stdout)
	}); err != nil {
		return err
	}
	if o.takeOver {
		if err := step(stepTakeOver, "making this host the one that writes the bucket", func() error {
			return r.felis(ctx, stdout, "offsite", "take-over", "-yes")
		}); err != nil {
			return err
		}
	}
	if len(st.Incomplete) > 0 {
		return fmt.Errorf("everything was brought back except copies that are missing or damaged in the bucket; the log lists them. "+
			"To fetch them again, start the rebuild with %s as the database backup", st.Bundle)
	}
	return nil
}

// noteWorldOwners records whose worlds this host holds; what an unfinished run recorded stays, since the database may be replaced already.
func (st *restoreState) noteWorldOwners(ctx context.Context, r *clusterRestoreRunner) error {
	owners, err := r.worldOwners(ctx)
	if errors.Is(err, errDatabaseDown) {
		return err
	}
	if err != nil {
		fmt.Fprintf(r.stdout, "the owners of this host's servers are unknown, so a server without a backup of its present owner keeps the world it has here: %v\n", err)
		return nil
	}
	maps.Copy(owners, st.WorldOwners)
	st.WorldOwners = owners
	return nil
}

// foreignWorlds names the servers that belong to another owner now than their worlds did before.
func foreignWorlds(before, now map[string]string) []string {
	var names []string
	for name, owner := range before {
		present, known := now[name]
		if known && present != owner && present != dbbackup.Unclaimable {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// fetchRebuildBundle brings the wanted bundle into o.dir and checks it while nothing is replaced yet.
func fetchRebuildBundle(ctx context.Context, r *clusterRestoreRunner, o restoreOptions, st *restoreState) error {
	if st.Done[stepServers] {
		return nil
	}
	name, err := wantedBundle(ctx, r, o, st)
	if err != nil {
		return fmt.Errorf("choosing the newest database bundle: %w", err)
	}
	bundle := filepath.Join(o.dir, name)
	if _, err := os.Stat(bundle); err != nil || !st.Done[stepFetchDB] {
		fmt.Fprintf(r.stdout, "felis restore-host: fetching the database bundle %s from the bucket\n", name)
		if err := r.felis(ctx, r.stdout, "offsite", "fetch-db", "-dir", o.dir, name); err != nil {
			return fmt.Errorf("fetching the database bundle %s: %w", name, err)
		}
	}
	if !st.Done[stepDatabase] {
		if err := checkRebuildBundle(bundle, name == o.bundle); err != nil {
			return err
		}
	}
	if name != st.Bundle {
		delete(st.Done, stepImages)
		delete(st.Done, stepUploads)
	}
	st.Bundle, st.Done[stepFetchDB] = name, true
	return st.save(o.dir)
}

func wantedBundle(ctx context.Context, r *clusterRestoreRunner, o restoreOptions, st *restoreState) (string, error) {
	if st.Done[stepFetchDB] {
		return st.Bundle, nil
	}
	if o.bundle != "" {
		return o.bundle, nil
	}
	return r.newestBundle(ctx)
}

// checkRebuildBundle refuses a bundle this Felis cannot start with, and one without its servers' definitions unless it was named.
func checkRebuildBundle(bundle string, named bool) error {
	f, err := os.Open(bundle)
	if err != nil {
		return err
	}
	defer f.Close()
	m, err := dbbackup.ReadManifest(f)
	if err != nil {
		return err
	}
	if err := dbbackup.CheckSchema(m); err != nil {
		return err
	}
	if named || m.HasServers() || m.Counts != nil && m.Counts.Servers == 0 {
		return nil
	}
	return fmt.Errorf("the newest bundle %[1]s holds no server definitions, so a rebuild from it brings no server back; nothing was replaced. "+
		"Enter a database backup that holds them (List bucket contents on the off-site copy card marks those without), "+
		"or enter %[1]s to restore its database alone and create each server again under its old name", filepath.Base(bundle))
}

func restoreMinecraftServers(ctx context.Context, r *clusterRestoreRunner, bundle string, st *restoreState) error {
	raw, err := bundleEntry(bundle, dbbackup.ServersEntry)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(r.stdout, "the bundle holds no server definitions; create each server again under its old name in the Web panel and restore its backup there")
		return nil
	}
	if err != nil {
		return err
	}
	list, names, err := restorableServers(raw)
	if err != nil {
		return err
	}
	st.Servers = names
	if len(names) == 0 {
		return nil
	}
	return r.applyServers(ctx, list)
}

// worldStopWindow covers the start of felis-operator and the grace period of a server that -force stops.
const worldStopWindow = 10 * time.Minute

func restoreAllServerWorlds(ctx context.Context, r *clusterRestoreRunner, dir string, st *restoreState, stdout io.Writer) error {
	stoppedBy := time.Now().Add(worldStopWindow)
	for _, name := range st.Servers {
		if _, done := st.Restored[name]; done {
			continue
		}
		id, err := r.restoreWorld(ctx, name, st.LeftAt, stoppedBy)
		if err != nil {
			st.Failed[name] = err.Error()
			fmt.Fprintf(stdout, "  %s: %v\n", name, err)
		} else {
			delete(st.Failed, name)
			if id == "" {
				id = "none"
			}
			st.Restored[name] = id
			fmt.Fprintf(stdout, "  %s: %s\n", name, worldOutcome(id))
		}
		if err := st.save(dir); err != nil {
			return err
		}
	}
	if len(st.Failed) > 0 {
		return fmt.Errorf("%d servers could not be restored; start the rebuild again on the off-site copy card to retry them, and restore an older backup on the page of a server that keeps failing", len(st.Failed))
	}
	return nil
}

func worldOutcome(id string) string {
	switch id {
	case "none":
		return "no backup of its present owner was recorded, so its world starts empty; the platform Owner can restore any backup of an earlier owner in the Web panel"
	case restoredOlder:
		return "the backup its world was restored from is gone, so its world starts empty; restore one of its older backups in the Web panel"
	case keptWorld:
		return "it was played, changed or handed over since the rebuild first ended, so its world stays as it is; to replace that world, restore a backup on its page in the Web panel"
	}
	return "world restored from backup " + id
}

func bundleEntry(bundle, name string) ([]byte, error) {
	f, err := os.Open(bundle)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s holds no %s: %w", filepath.Base(bundle), name, fs.ErrNotExist)
		}
		if err != nil {
			return nil, err
		}
		if h.Name == name {
			return io.ReadAll(io.LimitReader(tr, 64<<20))
		}
	}
}

// Restore user servers stopped, without old node placement, claims, locks, or mail marks.
func restorableServers(raw []byte) ([]byte, []string, error) {
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, nil, fmt.Errorf("parse the bundle's servers: %w", err)
	}
	var kept []map[string]any
	var names []string
	for _, it := range list.Items {
		md, _ := it["metadata"].(map[string]any)
		if md == nil {
			continue
		}
		if labels, _ := md["labels"].(map[string]any); labels != nil && labels[v1alpha1.LabelSystemRole] != nil {
			continue
		}
		if ann, _ := md["annotations"].(map[string]any); ann != nil {
			for _, k := range []string{maintenance.Annotation, distributed.MigrationAnnotation, v1alpha1.AnnotationLiveBackup, v1alpha1.AnnotationRestart, v1alpha1.AnnotationRestartNotice, v1alpha1.AnnotationStartRetry, api.AnnotationEventsMailed} {
				delete(ann, k)
			}
		}
		spec, _ := it["spec"].(map[string]any)
		if spec == nil {
			spec = map[string]any{}
			it["spec"] = spec
		}
		spec["desiredState"] = string(v1alpha1.DesiredStopped)
		delete(spec, "nodeName")
		if storage, _ := spec["storage"].(map[string]any); storage != nil {
			delete(storage, "claimName")
		}
		name, _ := md["name"].(string)
		if name == "" {
			continue
		}
		names = append(names, name)
		kept = append(kept, it)
	}
	if kept == nil {
		kept = []map[string]any{}
	}
	out, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": kept})
	return out, names, err
}

func cmdRestoreHost(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("restore-host", flag.ContinueOnError)
	fs.SetOutput(stderr)
	yes := fs.Bool("yes", false, "rebuild; without it the steps are printed and nothing changes")
	bundle := fs.String("bundle", "", "a bundle `name` instead of the newest (List bucket contents on the off-site copy card shows them)")
	takeOver := fs.Bool("take-over", false, "make this host the one that writes the bucket once the rebuild is done (skip it on a rehearsal machine)")
	force := fs.Bool("force", false, "restore over an install that already holds servers")
	dir := fs.String("dir", clusterRestoreDir, "where the bundle and the progress record are kept")
	cfgPath := fs.String("config", defaultSetupConfigPath, "path to felis.toml")
	cluster := fs.Bool("cluster", false, "run as the panel's rebuild Job, keeping the progress on the database backup volume")
	taskID := fs.String("task", "", "the panel task to record the outcome in")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if !*yes {
		fmt.Fprintln(stdout, "felis restore-host rebuilds this install from its off-site copy:")
		for _, s := range []string{
			"fetch the newest database bundle from the bucket (or -bundle <name>)",
			"push the user images back into the registry and put the submission uploads back",
			"restore the database over this fresh install's and migrate it",
			"remove the worlds on this host whose servers belong to another owner in that database",
			"bring the user servers back, stopped",
			"fetch the world archives and restore each server's newest backup",
			"with -take-over, make this host the one that writes the bucket",
		} {
			fmt.Fprintf(stdout, "  - %s\n", s)
		}
		fmt.Fprintln(stdout, "Start it on the off-site copy card of the Web panel, which also holds the bucket and its key.")
		return 0
	}
	if !*cluster || *taskID == "" {
		fmt.Fprintln(stderr, "felis restore-host: a rebuild runs as the panel's task (-cluster -task <id>); start it on the Web panel's off-site copy card")
		return 2
	}
	return restoreHostCluster(*cfgPath, restoreOptions{dir: *dir, task: *taskID, bundle: *bundle, takeOver: *takeOver, force: *force}, stdout, stderr)
}

// printRestoreSummary says what came back and what is left to the operator, in the panel's terms.
func printRestoreSummary(w io.Writer, st *restoreState, rootDomain string) {
	fmt.Fprintf(w, "\nfelis restore-host: bundle %s\n", orUnknown(st.Bundle))
	for _, part := range []struct{ step, title string }{
		{stepImages, "user images"}, {stepUploads, "submission uploads"}, {stepWorlds, "world archives"},
	} {
		if missing := st.Incomplete[part.step]; missing != "" {
			fmt.Fprintf(w, "  %s: copies are missing or damaged in the bucket\n    %s\n", part.title, strings.ReplaceAll(missing, "\n", "\n    "))
		}
	}
	fmt.Fprintf(w, "  servers brought back: %d\n", len(st.Servers))
	for _, name := range st.Servers {
		switch {
		case st.Restored[name] != "":
			fmt.Fprintf(w, "    %s: %s\n", name, worldOutcome(st.Restored[name]))
		case st.Failed[name] != "":
			fmt.Fprintf(w, "    %s: not restored: %s\n", name, st.Failed[name])
		default:
			fmt.Fprintf(w, "    %s: not restored yet\n", name)
		}
	}
	fmt.Fprintln(w, "  Left to do by hand (https://docs.felismc.com/en/operations/offsite#rebuild-checks):")
	fmt.Fprintf(w, "    - the install answers at %s; point your own domain here and change the domain in the Web panel (Platform settings), or keep this address (passkeys registered on the old address stop working; users sign in with an email code and add a new one)\n", rootDomain)
	fmt.Fprintln(w, "    - reconnect Cloudflare Tunnel in the Web panel (Platform settings → Access & security) if the old host served the panel through one")
	fmt.Fprintln(w, "    - the lobby server is the one this installation created; put back the files and settings the old host's lobby had")
	if !st.Done[stepTakeOver] {
		fmt.Fprintln(w, "    - when this install is to replace the old one for good: take the bucket over on the Web panel's off-site copy card")
	}
}

var errDatabaseDown = errors.New("the database cannot be reached")

func askDatabase(ctx context.Context, url string, ask func(context.Context, *sql.DB) error) error {
	ctx, cancel := context.WithTimeout(ctx, podStoreWindow+10*time.Second)
	defer cancel()
	drv, err := store.OpenRetrying(ctx, url, podStoreWindow, podDBInterval, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", errDatabaseDown, err)
	}
	defer drv.Close()
	return ask(ctx, drv.DB())
}

var errServerNotStopped = errors.New("felis-operator has not stopped the server yet")

// notStarted reports that the API has certainly not begun the restore, so that asking again cannot start a second one.
func notStarted(err error) bool {
	var conn *net.OpError
	return errors.Is(err, errServerNotStopped) || errors.As(err, &conn) && conn.Op == "dial"
}

// restoreServerWorld returns what requestWorldRestore does once the restore is over, and gives the server until stoppedBy to stop.
func restoreServerWorld(ctx context.Context, cl client.Client, base, token, namespace, server string, unlessUsedSince, stoppedBy time.Time) (string, error) {
	id, started, err := requestWorldRestore(ctx, base, token, server, unlessUsedSince)
	for notStarted(err) && time.Now().Before(stoppedBy) {
		if err := waitCtx(ctx, 3*time.Second); err != nil {
			return "", err
		}
		id, started, err = requestWorldRestore(ctx, base, token, server, unlessUsedSince)
	}
	if err != nil || !started {
		return id, err
	}
	return id, waitRestoreJob(ctx, cl, namespace, server)
}

// requestWorldRestore returns the id of the backup the world comes from, restoredOlder, keptWorld, or "" when the server has none, and whether a restore Job was started.
func requestWorldRestore(ctx context.Context, base, token, server string, unlessUsedSince time.Time) (id string, started bool, err error) {
	target := base + "/api/v1/internal/servers/" + server + "/restore"
	if !unlessUsedSince.IsZero() {
		target += "?unless_used_since=" + unlessUsedSince.UTC().Format(time.RFC3339)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	var body struct {
		BackupID string `json:"backup_id"`
		Error    struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	decErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
	switch {
	case resp.StatusCode == http.StatusNotFound && decErr == nil && body.Error.Code == "no_backup":
		return "", false, nil
	case resp.StatusCode == http.StatusConflict && decErr == nil && body.Error.Code == "not_stopped":
		return "", false, errServerNotStopped
	case resp.StatusCode == http.StatusConflict && decErr == nil && body.Error.Code == "only_older_backups":
		return restoredOlder, false, nil
	case resp.StatusCode == http.StatusConflict && decErr == nil && body.Error.Code == "world_in_use":
		return keptWorld, false, nil
	case resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK:
		return "", false, fmt.Errorf("the API refused the restore (%d %s: %s)", resp.StatusCode, body.Error.Code, body.Error.Message)
	case decErr != nil:
		return "", false, fmt.Errorf("decode restore response: %w", decErr)
	}
	return body.BackupID, resp.StatusCode == http.StatusAccepted, nil
}

func waitRestoreJob(ctx context.Context, cl client.Client, namespace, server string) error {
	deadline := time.Now().Add(backup.MaxJobDeadline + 10*time.Minute)
	answered := time.Now()
	for {
		var jobs batchv1.JobList
		err := cl.List(ctx, &jobs, client.InNamespace(namespace), client.MatchingLabels{maintenance.LabelServer: server, maintenance.LabelManagedBy: "felis-restore"})
		switch {
		case err == nil:
			answered = time.Now()
		case time.Since(answered) >= kubeOutage:
			return err
		}
		running := false
		for i := range jobs.Items {
			j := &jobs.Items[i]
			if !maintenance.JobFinished(j) {
				running = true
				continue
			}
			for _, c := range j.Status.Conditions {
				if (c.Type == batchv1.JobFailed || c.Type == batchv1.JobFailureTarget) && c.Status == corev1.ConditionTrue {
					return fmt.Errorf("the restore Job %s failed: %s", j.Name, strings.TrimSpace(c.Message))
				}
			}
		}
		if !running && len(jobs.Items) > 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("the restore Job did not finish in time")
		}
		if err := waitCtx(ctx, 5*time.Second); err != nil {
			return err
		}
	}
}
