package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
	"felis.lolicon.best/internal/config"
	"felis.lolicon.best/internal/dbbackup"
	"felis.lolicon.best/internal/naming"
	"felis.lolicon.best/internal/nodecontrol"
	"felis.lolicon.best/internal/platform"
	"felis.lolicon.best/internal/watchdog"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Run panel host operations as root through node-control and capture output in the task log.

// hostSettingsFile keeps the host settings the panel changed (Platform settings → Host);
// the installer takes them as its defaults on every later run (recall_host_settings).
const hostSettingsFile = "/etc/felis/host-settings.env"

// hostSettingKeys maps the panel's names to the installer's variables.
var hostSettingKeys = map[string]string{
	"dbBackupTime": "FELIS_DB_BACKUP_TIME",
	"dbBackupKeep": "FELIS_DB_BACKUP_KEEP",
	"velocityXmx":  "FELIS_VELOCITY_XMX",
}

func (e nodeExecutor) hostTask(ctx context.Context, r nodecontrol.Request, stage func(string) error, out io.Writer) error {
	p := r.Params
	switch r.Action {
	case "db-backup":
		if err := stage("database_backup"); err != nil {
			return err
		}
		return e.felis(ctx, out, "db", "backup", "-config", e.config, "-dir", dbbackup.DefaultDir, "-label", dbbackup.LabelManual)
	case "db-verify":
		if err := stage("verify"); err != nil {
			return err
		}
		return e.felis(ctx, out, "db", "verify", "-dir", dbbackup.DefaultDir, p["bundle"])
	case "db-delete":
		if err := stage("delete"); err != nil {
			return err
		}
		return e.felis(ctx, out, "db", "delete", "-dir", dbbackup.DefaultDir, p["bundle"])
	case "db-restore":
		return e.restoreDatabase(ctx, p["bundle"], stage, out)
	case "offsite-sync":
		if err := e.requireOffsiteConfigured(); err != nil {
			return err
		}
		if err := stage("start"); err != nil {
			return err
		}
		return e.triggerOffsiteSync(ctx, out)
	case "offsite-list":
		return e.felis(ctx, out, "offsite", "list", "-config", e.config)
	case "offsite-check-key":
		return e.felis(ctx, out, "offsite", "check-key", "-config", e.config)
	case "offsite-take-over":
		if err := stage("take_over"); err != nil {
			return err
		}
		if err := e.felis(ctx, out, "offsite", "take-over", "-config", e.config, "-yes"); err != nil {
			return err
		}
		return e.triggerOffsiteSync(ctx, out)
	case "offsite-configure":
		return e.configureOffsite(ctx, r, stage, out)
	case "offsite-disable":
		return e.disableOffsite(ctx, stage, out)
	case "restore-host":
		args := []string{"restore-host", "-config", e.config, "-yes"}
		if b := p["bundle"]; b != "" {
			args = append(args, "-bundle", b)
		}
		if p["takeOver"] == "true" {
			args = append(args, "-take-over")
		}
		if p["force"] == "true" {
			args = append(args, "-force")
		}
		if err := stage("rebuild"); err != nil {
			return err
		}
		return e.felis(ctx, out, args...)
	case "backup-now":
		args := []string{"backup-now", "-config", e.config, "-yes"}
		if p["stop"] == "true" {
			args = append(args, "-stop")
		}
		if s := p["servers"]; s != "" {
			args = append(args, strings.Split(s, ",")...)
		}
		if err := stage("backup"); err != nil {
			return err
		}
		return e.felis(ctx, out, args...)
	case "rotate-token":
		if err := stage("rotate"); err != nil {
			return err
		}
		return e.felis(ctx, out, "rotate-token", "-config", e.config, "-yes", p["kind"])
	case "domain-check":
		return e.felis(ctx, out, "domain", "check")
	case "domain-set":
		if err := stage("domain"); err != nil {
			return err
		}
		return e.felis(ctx, out, "domain", "set", "-yes", p["domain"])
	case "storage-configure":
		return configureHostStorage(ctx, r, stage, out)
	case "connection-configure":
		return configureHostConnection(ctx, r, stage, out)
	case "converge":
		args := []string{"converge", "-config", e.config}
		if p["userRcon"] == "true" {
			args = append(args, "-user-rcon")
		}
		return e.felis(ctx, out, args...)
	case "doctor":
		return runHostDoctor(ctx, out)
	case "support-bundle":
		return e.supportBundle(ctx, p["serverLogs"] == "true", out)
	case "host-settings":
		return e.hostSettings(ctx, p, stage, out)
	case "server-forwarding":
		return e.serverForwarding(ctx, p["server"], p["legacy"] == "true", out)
	case "update":
		return e.update(ctx, r, stage, out)
	default:
		return fmt.Errorf("unsupported host operation %q", r.Action)
	}
}

