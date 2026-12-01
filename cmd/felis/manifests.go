package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"

	"felis.lolicon.best/internal/platform"
)

// multiFlag collects a repeatable string flag (e.g. --velocity-cidr a --velocity-cidr b).
type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }

func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

// Full rendering requires explicit deployment inputs; --only postgres omits image and proxy-CIDR requirements.
func cmdManifests(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("manifests", flag.ContinueOnError)
	fs.SetOutput(stderr)
	distributed := fs.Bool("distributed", false, "enable approved workers and archive transport")
	controller := fs.String("controller-node", "", "protected controller identity for A")
	controllerHA := fs.Bool("controller-ha", false, "spread the control plane over several controllers: any controller may run it, and its volumes are replicated (requires --distributed and Longhorn)")
	replicatedClass := fs.String("replicated-class", "", "StorageClass of the control plane's volumes with --controller-ha (default felis-replicated)")
	postgresStorage := fs.String("postgres-storage", "", "capacity of the replicated database volume with --controller-ha (default 10Gi)")
	probe := fs.String("egress-probe", "", "reachable controller host:port denied to game Pods")
	var registryNodes multiFlag
	fs.Var(&registryNodes, "registry-node-cidr", "exact node pull source for the registry (repeatable)")
	socket := fs.String("node-control-socket", "", "host node-control Unix socket (optional, API only)")
	nodeControlNode := fs.String("node-control-node", "", "controller hostname hosting the socket")
	controlNS := fs.String("control-namespace", platform.DefaultControlNamespace, "namespace the control plane (api/operator/reaper) runs in")
	minecraftNS := fs.String("minecraft-namespace", platform.DefaultMinecraftNamespace, "namespace MinecraftServer workloads run in")
	buildNS := fs.String("build-namespace", platform.DefaultBuildNamespace, "namespace image-build Jobs run in")
	registryNS := fs.String("registry-namespace", "", "namespace of the in-cluster registry (default: control namespace)")
	registryPort := fs.Int("registry-port", 5000, "port the in-cluster registry listens on")
	panelNodePort := fs.Int("panel-node-port", int(platform.DefaultPanelNodePort), "NodePort that exposes the built-in HTTPS panel/API origin")
	felisImage := fs.String("felis-image", "", "container image the felis-api/operator Deployments run, also passed through as FELIS_IMAGE (REQUIRED)")
	registryImage := fs.String("registry-image", "", "in-cluster registry image (default: registry 2.8.3, pinned by digest)")
	postgresImage := fs.String("postgres-image", "", "control-plane database image (default: PostgreSQL 18.6, pinned by digest)")
	only := fs.String("only", "", `render one part of the bundle instead of all of it: "postgres", "replicated-class", "velocity", or "cloudflared"`)
	cloudflaredImage := fs.String("cloudflared-image", "", "container image for in-cluster Cloudflare Tunnel connector (default: pinned cloudflare/cloudflared)")
	velocityImage := fs.String("velocity-image", "", "container JRE image for in-cluster Velocity proxy (default: pinned Temurin 25 JRE)")
	velocityGamePort := fs.Int("velocity-game-port", int(platform.DefaultVelocityGamePort), "hostPort/containerPort exposed by the in-cluster Velocity proxy")
	velocityXmx := fs.String("velocity-xmx", platform.DefaultVelocityXmx, "JVM max heap size for in-cluster Velocity proxy (e.g. 1G, 768M)")
	velocityDir := fs.String("velocity-dir", platform.DefaultVelocityDir, "host directory holding velocity.jar, velocity.toml, forwarding.secret and plugins")
	velocityLegacyServers := fs.String("velocity-legacy-servers", "", "comma-separated servers using legacy forwarding on the in-cluster Velocity proxy")
	velocityUID := fs.Int64("velocity-uid", int64(platform.ControlPlaneUID), "numeric UID the in-cluster Velocity container runs as")
	velocityGID := fs.Int64("velocity-gid", int64(platform.ControlPlaneUID), "numeric GID the in-cluster Velocity container runs as")
	backupPVC := fs.String("backup-pvc", "felis-backups", "name of the world-archive PVC this bundle renders in the Minecraft namespace and advertises to the backup/restore executors via FELIS_BACKUP_PVC (default: felis-backups; pass an empty value to render none, leaving backup/restore answering 503)")
	worldsHostPath := fs.String("worlds-host-path", "", "node directory the reaper reads worlds from: each world PVC resolves as <path>/<pvc>, or as the stock local-path directory <path>/<pv-name>_<ns>_<pvc-name> (k3s storage root: /var/lib/rancher/k3s/storage); enables the reaper CronJob (requires --archive-local-path and a non-empty --backup-pvc)")
	archiveLocalPath := fs.String("archive-local-path", "", "path the backup PVC is mounted at in the reaper CronJob; MUST equal felis.toml [archive] local_path. With the backup PVC alone it renders the retention-only CronJob, which deletes backups past their expiry and never touches a world")
	registryStorage := fs.String("registry-storage", "", "capacity the registry PVC requests (default 10Gi; k3s local-path does not enforce it)")
	uploadsStorage := fs.String("uploads-storage", "", "capacity the uploads PVC requests (default 5Gi; k3s local-path does not enforce it)")
	backupStorage := fs.String("backup-storage", "", "capacity the world-archive PVC requests (default 10Gi; k3s local-path does not enforce it)")
	artifactsStorage := fs.String("artifacts-storage", "", "capacity the server-software download cache PVC requests (default 10Gi; the cache evicts to stay within 90% of it)")
	reaperNode := fs.String("reaper-node", "", "node that holds --worlds-host-path: pins the reaper CronJob's pod there via nodeSelector kubernetes.io/hostname (multi-node clusters need this, or the reaper may schedule where the hostPath is empty)")
	buildToolsStatusHostPath := fs.String("build-tools-status-host-path", "", "host directory mounted by the in-cluster felis-build-tools CronJob to record status.json (e.g. /var/lib/felis/build-tools)")
	var velocityCIDRs, packageCIDRs, serverDenyCIDRs, serverAllowCIDRs multiFlag
	fs.Var(&velocityCIDRs, "velocity-cidr", "CIDR of a Velocity proxy host allowed to reach game port 25565 (repeatable, REQUIRED)")
	fs.Var(&packageCIDRs, "package-cidr", "CIDR of a package mirror build Pods may reach (repeatable; default none = no internet egress)")
	fs.Var(&serverDenyCIDRs, "server-egress-deny-cidr", "extra CIDR game server pods may never reach, e.g. the node's public address (repeatable)")
	fs.Var(&serverAllowCIDRs, "server-egress-allow-cidr", "private CIDR game server pods may reach despite the private-range block, e.g. a LAN database (repeatable)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *only != "" {
		return renderPartialManifest(*only, platform.Params{
			ControllerNode: *controller, Distributed: *distributed, ControllerHA: *controllerHA,
			ReplicatedStorageClass: *replicatedClass, PostgresStorage: *postgresStorage,
			ControlNamespace: *controlNS, MinecraftNamespace: *minecraftNS, PostgresImage: *postgresImage,
			VelocityImage: *velocityImage, VelocityGamePort: int32(*velocityGamePort),
			VelocityXmx: *velocityXmx, VelocityDir: *velocityDir,
			VelocityLegacyServers: *velocityLegacyServers,
			VelocityUID:           *velocityUID, VelocityGID: *velocityGID,
			CloudflaredImage: *cloudflaredImage,
		}, stdout, stderr)
	}
	params := platform.Params{
		NodeControlSocket: *socket, NodeControlNode: *nodeControlNode,
		Distributed: *distributed, ControllerNode: *controller, ControllerHA: *controllerHA, ReplicatedStorageClass: *replicatedClass, PostgresStorage: *postgresStorage, EgressProbe: *probe, RegistryNodeCIDRs: registryNodes,
		ControlNamespace: *controlNS, MinecraftNamespace: *minecraftNS, BuildNamespace: *buildNS, RegistryNamespace: *registryNS,
		RegistryPort: int32(*registryPort), PanelNodePort: int32(*panelNodePort),
		FelisImage: *felisImage, RegistryImage: *registryImage, PostgresImage: *postgresImage,
		BackupPVC: *backupPVC, WorldsHostPath: *worldsHostPath, ReaperNode: *reaperNode, BuildToolsStatusHostPath: *buildToolsStatusHostPath, ArchiveLocalPath: *archiveLocalPath,
		VelocityCIDRs: []string(velocityCIDRs), PackageSourceCIDRs: []string(packageCIDRs),
		ServerEgressDenyCIDRs: []string(serverDenyCIDRs), ServerEgressAllowCIDRs: []string(serverAllowCIDRs),
		RegistryStorage: *registryStorage, UploadsStorage: *uploadsStorage, BackupStorage: *backupStorage, ArtifactsStorage: *artifactsStorage,
	}
	if code := validateManifestFlags(params, stderr); code != 0 {
		return code
	}
	if err := params.Validate(); err != nil {
		fmt.Fprintf(stderr, "felis manifests: %v\n", err)
		return 2
	}
	return renderManifests(stdout, stderr, platform.Objects(params))
}

