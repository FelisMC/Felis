package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/fileedit"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/watchdog"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

// redacted stands in for every value the bundle leaves out.
const redacted = "<redacted>"

// minScrubLen spares ordinary words; every secret the installer generates is far longer.
const minScrubLen = 8

// secretEnvVars are felis-api's environment variables that hold secrets.
var secretEnvVars = []string{
	"FELIS_SERVICE_TOKEN", "FELIS_LIMBO_TOKEN", "FELIS_BUILD_TOKEN", "FELIS_OPS_TOKEN", "FELIS_MOD_TOKEN", "FELIS_FACTOR_KEY",
	"FELIS_REGISTRY_PRUNE_TOKEN", "FELIS_REGISTRY_BUILD_TOKEN", "FELIS_UPLOADS_S3_ACCESS_KEY", "FELIS_UPLOADS_S3_SECRET_KEY", "FELIS_SMTP_PASSWORD",
}

// supportBundle is one collection felis-api makes of the cluster.
type supportBundle struct {
	host       string
	now        time.Time
	w          watchdogFlags
	cfg        *config.Config // nil when cfgErr
	cfgErr     error
	cl         client.Client
	logs       func(ctx context.Context, ns, pod, container string, previous bool) ([]byte, error)
	backups    func(ctx context.Context) (map[string]time.Time, error)
	doctor     func(ctx context.Context, out io.Writer)
	logLines   int64
	serverLogs bool
}

func podSupportBundle(cl client.Client, logs func(ctx context.Context, ns, pod, container string, previous bool) ([]byte, error), ns string, cronJob func(ctx context.Context) (*batchv1.CronJob, error), serverLogs bool) *supportBundle {
	b := &supportBundle{
		host: "kubernetes", now: time.Now(), cl: cl, logs: logs, logLines: 2000, serverLogs: serverLogs,
	}
	b.w.register(flag.NewFlagSet("watchdog", flag.ContinueOnError))
	b.w.controlNS = ns
	if b.cfg, b.cfgErr = config.Load(b.w.cfgPath); b.cfgErr == nil {
		cfg := b.cfg
		b.backups = func(ctx context.Context) (map[string]time.Time, error) {
			return newestWorldBackups(ctx, cfg.Database.URL)
		}
	} else {
		b.cfg = nil
	}
	b.doctor = func(ctx context.Context, out io.Writer) {
		runDoctor(ctx, doctorEnv{now: b.now, host: b.host, panel: panelSettings, cronJob: cronJob}, out)
	}
	return b
}

func podLogReader(cs kubernetes.Interface, lines, limit int64) func(ctx context.Context, ns, pod, container string, previous bool) ([]byte, error) {
	return func(ctx context.Context, ns, pod, container string, previous bool) ([]byte, error) {
		return cs.CoreV1().Pods(ns).GetLogs(pod, &corev1.PodLogOptions{
			Container: container, Previous: previous, Timestamps: true, TailLines: &lines, LimitBytes: &limit,
		}).DoRaw(ctx)
	}
}

// bundleWriter streams scrubbed files into the archive and keeps the collection errors for MANIFEST.txt.
type bundleWriter struct {
	tw     *tar.Writer
	prefix string
	now    time.Time
	scrub  *scrubber
	errs   []string
}

// logText scrubs known secrets and anything logged as one.
func (bw *bundleWriter) logText(name string, data []byte) error {
	return bw.add(name, bw.scrub.text(data))
}

// Apply known-secret redaction even to structurally sanitized content.
func (bw *bundleWriter) plain(name string, data []byte) error {
	return bw.add(name, bw.scrub.values(data))
}

func (bw *bundleWriter) add(name string, data []byte) error {
	hdr := &tar.Header{Name: path.Join(bw.prefix, name), Mode: 0o600, Size: int64(len(data)), ModTime: bw.now, Typeflag: tar.TypeReg}
	if err := bw.tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := bw.tw.Write(data)
	return err
}

func (bw *bundleWriter) failed(what string, err error) {
	bw.errs = append(bw.errs, string(bw.scrub.text([]byte(fmt.Sprintf("%s: %v", what, err)))))
}