// felis runs this binary with args, its output into the task log.
func (e nodeExecutor) felis(ctx context.Context, out io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, e.binary, args...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.Env = append(os.Environ(), "KUBECONFIG="+e.kubeconfig)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("felis %s failed (%w); the log above says why", args[0], err)
	}
	return nil
}

func runSystemctl(ctx context.Context, out io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("systemctl %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func (e nodeExecutor) requireOffsiteConfigured() error {
	if cfg, err := config.Load(e.config); err == nil && cfg.Offsite.Enabled() {
		return nil
	}
	if _, err := os.Stat(filepath.Join(systemdUnitDir, "felis-offsite.service")); err == nil {
		return nil
	}
	return errors.New("the off-site copy is not configured on this host")
}

func (e nodeExecutor) triggerOffsiteSync(ctx context.Context, out io.Writer) error {
	if e.scheduler != nil {
		if e.scheduler.Trigger(jobOffsite) {
			fmt.Fprintln(out, "off-site sync started in node-control")
		} else {
			fmt.Fprintln(out, "off-site sync is already running")
		}
		return nil
	}
	if _, err := os.Stat(filepath.Join(systemdUnitDir, "felis-offsite.service")); err == nil {
		return runSystemctl(ctx, out, "start", "--no-block", "felis-offsite.service")
	}
	return e.felis(ctx, out, "offsite", "sync", "-config", e.config)
}

func (e nodeExecutor) reloadScheduler() {
	if e.scheduler != nil {
		e.scheduler.Reload()
	}
}

// Reuse installer functions for targeted reconfiguration with persisted host settings.
func (e nodeExecutor) reconfigure(ctx context.Context, out io.Writer, targets []string, env ...string) error {
	script, err := e.legacyBootstrapScript()
	if err != nil {
		return err
	}
	shell := e.shell
	if shell == "" {
		shell = "bash"
	}
	cmd := exec.CommandContext(ctx, shell, "-s")
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.Env = append(append(os.Environ(),
		"FELIS_INSTALL_MODE=reconfigure", "FELIS_RECONFIGURE="+strings.Join(targets, ","),
		"FELIS_BOOTSTRAP_BINARY="+e.binary, "FELIS_NODE_CONTROL_TASK=1", "FELIS_NO_SETUP=1",
		"KUBECONFIG="+e.kubeconfig), env...)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("the installer could not apply the change (%w); the log above says why", err)
	}
	return nil
}

// Stop API/operator and take a safety backup before restoring and migrating the database.
// Whatever fails, the control plane is started again so the panel can report what happened.
func (e nodeExecutor) restoreDatabase(ctx context.Context, bundle string, stage func(string) error, out io.Writer) (resultErr error) {
	if err := stage("verify"); err != nil {
		return err
	}
	if err := e.felis(ctx, out, "db", "verify", "-dir", dbbackup.DefaultDir, bundle); err != nil {
		return err
	}
	if err := stage("stop_control_plane"); err != nil {
		return err
	}
	deployments := []string{platform.SAAPI, platform.SAOperator}
	replicas := map[string]int32{}
	for _, d := range deployments {
		dep, err := e.cs.AppsV1().Deployments(e.controlNamespace).Get(ctx, d, metav1.GetOptions{})
		if err != nil {
			return err
		}
		replicas[d] = 1
		if dep.Spec.Replicas != nil && *dep.Spec.Replicas > 1 {
			replicas[d] = *dep.Spec.Replicas
		}
	}
	defer func() {
		start, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := e.scaleControlPlane(start, replicas, out); err != nil && resultErr == nil {
			resultErr = err
		}
	}()
	if err := e.scaleControlPlane(ctx, map[string]int32{platform.SAAPI: 0, platform.SAOperator: 0}, out); err != nil {
		return err
	}
	if err := stage("restore_database"); err != nil {
		return err
	}
	if err := e.felis(ctx, out, "db", "restore", "-config", e.config, "-dir", dbbackup.DefaultDir, "-yes", bundle); err != nil {
		return err
	}
	if err := stage("migrate"); err != nil {
		return err
	}
	if err := e.felis(ctx, out, "migrate", "up", "-config", e.config); err != nil {
		return err
	}
	return stage("start_control_plane")
}

