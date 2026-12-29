package main

import (
	"fmt"
	"io"
)

const usage = `felis — Kubernetes-native Minecraft server orchestration

Usage:
  felis <command> [flags]

Commands:
  migrate up        Apply embedded database migrations under an advisory lock
  db                Back up, verify, list and restore the control-plane database (backup|restore|verify|list|check)
  offsite           Copy world archives, database bundles, user images and uploads to an off-site bucket, and fetch them back (sync|status|list|fetch-db|fetch-worlds|fetch-images|fetch-uploads|keygen)
  restore-host      Rebuild this install from the off-site copy: database, images, uploads, servers and worlds (the panel's rebuild Job runs it)
  operator          Run the MinecraftServer controller-manager
  api               Run the felis-api HTTP server
  nano              Run the Felis-nano hasJoined multiplexer (multi-Yggdrasil, no control plane)
  reaper            Run the world reaper / backup batch
  restore           Extract a world archive into a world volume (internal Job entrypoint)
  backup            Archive a world into the backup store and record it (internal Job entrypoint)
  stage-world       Copy a running server's frozen world into a live backup's scratch volume (internal init container entrypoint)
  files             List, read, write, mkdir, delete, rename, upload or unzip one path in a stopped server's world (internal Job entrypoint)
  export            Archive a stopped server's world, or read one of its backups, and hand it to felis-api for download (internal Job entrypoint)
  egress-gate       Hold a build or game server pod until its egress NetworkPolicy is enforced (internal init container entrypoint)
  fetch-context     Fetch and extract a submission's build context (internal Job entrypoint)
  scan-gate         Apply the scan policy to a build's Trivy report and hand felis-api the report and SBOM (internal Job entrypoint)
  push-image        Push a scanned image tarball to the registry (internal Job entrypoint)
  mirror-build-tools Copy BuildKit, Trivy, Trivy's DBs and the servers' Java runtimes into the registry (the felis-build-tools CronJob runs it)
  server-migrate    Move a stopped world between approved nodes (start|status|retry|abort)
  node              Bind a worker host to the controller (join, on the worker), or approve and fence nodes (approve|fence)
  node-io           Serve this machine's disk counters to felis-api (felis-node-io DaemonSet)
  controller-watch  Release the replicated volumes of a controller that lost power (felis-controller-watch DaemonSet)
  archive-serve     Serve scoped one-use archive transfers on the controller (internal entrypoint)
  registry-gate     Authorize registry writes in front of registry:2 (internal sidecar entrypoint)
  artifact-cache    Serve the cluster's server-software download cache (internal Deployment entrypoint)
  apply             Create a MinecraftServer CRD (direct K8s write; use -f server.json)
  setup             Print or regenerate the one-time Web setup link
  setup-link        Alias of setup: print or regenerate the one-time Web setup link
  converge          Fill in fields a newer desired spec added to already-installed system servers
  domain            Move the install to a new root domain on every surface that carries it, or check each one (set|check)
  access            Open the panel on its own port again when its reverse proxy or Cloudflare Tunnel no longer works (local)
  doctor            Run every health check once, grouped by area, with where to look next; mails nothing
  watchdog          Check the platform once and mail the owners what has gone wrong (the felis-watchdog CronJob runs it)
  version           Print the build stamp of this binary
  update            Check platform versions; the install command upgrades the installation
  break-glass       Open the break-glass emergency console (TUI)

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
	"server-migrate":     cmdServerMigrate,
	"node-io":            cmdNodeIO,
	"controller-watch":   cmdControllerWatch,
	"apply":              cmdApply,
	"setup":              cmdSetup,
	"setup-link":         cmdSetup,
	"converge":           cmdConverge,
	"domain":             cmdDomain,
	"access":             cmdAccess,
	"break-glass":        cmdBreakGlass,
	"init-forwarding":    cmdInitForwarding,
	"init-volume":        cmdInitVolume,
	"install-server":     cmdInstallServer,
	"install-self":       cmdInstallSelf,
	"launch":             cmdLaunch,
	"quit-game":          cmdQuitGame,
	"hibernate":          cmdHibernate,
	"artifact-cache":     cmdArtifactCache,
	"version":            cmdVersion,
	"update":             cmdUpdate,
	"watchdog":           cmdWatchdog,
	"doctor":             cmdDoctor,
}

// commandAliases keep earlier spellings working without listing them in usage.
var commandAliases = map[string]string{"breakGlass": "break-glass"}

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
	fmt.Fprintf(stderr, "felis: unknown command %q\nRun \"felis help\" to list the commands.\n", cmd)
	return 2
}