func (b *supportBundle) write(ctx context.Context, dir string) (string, error) {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	stamp := b.now.UTC().Format("20060102T150405Z")
	base := fmt.Sprintf("felis-support-%s-%s", safeName(b.host), stamp)
	final := filepath.Join(dir, base+".tar.gz")
	f, err := os.CreateTemp(dir, "."+base+".*.partial") // mode 0600
	if err != nil {
		return "", err
	}
	keep := false
	defer func() {
		if !keep {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	gz := gzip.NewWriter(f)
	bw := &bundleWriter{tw: tar.NewWriter(gz), prefix: base, now: b.now, scrub: b.scrubber()}
	if err := b.collect(ctx, bw); err != nil {
		return "", err
	}
	if err := bw.tw.Close(); err != nil {
		return "", err
	}
	if err := gz.Close(); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(f.Name(), final); err != nil {
		return "", err
	}
	keep = true
	return final, nil
}

// safeName keeps a host name usable in a file name.
func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '-' || r == '.' || r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return '_'
	}, s)
	if s == "" {
		return "host"
	}
	return s
}

func (b *supportBundle) collect(ctx context.Context, bw *bundleWriter) error {
	var buf bytes.Buffer
	cmdVersion(nil, &buf, io.Discard)
	if raw, err := os.ReadFile("/proc/version"); err == nil {
		fmt.Fprintf(&buf, "\n# /proc/version\n%s", raw)
	}
	if err := bw.plain("version.txt", buf.Bytes()); err != nil {
		return err
	}

	buf.Reset()
	switch {
	case b.cfgErr != nil:
		fmt.Fprintf(&buf, "felis status: the configuration did not load: %v\n", b.cfgErr)
	default:
		printStatus(ctx, statusEnv{
			cfg: b.cfg, controlNS: b.w.controlNS, cl: b.cl, backups: b.backups, host: b.host, now: b.now,
		}, &buf)
	}
	if err := bw.logText("status.txt", buf.Bytes()); err != nil {
		return err
	}
	buf.Reset()
	b.doctor(ctx, &buf)
	if err := bw.logText("doctor.txt", buf.Bytes()); err != nil {
		return err
	}
	if b.cfg != nil {
		if err := bw.plain("config.txt", configSummary(b.cfg, b.w.cfgPath)); err != nil {
			return err
		}
	}
	if err := b.collectCluster(ctx, bw); err != nil {
		return err
	}
	return bw.add("MANIFEST.txt", b.manifest(bw))
}

func (b *supportBundle) bundleNamespaces() (control, build, minecraft string) {
	control, build, minecraft = b.w.controlNS, platform.DefaultBuildNamespace, platform.DefaultMinecraftNamespace
	if b.cfg != nil {
		if b.cfg.Registry.BuildNamespace != "" {
			build = b.cfg.Registry.BuildNamespace
		}
		if b.cfg.K8s.Namespace != "" {
			minecraft = b.cfg.K8s.Namespace
		}
	}
	return control, build, minecraft
}

// Encoding a whole busy namespace at once takes more memory than felis-api has.
const (
	bundlePage   = 100
	bundleEvents = 1000
)

// dump writes the objects of one kind as a YAML document per page, keeping the pages read before a failure.
func (b *supportBundle) dump(ctx context.Context, bw *bundleWriter, name string, kind client.ObjectList, opts ...client.ListOption) error {
	var out bytes.Buffer
	for token := ""; ; {
		list := kind.DeepCopyObject().(client.ObjectList)
		if err := b.cl.List(ctx, list, slices.Concat(opts, []client.ListOption{client.Limit(bundlePage), client.Continue(token)})...); err != nil {
			bw.failed("list "+name, err)
			break
		}
		redactList(list)
		page, err := yaml.Marshal(list)
		if err != nil {
			bw.failed("encode "+name, err)
			break
		}
		out.WriteString("---\n")
		out.Write(page)
		if token = list.GetContinue(); token == "" {
			break
		}
	}
	if out.Len() == 0 {
		return nil
	}
	return bw.plain(name, out.Bytes())
}