// scaleControlPlane sets the deployments' replicas and waits until each has that many
// ready (or none left, for zero).
func (e nodeExecutor) scaleControlPlane(ctx context.Context, want map[string]int32, out io.Writer) error {
	names := make([]string, 0, len(want))
	for d := range want {
		names = append(names, d)
	}
	sort.Strings(names)
	for _, d := range names {
		patch := fmt.Sprintf(`{"spec":{"replicas":%d}}`, want[d])
		if _, err := e.cs.AppsV1().Deployments(e.controlNamespace).Patch(ctx, d, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: %d replica(s)\n", d, want[d])
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		settled := true
		for _, d := range names {
			dep, err := e.cs.AppsV1().Deployments(e.controlNamespace).Get(ctx, d, metav1.GetOptions{})
			if err != nil {
				return err
			}
			if want[d] == 0 && dep.Status.Replicas != 0 || want[d] > 0 && dep.Status.ReadyReplicas < want[d] {
				settled = false
			}
		}
		if settled {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the control plane did not reach its replica count: %w", ctx.Err())
		case <-tick.C:
		}
	}
}

// readEnvFile reads KEY='value' lines (the installer's quoting) into a map.
func readEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	vals := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
			v = v[1 : len(v)-1]
		}
		vals[strings.TrimSpace(k)] = v
	}
	return vals, sc.Err()
}

// writeEnvFile writes vals as KEY='value' lines under header, atomically, mode 0600.
func writeEnvFile(path, header string, vals map[string]string) error {
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(header)
	for _, k := range keys {
		if strings.ContainsAny(vals[k], "'\n") {
			return fmt.Errorf("%s holds a character the file cannot carry", k)
		}
		fmt.Fprintf(&b, "%s='%s'\n", k, vals[k])
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".felis-env-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.WriteString(b.String()); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// A key the bucket's objects are not sealed with is never put in place of the one already kept; the installer refuses it.
func (e nodeExecutor) configureOffsite(ctx context.Context, r nodecontrol.Request, stage func(string) error, out io.Writer) error {
	p, s := r.Params, r.Secrets
	if err := stage("configure"); err != nil {
		return err
	}
	keep := config.DefaultOffsiteDBKeep
	if v := p["dbKeep"]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return fmt.Errorf("invalid dbKeep %q: must be a non-negative integer", v)
		}
		keep = n
	}
	current, err := readEnvFile(defaultOffsiteEnvFile)
	if err != nil {
		return err
	}
	if (s["accessKey"] == "" || s["secretKey"] == "") && (current[config.DefaultOffsiteAccessKeyEnv] == "" || current[config.DefaultOffsiteSecretKeyEnv] == "") {
		return errors.New("the bucket's access key and secret key are required")
	}
	if err := writeOffsiteConfig(config.OffsiteConfig{Endpoint: p["endpoint"], Region: p["region"], Bucket: p["bucket"], Prefix: p["prefix"], DBKeep: keep}); err != nil {
		return err
	}
	if err := applyFelisConfigSecret(ctx); err != nil {
		return err
	}
	fmt.Fprintln(out, "[offsite] written to the host configuration")
	var env []string
	if s["accessKey"] != "" {
		env = append(env, config.DefaultOffsiteAccessKeyEnv+"="+s["accessKey"], config.DefaultOffsiteSecretKeyEnv+"="+s["secretKey"])
	}
	if s["key"] != "" {
		env = append(env, config.DefaultOffsiteKeyEnv+"="+s["key"])
	}
	if err := stage("install_timer"); err != nil {
		return err
	}
	if err := e.reconfigure(ctx, out, []string{"offsite"}, env...); err != nil {
		return err
	}
	e.reloadScheduler()
	if err := stage("check_bucket"); err != nil {
		return err
	}
	return e.felis(ctx, out, "offsite", "check-key", "-config", e.config)
}

// disableOffsite drops [offsite] and the timer. offsite.env stays: it holds the key the
// copies already in the bucket are sealed with.
func (e nodeExecutor) disableOffsite(ctx context.Context, stage func(string) error, out io.Writer) error {
	if err := stage("configure"); err != nil {
		return err
	}
	if err := writeOffsiteConfig(config.OffsiteConfig{}); err != nil {
		return err
	}
	if err := applyFelisConfigSecret(ctx); err != nil {
		return err
	}
	fmt.Fprintln(out, "[offsite] removed; the key stays in "+defaultOffsiteEnvFile)
	if err := e.reconfigure(ctx, out, []string{"offsite"}); err != nil {
		return err
	}
	e.reloadScheduler()
	return nil
}

func writeOffsiteConfig(o config.OffsiteConfig) error {
	for _, path := range []string{hostSetupConfigPath, podSetupConfigPath} {
		cfg, err := config.Load(path)
		if err != nil {
			return err
		}
		cfg.Offsite = o
		if err := writeConfig(path, cfg); err != nil {
			return err
		}
	}
	return nil
}