func renderPartialManifest(only string, params platform.Params, stdout, stderr io.Writer) int {
	switch only {
	case "postgres":
		return renderManifests(stdout, stderr, platform.PostgresObjects(params))
	case "replicated-class":
		return renderManifests(stdout, stderr, []platform.Object{platform.ReplicatedStorageClass(platform.Params{ControllerHA: true, ReplicatedStorageClass: params.ReplicatedStorageClass})})
	case "velocity":
		return renderManifests(stdout, stderr, platform.VelocityObjects(params))
	case "cloudflared":
		return renderManifests(stdout, stderr, platform.CloudflaredObjects(params))
	default:
		fmt.Fprintf(stderr, "felis manifests: --only %q: the parts that render alone are \"postgres\", \"replicated-class\", \"velocity\" and \"cloudflared\"\n", only)
		return 2
	}
}

func validateManifestFlags(p platform.Params, stderr io.Writer) int {
	// Keep proxy placement explicit. This matters for remote proxies and documents
	// the expected source even when Velocity runs on the resident node.
	if len(p.VelocityCIDRs) == 0 {
		fmt.Fprintln(stderr, "felis manifests: at least one --velocity-cidr is required "+
			"(pass the Velocity proxy host CIDR, e.g. --velocity-cidr 10.0.0.5/32)")
		return 2
	}
	// Require --felis-image for workloads and the restore image passthrough.
	if p.FelisImage == "" {
		fmt.Fprintln(stderr, "felis manifests: --felis-image is required "+
			"(the felis-api/operator Deployments run it and it is passed through as FELIS_IMAGE, e.g. --felis-image registry.felis.svc:5000/felis:v1)")
		return 2
	}
	for _, group := range [][]string{p.VelocityCIDRs, p.PackageSourceCIDRs, p.ServerEgressDenyCIDRs, p.ServerEgressAllowCIDRs} {
		for _, cidr := range group {
			if _, _, err := net.ParseCIDR(cidr); err != nil {
				fmt.Fprintf(stderr, "felis manifests: invalid CIDR %q: %v\n", cidr, err)
				return 2
			}
		}
	}
	if p.PanelNodePort < 30000 || p.PanelNodePort > 32767 {
		fmt.Fprintf(stderr, "felis manifests: --panel-node-port must be in Kubernetes NodePort range 30000-32767 (got %d)\n", p.PanelNodePort)
		return 2
	}
	// The node pin exists only for the reaper's hostPath: naming a node without the
	// worlds root would be silently dropped (no CronJob renders), so fail loud like
	// the storage-trio check below.
	if p.ReaperNode != "" && p.WorldsHostPath == "" && !p.Distributed {
		fmt.Fprintln(stderr, "felis manifests: --reaper-node requires --worlds-host-path "+
			"(it pins the reaper CronJob, which renders only with the retention storage trio)")
		return 2
	}
	if code := validateManifestReaperStorage(p, stderr); code != 0 {
		return code
	}
	if p.NodeControlSocket != "" && (!filepath.IsAbs(p.NodeControlSocket) || p.NodeControlNode == "") {
		fmt.Fprintln(stderr, "node-control requires an absolute socket and its controller hostname")
		return 2
	}
	return 0
}