// dumpEvents keeps the newest bundleEvents events of ns.
func (b *supportBundle) dumpEvents(ctx context.Context, bw *bundleWriter, ns string) error {
	name := "cluster/" + ns + "/events.yaml"
	var newest corev1.EventList
	for token := ""; ; {
		var page corev1.EventList
		if err := b.cl.List(ctx, &page, client.InNamespace(ns), client.Limit(bundlePage), client.Continue(token)); err != nil {
			bw.failed("list "+name, err)
			break
		}
		newest.Items = append(newest.Items, page.Items...)
		slices.SortFunc(newest.Items, func(a, b corev1.Event) int { return eventTime(b).Compare(eventTime(a)) })
		newest.Items = newest.Items[:min(len(newest.Items), bundleEvents)]
		if token = page.Continue; token == "" {
			break
		}
	}
	if len(newest.Items) == 0 {
		return nil
	}
	redactList(&newest)
	out, err := yaml.Marshal(&newest)
	if err != nil {
		bw.failed("encode "+name, err)
		return nil
	}
	return bw.plain(name, out)
}

func eventTime(e corev1.Event) time.Time {
	switch {
	case !e.LastTimestamp.IsZero():
		return e.LastTimestamp.Time
	case !e.EventTime.IsZero():
		return e.EventTime.Time
	default:
		return e.CreationTimestamp.Time
	}
}

func (b *supportBundle) collectCluster(ctx context.Context, bw *bundleWriter) error {
	control, build, minecraft := b.bundleNamespaces()
	if err := b.dump(ctx, bw, "cluster/nodes.yaml", &corev1.NodeList{}); err != nil {
		return err
	}
	if err := b.dump(ctx, bw, "cluster/persistentvolumes.yaml", &corev1.PersistentVolumeList{}); err != nil {
		return err
	}
	if err := b.dump(ctx, bw, "cluster/minecraftservers.yaml", &v1alpha1.MinecraftServerList{}, client.InNamespace(minecraft)); err != nil {
		return err
	}
	for _, ns := range []string{control, build, minecraft} {
		for _, k := range []struct {
			name string
			list client.ObjectList
		}{
			{"pods", &corev1.PodList{}},
			{"deployments", &appsv1.DeploymentList{}},
			{"statefulsets", &appsv1.StatefulSetList{}},
			{"daemonsets", &appsv1.DaemonSetList{}},
			{"jobs", &batchv1.JobList{}},
			{"cronjobs", &batchv1.CronJobList{}},
			{"services", &corev1.ServiceList{}},
			{"persistentvolumeclaims", &corev1.PersistentVolumeClaimList{}},
			{"networkpolicies", &networkingv1.NetworkPolicyList{}},
		} {
			if err := b.dump(ctx, bw, "cluster/"+ns+"/"+k.name+".yaml", k.list, client.InNamespace(ns)); err != nil {
				return err
			}
		}
		if err := b.dumpEvents(ctx, bw, ns); err != nil {
			return err
		}
	}

	var listed []corev1.Pod
	for _, ns := range []string{control, build, minecraft} {
		var pods corev1.PodList
		if err := b.cl.List(ctx, &pods, client.InNamespace(ns)); err != nil {
			continue // already recorded by the dump above
		}
		listed = append(listed, pods.Items...)
		for _, p := range pods.Items {
			if err := b.collectPodLogs(ctx, bw, p, printsFiles(p) || playerLogs(p, minecraft) && !b.serverLogs); err != nil {
				return err
			}
		}
	}
	return bw.plain("cluster/pods.txt", podTable(listed, b.now))
}

// printsFiles names the Jobs that answer the file manager through their log.
func printsFiles(p corev1.Pod) bool { return p.Labels[fileedit.LabelOpID] != "" }

// playerLogs covers the proxy and every game server; the other Jobs beside the servers log no players.
func playerLogs(p corev1.Pod, minecraft string) bool {
	if p.Namespace != minecraft {
		return p.Labels[platform.LabelComponent] == "velocity"
	}
	return !slices.ContainsFunc(p.OwnerReferences, func(o metav1.OwnerReference) bool { return o.Kind == "Job" })
}