// offsiteKey reads the key that seals this host's off-site copies, for the Owner to keep
// somewhere other than this machine.
func offsiteKey() (string, error) {
	vals, err := readEnvFile(defaultOffsiteEnvFile)
	if err != nil {
		return "", err
	}
	if vals[config.DefaultOffsiteKeyEnv] == "" {
		return "", errors.New("no off-site key is kept on this host")
	}
	return vals[config.DefaultOffsiteKeyEnv], nil
}

func configureHostStorage(ctx context.Context, r nodecontrol.Request, stage func(string) error, out io.Writer) error {
	var method storageMethod
	var in s3Inputs
	switch r.Params["mode"] {
	case "local":
		method = storageLocal
	case "s3":
		method = storageS3
		in = s3Inputs{
			endpoint:  r.Params["endpoint"],
			bucket:    r.Params["bucket"],
			region:    r.Params["region"],
			accessKey: r.Secrets["accessKey"],
			secretKey: r.Secrets["secretKey"],
		}
	default:
		return fmt.Errorf("unknown storage mode %q", r.Params["mode"])
	}
	if err := stage("configure"); err != nil {
		return err
	}
	if method == storageS3 {
		fmt.Fprintf(out, "checking s3://%s at %s\n", in.bucket, in.endpoint)
	}
	if err := applyStorageConfig(ctx, method, in); err != nil {
		return err
	}
	fmt.Fprintln(out, "uploads storage updated; felis-api restarted")
	return nil
}

// Clear Cloudflare state for local/reverse-proxy modes; tunnel mode deploys cloudflared inside k3s and closes the public NodePort.
func configureHostConnection(ctx context.Context, r nodecontrol.Request, stage func(string) error, out io.Writer) error {
	p := r.Params
	switch p["mode"] {
	case "cloudflare", "reverse-proxy", "local":
	default:
		return fmt.Errorf("unknown connection mode %q", p["mode"])
	}
	cfg, err := config.Load(hostSetupConfigPath)
	if err != nil {
		return err
	}
	panelHost, adminHost := p["panelHost"], p["adminHost"]
	if panelHost == "" {
		panelHost = cfg.Auth.PanelHostname
	}
	if adminHost == "" {
		adminHost = cfg.Auth.AdminHostname
	}
	root := cfg.Server.RootDomain
	if err := naming.ValidateConsoleHosts(defaultPanelHostname(root, panelHost), defaultAdminHostname(root, adminHost)); err != nil {
		return err
	}
	extraProxies, err := nodecontrol.ParseTrustedProxies(p["trustedProxies"])
	if err != nil {
		return err
	}
	switch p["mode"] {
	case "cloudflare":
		if err := stage("deploy_tunnel"); err != nil {
			return err
		}
		setApp := func(a *config.AuthConfig) { setAccessApp(a, p) }
		if err := applyCloudflareTunnel(ctx, r.Secrets["tunnelToken"], panelHost, adminHost, setApp, out); err != nil {
			return err
		}
		return nodecontrol.SetResult(ctx, map[string]any{"routedHostnames": []string{defaultPanelHostname(root, panelHost), defaultAdminHostname(root, adminHost)}})
	case "reverse-proxy":
		if err := stage("configure"); err != nil {
			return err
		}
		var setProxies func(*config.AuthConfig)
		if _, named := p["trustedProxies"]; named {
			setProxies = func(a *config.AuthConfig) {
				a.TrustedProxies = withExtraProxies(defaultReverseProxyCIDRs(nil, os.Getenv("FELIS_HOST_IP")), extraProxies)
			}
		}
		return applyReverseProxy(ctx, panelHost, adminHost, setProxies, out)
	case "local":
		if err := stage("configure"); err != nil {
			return err
		}
		return applyLocalAccess(ctx, panelHost, adminHost, out)
	default:
		return fmt.Errorf("unknown connection mode %q", p["mode"])
	}
}

// Restore the felis-api NodePort before removing any legacy host connector or edge fence.
func takeDownCloudflareEdge(ctx context.Context, out io.Writer) error {
	for _, target := range [][2]string{
		{"deployment", platform.CloudflaredName},
		{"secret", platform.CloudflaredSecretName},
		{"networkpolicy", platform.CloudflaredName + "-egress"},
		{"networkpolicy", platform.APICloudflaredIngressPolicyName},
	} {
		if err := kubectl(ctx, "-n", platform.DefaultControlNamespace, "delete", target[0], target[1], "--ignore-not-found"); err != nil {
			return fmt.Errorf("delete %s %s: %w", target[0], target[1], err)
		}
	}
	if err := restoreAPIServiceNodePort(ctx, int32(setupPanelNodePort())); err != nil {
		return err
	}
	return cleanupLegacyCloudflaredHost(ctx, out)
}

