package main

import (
	"fmt"
	"io"
)

const usage = `felis — Kubernetes-native Minecraft server orchestration

Usage:
  felis <command> [flags]

Commands:
  migrate up        Apply embedded database migrations under an advisory lock (snapshots the database first)
  db                Back up, verify, list and restore the control-plane database (backup|restore|verify|list|check)
  offsite           Copy world archives, database bundles, user images and uploads to an off-site bucket, and fetch them back (sync|status|list|fetch-db|fetch-worlds|fetch-images|fetch-uploads|keygen)
  restore-host      Rebuild this freshly installed host from the off-site copy: database, images, uploads, servers and worlds (prints the steps, -yes applies; resumable; requires root/sudo)
  operator          Run the MinecraftServer controller-manager
  api               Run the felis-api HTTP server
  nano              Run the Felis-nano hasJoined multiplexer (multi-Yggdrasil, no control plane)
  reaper            Run the world reaper / backup batch
  restore           Extract a world archive into a world volume (internal Job entrypoint)
  backup            Archive a world into the backup store and record it (internal Job entrypoint)
  stage-world       Copy a running server's frozen world into a live backup's scratch volume (internal init container entrypoint)
  ha                Controller high availability on the host: which controller runs the host's cluster-wide jobs (leader), and moving the control plane's volumes to replicated storage (migrate-storage; the installer runs it)
  panel-settings    Whether a mail relay and a heartbeat are saved in the panel, where they win over the host's (prints yes or no for each; the installer's summary uses it)
  backup-now        Archive every user server's world now, one at a time (or the named ones; running ones are backed up live, -stop stops them first; prints the plan, -yes applies; requires root/sudo)
  files             List, read, write, mkdir, delete, rename, upload or unzip one path in a stopped server's world (internal Job entrypoint)
  export            Archive a stopped server's world, or read one of its backups, and hand it to felis-api for download (internal Job entrypoint)
  egress-gate       Hold a build or game server pod until its egress NetworkPolicy is enforced (internal init container entrypoint)
  fetch-context     Fetch and extract a submission's build context (internal Job entrypoint)
  scan-gate         Apply the scan policy to a build's Trivy report and hand felis-api the report and SBOM (internal Job entrypoint)
  push-image        Push a scanned image tarball to the registry (internal Job entrypoint)
  mirror-build-tools Copy kaniko, trivy, Trivy's DBs and the servers' Java runtimes into the registry (run by felis-build-tools.timer)
  server-migrate    Move a stopped world between approved nodes (start|status|retry|abort; requires root)
  node              Join, approve and update trusted daemon nodes (list|token|join-code|join|approve|upgrade|firewall; requires root)
  node-control      Run the host node-task service on an API-only Unix socket (requires root)
  node-probe        Verify reachability and observed sources (internal admission probe)
  archive-serve     Serve scoped one-use archive transfers on the controller (internal entrypoint)
  registry-gate     Authorize registry writes in front of registry:2 (internal sidecar entrypoint)
  artifact-cache    Serve the cluster's server-software download cache (internal Deployment entrypoint)
  manifests         Render the control-plane RBAC + NetworkPolicy install bundle as YAML
  apply             Create a MinecraftServer CRD (direct K8s write; use -f server.json)
  setup             Print or regenerate the one-time Web setup link (requires root/sudo)
  setup-link        Alias of setup: print or regenerate the one-time Web setup link (requires root/sudo)
  converge          Fill in fields a newer desired spec added to already-installed system servers
  rotate-token      Replace a generated credential and restart what reads it (velocity|limbo|build|ops|registry|forwarding|db; prints the plan, -yes applies; requires root/sudo)
  domain            Move the install to a new root domain on every surface that carries it, or check each one (set|check; requires root/sudo)
  start             Start every Felis service this host is set to run at boot, cluster first, and wait for the control plane (requires root/sudo)
  status            Print the platform at a glance: node, control plane, proxy, servers, backups, host, open alerts (requires root/sudo)
  doctor            Run every health check once, grouped by area, with where to look next; mails nothing (requires root/sudo)
  support-bundle    Collect status, doctor, logs and cluster state into one redacted tar.gz to share when asking for help (requires root/sudo)
  watchdog          Check the platform once and mail the owners what has gone wrong (run by felis-watchdog.timer)
  version           Print the build stamp of this binary
  update            Check platform versions; --apply installs a reviewed target
  break-glass       Open the local break-glass emergency console (TUI; requires root/sudo)

Run "felis <command> -h" for command-specific flags.
`

// The help aliases are not entries: they print usage rather than run a subcommand.
var commands = map[string]func(args []string, stdout, stderr io.Writer) int{
	"migrate":            cmdMigrate,
	"db":                 cmdDB,
	"offsite":            cmdOffsite,
	"operator":           cmdOperator,
	"api":                cmdAPI,
	"nano":               cmdNano,
	"reaper":             cmdReaper,
	"restore":            cmdRestore,
	"backup":             cmdBackup,
	"restore-host":       cmdRestoreHost,
	"stage-world":        cmdStageWorld,
	"backup-now":         cmdBackupNow,
	"ha":                 cmdHA,
	"panel-settings":     cmdPanelSettings,
	"files":              cmdFiles,
	"export":             cmdExport,
	"egress-gate":        cmdEgressGate,
	"fetch-context":      cmdFetchContext,
	"scan-gate":          cmdScanGate,
	"push-image":         cmdPushImage,
	"mirror-build-tools": cmdMirrorBuildTools,
	"registry-gate":      cmdRegistryGate,
	"archive-serve":      cmdArchiveServe,
	"node":               cmdNode,
	"node-control":       cmdNodeControl,
	"server-migrate":     cmdServerMigrate,
	"node-probe":         cmdNodeProbe,
	"manifests":          cmdManifests,
	"apply":              cmdApply,
	"setup":              cmdSetup,
	"setup-link":         cmdSetup,
	"converge":           cmdConverge,
	"rotate-token":       cmdRotateToken,
	"domain":             cmdDomain,
	"break-glass":        cmdBreakGlass,
	"bootstrap-assets":   cmdBootstrapAssets,
	"init-forwarding":    cmdInitForwarding,
	"init-volume":        cmdInitVolume,
	"install-server":     cmdInstallServer,
	"install-self":       cmdInstallSelf,
	"launch":             cmdLaunch,
	"hibernate":          cmdHibernate,
	"artifact-cache":     cmdArtifactCache,
	"pin-images":         cmdPinImages,
	"image-bundle":       cmdImageBundle,
	"version":            cmdVersion,
	"update":             cmdUpdate,
	"watchdog":           cmdWatchdog,
	"start":              cmdStart,
	"status":             cmdStatus,
	"doctor":             cmdDoctor,
	"support-bundle":     cmdSupportBundle,
}

// commandAliases keep earlier spellings working without listing them in usage.
var commandAliases = map[string]string{"breakGlass": "break-glass"}

// run dispatches a subcommand. It is separate from main so the router is
// testable without spawning a process.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return 0
	}
	if name, ok := commandAliases[cmd]; ok {
		cmd = name
	}
	if fn, ok := commands[cmd]; ok {
		return fn(rest, stdout, stderr)
	}
	fmt.Fprintf(stderr, "felis: unknown command %q\n\n%s", cmd, usage)
	return 2
}