// Collect current and previous log tails; initOnly excludes logs containing player data or files.
func (b *supportBundle) collectPodLogs(ctx context.Context, bw *bundleWriter, p corev1.Pod, initOnly bool) error {
	type ctr struct {
		name     string
		restarts int32
	}
	var ctrs []ctr
	restarts := map[string]int32{}
	for _, cs := range append(append([]corev1.ContainerStatus(nil), p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
		restarts[cs.Name] = cs.RestartCount
	}
	for _, c := range p.Spec.InitContainers {
		ctrs = append(ctrs, ctr{c.Name, restarts[c.Name]})
	}
	if !initOnly {
		for _, c := range p.Spec.Containers {
			ctrs = append(ctrs, ctr{c.Name, restarts[c.Name]})
		}
	}
	for _, c := range ctrs {
		for _, previous := range []bool{false, true} {
			if previous && c.restarts == 0 {
				continue
			}
			name := fmt.Sprintf("logs/%s/%s/%s.log", p.Namespace, p.Name, c.name)
			if previous {
				name = fmt.Sprintf("logs/%s/%s/%s.previous.log", p.Namespace, p.Name, c.name)
			}
			out, err := b.logs(ctx, p.Namespace, p.Name, c.name, previous)
			if err != nil {
				bw.failed(name, err)
				continue
			}
			if err := bw.logText(name, out); err != nil {
				return err
			}
		}
	}
	return nil
}

func podTable(pods []corev1.Pod, now time.Time) []byte {
	sort.Slice(pods, func(i, j int) bool {
		if pods[i].Namespace != pods[j].Namespace {
			return pods[i].Namespace < pods[j].Namespace
		}
		return pods[i].Name < pods[j].Name
	})
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAMESPACE\tNAME\tPHASE\tREADY\tRESTARTS\tAGE")
	for _, p := range pods {
		var ready, restarts int32
		for _, cs := range p.Status.ContainerStatuses {
			if cs.Ready {
				ready++
			}
			restarts += cs.RestartCount
		}
		age := "-"
		if !p.CreationTimestamp.IsZero() {
			age = now.Sub(p.CreationTimestamp.Time).Round(time.Minute).String()
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d/%d\t%d\t%s\n", p.Namespace, p.Name, p.Status.Phase, ready, len(p.Spec.Containers), restarts, age)
	}
	tw.Flush()
	return buf.Bytes()
}

// Remove literal environment values, last-applied configuration, and managedFields from exported objects.
func redactList(list client.ObjectList) {
	items, err := meta.ExtractList(list)
	if err != nil {
		return
	}
	for _, it := range items {
		if acc, err := meta.Accessor(it); err == nil {
			acc.SetManagedFields(nil)
			if ann := acc.GetAnnotations(); ann != nil {
				delete(ann, corev1.LastAppliedConfigAnnotation)
				acc.SetAnnotations(ann)
			}
		}
		switch o := it.(type) {
		case *corev1.Pod:
			redactPodSpec(&o.Spec)
		case *appsv1.Deployment:
			redactPodSpec(&o.Spec.Template.Spec)
		case *appsv1.StatefulSet:
			redactPodSpec(&o.Spec.Template.Spec)
		case *appsv1.DaemonSet:
			redactPodSpec(&o.Spec.Template.Spec)
		case *batchv1.Job:
			redactPodSpec(&o.Spec.Template.Spec)
		case *batchv1.CronJob:
			redactPodSpec(&o.Spec.JobTemplate.Spec.Template.Spec)
		case *v1alpha1.MinecraftServer:
			for i := range o.Spec.Env {
				if o.Spec.Env[i].Value != "" {
					o.Spec.Env[i].Value = redacted
				}
			}
		}
	}
}

func redactPodSpec(s *corev1.PodSpec) {
	blank := func(cs []corev1.Container) {
		for i := range cs {
			for j := range cs[i].Env {
				if cs[i].Env[j].Value != "" {
					cs[i].Env[j].Value = redacted
				}
			}
		}
	}
	blank(s.InitContainers)
	blank(s.Containers)
	for i := range s.EphemeralContainers {
		for j := range s.EphemeralContainers[i].Env {
			if s.EphemeralContainers[i].Env[j].Value != "" {
				s.EphemeralContainers[i].Env[j].Value = redacted
			}
		}
	}
}

// Allowlist non-secret summary fields so newly added configuration cannot leak automatically.
func configSummary(c *config.Config, path string) []byte {
	var buf bytes.Buffer
	line := func(k string, v any) { fmt.Fprintf(&buf, "%-34s %v\n", k, v) }
	fmt.Fprintf(&buf, "# a summary of %s; no password, key or token is in it\n", path)
	line("server.root_domain", c.Server.RootDomain)
	line("server.listen", c.Server.Listen)
	db := "(unparsable)"
	if u, err := url.Parse(c.Database.URL); err == nil {
		db = u.Scheme + "://" + u.User.Username() + "@" + u.Host + u.Path
	}
	line("database.url (no password)", db)
	line("database.deployment", c.Database.Deployment)
	line("velocity.public_ip", c.Velocity.PublicIP)
	line("velocity.game_port", c.Velocity.GamePort)
	line("velocity.login_image", c.Velocity.LoginImage)
	line("velocity.lobby_image", c.Velocity.LobbyImage)
	line("velocity.lobby_enabled", c.Velocity.DefaultUseLobby())
	line("auth.panel_hostname", c.Auth.PanelHostname)
	line("auth.admin_hostname", c.Auth.AdminHostname)
	line("auth.passkey_domain", c.Auth.PasskeyDomain)
	line("auth.client_ip_header", c.Auth.ClientIPHeader)
	line("k8s.namespace", c.K8s.Namespace)
	line("k8s.egress_mode", c.K8s.EgressMode)
	line("k8s.metallb_pool", c.K8s.MetalLBPool)
	line("registry.url", c.Registry.URL)
	line("registry.build_namespace", c.Registry.BuildNamespace)
	line("registry.trivy_db_repository", c.Registry.TrivyDBRepository)
	line("registry.build_user_namespaces", c.Registry.BuildUserNamespaces)
	line("registry.build_runtime_class", c.Registry.BuildRuntimeClass)
	line("registry.max_concurrent_builds", c.Registry.MaxConcurrentBuilds)
	line("registry.user_uploads_context", c.Registry.UserUploadsContext)
	line("archive.store", c.Archive.Store)
	line("archive.local_path", c.Archive.LocalPath)
	line("archive.retention", c.Archive.Retention)
	line("archive.scheduled_every", c.Archive.ScheduledEvery)
	line("archive.scheduled_keep", c.Archive.ScheduledKeep)
	line("archive.task_keep", c.Archive.TaskKeep)
	line("offsite (configured)", c.Offsite.Enabled())
	if c.Offsite.Enabled() {
		line("offsite.endpoint", c.Offsite.Endpoint)
		line("offsite.bucket", c.Offsite.Bucket)
		line("offsite.prefix", c.Offsite.Prefix)
	}
	line("smtp.host", c.SMTP.Host)
	if c.SMTP.Host != "" {
		line("smtp.port", c.SMTP.Port)
		line("smtp.require_tls", c.SMTP.TLSRequired())
		line("smtp.max_per_hour", c.SMTP.MaxPerHour)
	}
	for i, s := range c.AuthSources {
		line(fmt.Sprintf("auth_source[%d]", i), s.Tag+" "+s.Prefix+" "+s.URL)
	}
	return buf.Bytes()
}

func (b *supportBundle) manifest(bw *bundleWriter) []byte {
	control, build, minecraft := b.bundleNamespaces()
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Felis support bundle\nhost %s, collected %s, felis %s\n\n", b.host, b.now.UTC().Format(time.RFC3339), version)
	fmt.Fprintf(&buf, `What it holds:
  status.txt, doctor.txt   the cluster and the game servers, and felis doctor, at collection time
  version.txt              the release and the kernel
  config.txt               a summary of felis.toml: hostnames, namespaces, which features are on
  logs/                    up to %d lines of each container of the pods in %s and %s, of the jobs
                           on the servers' worlds and of the init containers of the game server
                           pods in %s; the previous run too where a container restarted
  cluster/                 nodes, volumes, the MinecraftServers, and the pods, workloads, services,
                           volume claims, network policies and newest %d events of %s, %s and %s
`, b.logLines, control, build, minecraft, bundleEvents, control, build, minecraft)
	if b.serverLogs {
		fmt.Fprintln(&buf, "\nThe logs of the game servers and of the proxy are in logs/, as requested: they carry player names, IP addresses and chat.")
	} else {
		fmt.Fprintln(&buf, "\nThe logs of the game servers and of the proxy are left out, since they carry player names, IP addresses and chat.")
	}
	fmt.Fprint(&buf, `
Never collected: Kubernetes Secrets and ConfigMaps, what is in /etc/felis or any configuration
file, the database, worlds, uploads, the logs of file manager jobs, which hold the files' contents.

Taken out:
`)
	if len(bw.scrub.sources) > 0 {
		fmt.Fprintf(&buf, "  - %d secret values, wherever they appear, read from:\n", len(bw.scrub.vals))
		for _, s := range bw.scrub.sources {
			fmt.Fprintf(&buf, "      %s\n", s)
		}
	} else {
		fmt.Fprintln(&buf, "  - no secret was found in felis-api's environment to take values from")
	}
	fmt.Fprint(&buf, `  - passwords in URLs, private keys, Bearer and Basic credentials
  - in logs and command output, whatever follows password=, secret=, token=, api_key=,
    access_key=, private_key= or credentials= (and the same with a colon)
  - in logs and command output, e-mail addresses
  - every literal env value in pod specs and MinecraftServers (valueFrom references stay)

Read it through before you send it anywhere: redaction finds this host's known secrets and the
common ways a secret is logged, and a secret logged another way stays in.
`)
	if len(bw.errs) > 0 {
		fmt.Fprintln(&buf, "\nNot collected:")
		for _, e := range bw.errs {
			fmt.Fprintf(&buf, "  - %s\n", e)
		}
	}
	// Unscrubbed, because its own words name what is redacted and what it quotes was scrubbed when recorded.
	return buf.Bytes()
}

// scrubber takes secrets out of what the bundle collects.
type scrubber struct {
	vals    []string // longest first, so a secret that contains another goes whole
	sources []string // the environment variables vals came from
}

var (
	pemPrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	urlUserinfo   = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^/\s:@]*:)[^/\s@]+@`)
	authScheme    = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	secretAssign  = regexp.MustCompile(`(?i)((?:password|passwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credentials?)[A-Za-z0-9_.-]*"?[ \t]*[=:][ \t]*"?)([^\s"',;&]{4,})`)
	// emailAddress wants a letter after the last dot, which package versions and IP addresses lack.
	emailAddress = regexp.MustCompile(`[A-Za-z0-9._%+-]+@(?:[A-Za-z0-9-]+\.)+[A-Za-z][A-Za-z0-9-]*[A-Za-z0-9]`)
)

func (b *supportBundle) scrubber() *scrubber {
	s := &scrubber{}
	for _, name := range secretEnvVars {
		if s.add(os.Getenv(name)) {
			s.sources = append(s.sources, "$"+name)
		}
	}
	if b.cfg != nil {
		if u, err := url.Parse(b.cfg.Database.URL); err == nil {
			if pw, ok := u.User.Password(); ok {
				s.add(pw)
			}
		}
		for _, ref := range []string{
			b.cfg.Velocity.ServiceTokenRef, b.cfg.SMTP.PasswordRef,
			b.cfg.Offsite.AccessKeyRef, b.cfg.Offsite.SecretKeyRef, b.cfg.Offsite.KeyRef,
			b.cfg.Registry.S3.AccessKeyRef, b.cfg.Registry.S3.SecretKeyRef,
			b.cfg.Archive.S3.AccessKeyRef, b.cfg.Archive.S3.SecretKeyRef,
		} {
			if ref != "" {
				s.add(os.Getenv(ref))
			}
		}
	}
	s.add(readFactorKeyFile())
	if st, err := watchdog.LoadState(watchdog.NewestState(b.w.statePath, b.w.fallbackState)); err == nil {
		s.add(st.SMTPPassword)
	}
	return s
}

func (s *scrubber) add(v string) bool {
	v = strings.TrimSpace(v)
	if len(v) < minScrubLen {
		return false
	}
	if slices.Contains(s.vals, v) {
		return true
	}
	s.vals = append(s.vals, v)
	sort.SliceStable(s.vals, func(i, j int) bool { return len(s.vals[i]) > len(s.vals[j]) })
	return true
}

// values takes every known secret value out of data.
func (s *scrubber) values(data []byte) []byte {
	t := pemPrivateKey.ReplaceAllString(string(data), "<redacted private key>")
	for _, v := range s.vals {
		t = strings.ReplaceAll(t, v, redacted)
	}
	t = urlUserinfo.ReplaceAllString(t, "${1}"+redacted+"@")
	t = authScheme.ReplaceAllString(t, "${1} "+redacted)
	return []byte(t)
}

// text is values, and whatever a log names as a secret and every e-mail address as well.
func (s *scrubber) text(data []byte) []byte {
	t := secretAssign.ReplaceAll(s.values(data), []byte("${1}"+redacted))
	return emailAddress.ReplaceAll(t, []byte(redacted))
}