func runHostDoctor(ctx context.Context, out io.Writer) error {
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}
	env := doctorEnv{unitDir: systemdUnitDir, run: hostCommand, now: time.Now(), host: host, panel: panelSettings}
	report := collectDoctor(ctx, env)
	printDoctor(out, report)
	return nodecontrol.SetResult(ctx, report.view())
}

// supportBundle collects the redacted bundle `felis support-bundle` writes and offers it
// for download.
func (e nodeExecutor) supportBundle(ctx context.Context, serverLogs bool, out io.Writer) error {
	started := time.Now().Add(-time.Second)
	dir := e.supportDir
	if dir == "" {
		dir = supportBundleDir
	}
	args := []string{"support-bundle", "-o", dir}
	if serverLogs {
		args = append(args, "-server-logs")
	}
	if err := e.felis(ctx, out, args...); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	newest, newestAt := "", time.Time{}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.ModTime().Before(started) {
			continue
		}
		if info.ModTime().After(newestAt) {
			newest, newestAt = filepath.Join(dir, entry.Name()), info.ModTime()
		}
	}
	if newest == "" {
		return errors.New("the support bundle was not written")
	}
	return nodecontrol.SetArtifact(ctx, newest)
}

// Persist host settings before regenerating units so future installer runs retain changes.
func (e nodeExecutor) hostSettings(ctx context.Context, p map[string]string, stage func(string) error, out io.Writer) error {
	if err := stage("configure"); err != nil {
		return err
	}
	settings := e.settingsFile
	if settings == "" {
		settings = hostSettingsFile
	}
	vals, err := readEnvFile(settings)
	if err != nil {
		return err
	}
	var targets []string
	for name, value := range p {
		key := hostSettingKeys[name]
		if key == "" || value == "" {
			continue
		}
		if name == "dbBackupTime" {
			value = "*-*-* " + value + ":00"
		}
		vals[key] = value
		target := "db-backup"
		if name == "velocityXmx" {
			target = "velocity"
		}
		if !slices.Contains(targets, target) {
			targets = append(targets, target)
		}
	}
	sort.Strings(targets)
	if err := writeEnvFile(settings, "# Host settings changed in the panel (Platform settings → Host). The installer takes\n# them as its defaults; a variable set for a run still wins.\n", vals); err != nil {
		return err
	}
	if err := e.reconfigure(ctx, out, targets); err != nil {
		return err
	}
	e.reloadScheduler()
	return nil
}

// The proxy adopts forwarding-label changes on its next server-list refresh.
func (e nodeExecutor) serverForwarding(ctx context.Context, server string, legacy bool, out io.Writer) error {
	role, err := kubectlOutput(ctx, "-n", e.namespace, "get", "minecraftserver", server, "-o", "jsonpath={.metadata.labels.felis\\.lolicon\\.best/system-role}")
	if err != nil {
		return fmt.Errorf("server %s: %w", server, err)
	}
	if strings.TrimSpace(string(role)) != "" {
		return errors.New("the login space and the lobby keep modern forwarding")
	}
	label := v1alpha1.LabelForwarding + "-"
	if legacy {
		label = v1alpha1.LabelForwarding + "=" + v1alpha1.ForwardingLegacy
	}
	if err := kubectl(ctx, "-n", e.namespace, "label", "minecraftserver", server, label, "--overwrite"); err != nil {
		return err
	}
	if legacy {
		fmt.Fprintf(out, "%s now receives the player's identity BungeeCord-style; the proxy applies it at its next server-list refresh\n", server)
	} else {
		fmt.Fprintf(out, "%s is back on modern forwarding\n", server)
	}
	return nil
}

// hostQuiet holds the watchdog's mail until until, through the marker the installer
// writes while it restarts things; the zero time removes it.
func hostQuiet(path string) func(time.Time) error {
	return func(until time.Time) error {
		if until.IsZero() {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(strconv.FormatInt(until.Unix(), 10)+"\n"), 0644)
	}
}

// hostIgnore adds or removes one alert key in the watchdog's ignore file.
func hostIgnore(path string) func(string, bool) error {
	return func(key string, ignored bool) error { return watchdog.SetIgnored(path, key, ignored) }
}

var unitXmx = regexp.MustCompile(`-Xmx([0-9]+[MG])`)