func validateManifestReaperStorage(p platform.Params, stderr io.Writer) int {
	// Retention requires world storage, a backup PVC, and a mount path matching archive.local_path.
	// The backup PVC defaults to felis-backups; retention additionally needs --worlds-host-path.
	if p.WorldsHostPath != "" {
		if p.BackupPVC == "" || p.ArchiveLocalPath == "" {
			fmt.Fprintln(stderr, "felis manifests: --worlds-host-path enables the reaper CronJob and requires "+
				"--archive-local-path (must equal felis.toml [archive] local_path) and a non-empty --backup-pvc "+
				"(the archive store; default felis-backups)")
			return 2
		}
		// Warn about deployment prerequisites that rendering cannot verify.
		pin := "the CronJob sets NO nodeSelector: a single-node starter pins it to the worlds implicitly, but on a " +
			"multi-node cluster you MUST pass --reaper-node <name> (or add a nodeSelector) for the node holding the " +
			"worlds, or the reaper may schedule where the hostPath is empty"
		if p.ReaperNode != "" {
			pin = fmt.Sprintf("the CronJob and its worlds-root PV are pinned to node %q via kubernetes.io/hostname — "+
				"keep this pointed at the node that actually holds the world volumes", p.ReaperNode)
		}
		fmt.Fprintf(stderr, "felis manifests: note: rendering the retention reaper CronJob (worlds hostPath %q). "+
			"These points are NOT verified here:\n"+
			"  - the node's world volumes must actually live below %s: the reaper resolves a world as "+
			"%s/<pvc>, then as the stock local-path directory <path>/<pv-name>_<ns>_<pvc-name> (what k3s "+
			"writes under /var/lib/rancher/k3s/storage). Any other provisioner needs its volumes exposed as "+
			"<path>/<pvc>, or each candidate's archive fails and the world is preserved;\n"+
			"  - %s.\n", p.WorldsHostPath, p.WorldsHostPath, p.WorldsHostPath, pin)
		return 0
	}
	if p.Distributed {
		return 0
	}
	switch {
	case p.ArchiveLocalPath != "" && p.BackupPVC == "":
		fmt.Fprintln(stderr, "felis manifests: --archive-local-path names where the backup PVC is mounted, "+
			"but --backup-pvc is empty (no archive store renders); drop one or the other")
		return 2
	case p.ArchiveLocalPath != "":
		fmt.Fprintln(stderr, "felis manifests: note: rendering the reaper CronJob retention-only: backups past "+
			"their expiry are deleted daily, idle worlds are never archived or deleted "+
			"(pass --worlds-host-path to reap them too)")
	case p.BackupPVC != "":
		fmt.Fprintln(stderr, "felis manifests: note: reaper CronJob not rendered: backups are never expired, so "+
			"the archive store only grows until the disk fills (pass --archive-local-path, equal to felis.toml "+
			"[archive] local_path, for the retention-only CronJob, and --worlds-host-path as well to reap idle worlds)")
	default:
		fmt.Fprintln(stderr, "felis manifests: note: reaper CronJob not rendered (backups are disabled)")
	}
	return 0
}

func renderManifests(stdout, stderr io.Writer, objs []platform.Object) int {
	out, err := platform.RenderObjects(objs)
	if err != nil {
		fmt.Fprintf(stderr, "felis manifests: render: %v\n", err)
		return 1
	}
	if _, err := stdout.Write(out); err != nil {
		fmt.Fprintf(stderr, "felis manifests: write: %v\n", err)
		return 1
	}
	return 0
}
