#!/usr/bin/env bash
# Default uninstall keeps every volume, Secret and namespace so rerunning the installer restores the install; --purge deletes them.
set -Eeuo pipefail

case ":$PATH:" in
  *:/usr/local/bin:*) ;;
  *) export PATH="/usr/local/bin:$PATH" ;;
esac

DATA_DIR="${DATA_DIR:-/var/lib/felis}"
RETAIN_DIR="${DATA_DIR}/retained"
FELIS_CLI=/usr/local/bin/felis
PROFILE_SCRIPT=/etc/profile.d/felis.sh
SWAP_FILE=/var/lib/felis/swap/swapfile
SWAP_UNIT=/etc/systemd/system/var-lib-felis-swap-swapfile.swap
SWAPPINESS_FILE=/etc/sysctl.d/99-zz-felis-swappiness.conf
K3S_BIN_DIR="${K3S_BIN_DIR:-/usr/local/bin}"
K3S_STORAGE="${K3S_STORAGE:-/var/lib/rancher/k3s/storage}"
K3S_CONFIG_DIR=/etc/rancher/k3s
K3S_REGISTRIES="${K3S_CONFIG_DIR}/registries.yaml"
K3S_ETCD_DIR="${K3S_ETCD_DIR:-/var/lib/rancher/k3s/server/db/etcd}"
HA_CONFIG="${K3S_CONFIG_DIR}/config.yaml.d/20-felis-ha.yaml"
NODE_NAME_FILE="${K3S_CONFIG_DIR}/config.yaml.d/05-node-name.yaml"
KUBELET_KUBECONFIG="${KUBELET_KUBECONFIG:-/var/lib/rancher/k3s/agent/kubelet.kubeconfig}"
LONGHORN_DIR="${LONGHORN_DIR:-/var/lib/longhorn}"
LOCK_FILE=/run/felis-install.lock
# The installer lists here the ports it opened in firewalld, one "<zone> <port>/<protocol>" per line.
PORTS_OPENED="${DATA_DIR}/firewalld-ports"
# Installers without that list recorded here which of their ports were open before the first install.
PORTS_OPEN_BEFORE="${DATA_DIR}/ports-open-before"
# This file exists while a purge removes k3s from a controller of a highly available cluster.
HA_PURGE_MARK="${DATA_DIR}/ha-purge-unfinished"
INHERITED_KUBECONFIG="${KUBECONFIG:-}"
export KUBECONFIG="${K3S_CONFIG_DIR}/k3s.yaml"
# Helm prefers these settings to KUBECONFIG.
unset ${!HELM_KUBE@}
CONTROL_NS="${FELIS_NAMESPACE:-felis}"
GAME_NS="minecraft"
BUILD_NS="felis-build"
FELIS_NAMESPACES=()
# Holds game namespaces outside FELIS_NAMESPACES too, which stay after a purge.
GAME_NAMESPACES=()
FELIS_CRD="minecraftservers.felis.lolicon.best"
SERVER_SELECTOR="felis.lolicon.best/managed-by=felis-operator"
RECLAIM_ANNOTATION="felis.lolicon.best/reclaim-policy"
POD_CIDR="10.42.0.0/16"
SERVICE_CIDR="10.43.0.0/16"
PANEL_NODEPORT="30443"
GAME_PORT="25565"
CONFIRM_TTY="${CONFIRM_TTY:-/dev/tty}"

PURGE=0
K3S_MODE=auto
BACKUP=1
ASSUME_YES=0
RELEASE=0
OTHERS=""
SHARED=""
CLUSTER=0
HA=0
WORKER=0
SERVERS=""
PEERS=""
WORKERS=""
SELF=""
FIREWALL_CHANGED=0
PORTS_CLOSED=0
PURGE_LEFT=0
VOLUMES_LEFT=0
CORDONED=0

log()  { printf '\033[1;36m[felis]\033[0m %s\n' "$*"; }
ok()   { printf '\033[1;32m[ ok ]\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m[warn]\033[0m %s\n' "$*" >&2; }
die() {
  printf '\033[1;31m[fail]\033[0m %s\n' "$*" >&2
  [ "$CORDONED" = 0 ] || warn "${SELF} takes no new Pods now; to keep it in the cluster, run: sudo k3s kubectl uncordon ${SELF}"
  exit 1
}

parse_args() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --purge) PURGE=1 ;;
      --keep-k3s) K3S_MODE=keep ;;
      --remove-k3s) K3S_MODE=remove ;;
      --no-backup) BACKUP=0 ;;
      --yes|-y) ASSUME_YES=1 ;;
      -h|--help) printf 'usage: uninstall.sh [--purge] [--keep-k3s|--remove-k3s] [--no-backup] [--yes]\n'; exit 0 ;;
      *) die "unknown option: $1 (see --help)" ;;
    esac
    shift
  done
}

kube() { "${K3S_BIN_DIR}/k3s" kubectl "$@"; }
k3s_server() { [ -x "${K3S_BIN_DIR}/k3s-uninstall.sh" ]; }
k3s_agent() { [ -x "${K3S_BIN_DIR}/k3s-agent-uninstall.sh" ]; }
k3s_present() { [ -x "${K3S_BIN_DIR}/k3s" ]; }

# felis_release_of prints the namespace of the Felis release that created namespace $1, or nothing when Felis did not create it.
felis_release_of() {
  kube get namespace "$1" --ignore-not-found \
    -o 'jsonpath={.metadata.annotations.meta\.helm\.sh/release-name} {.metadata.annotations.meta\.helm\.sh/release-namespace}' \
    | awk '$1 == "felis" { print $2 }'
}

server_namespaces() {
  local crd
  crd="$(kube get crd "$FELIS_CRD" --ignore-not-found -o name)" || return 1
  [ -n "$crd" ] || return 0
  kube get minecraftservers -A -o 'jsonpath={range .items[*]}{.metadata.namespace}{"\n"}{end}' | awk 'NF && !seen[$0]++'
}

# find_felis lists the namespaces Felis created.
find_felis() {
  local ns owner release database servers
  for ns in "$GAME_NS" "$BUILD_NS"; do
    owner="$(felis_release_of "$ns")" || return 1
    [ -n "$owner" ] || continue
    [ -z "${FELIS_NAMESPACE:-}" ] || [ "$owner" = "$FELIS_NAMESPACE" ] \
      || die "Felis is installed in the namespace ${owner}, and FELIS_NAMESPACE names ${FELIS_NAMESPACE}; nothing was changed"
    CONTROL_NS="$owner"
    FELIS_NAMESPACES+=("$ns")
  done
  release="$(kube -n "$CONTROL_NS" get secret -l owner=helm,name=felis -o name)" || return 1
  database="$(kube -n "$CONTROL_NS" get pvc felis-postgres-data --ignore-not-found -o name)" || return 1
  servers="$(server_namespaces)" || return 1
  [ -z "$release" ] || RELEASE=1
  if [ -n "${release}${database}" ]; then
    FELIS_NAMESPACES+=("$CONTROL_NS")
  fi
  ! owned "$GAME_NS" || servers+=$'\n'"$GAME_NS"
  mapfile -t GAME_NAMESPACES < <(awk 'NF && !seen[$0]++' <<< "$servers")
}

owned() { [[ " ${FELIS_NAMESPACES[*]} " == *" $1 "* ]]; }

# foreign_game_namespaces prints the namespaces with servers that a purge leaves in place.
foreign_game_namespaces() {
  local ns
  for ns in "${GAME_NAMESPACES[@]}"; do
    owned "$ns" || printf '%s\n' "$ns"
  done
}

# foreign_objects prints the top-level workloads and the volume claims in the control namespace that carry neither Felis's Helm release nor its labels.
foreign_objects() {
  owned "$CONTROL_NS" || return 0
  kube -n "$CONTROL_NS" get deployments,replicasets,statefulsets,daemonsets,cronjobs,jobs,pods,persistentvolumeclaims \
    -o 'jsonpath={range .items[*]}{.kind}/{.metadata.name}{"\t"}{.metadata.annotations.meta\.helm\.sh/release-name}{"\t"}{.metadata.labels.app\.kubernetes\.io/name}{"\t"}{.metadata.labels.felis\.lolicon\.best/server}{"\t"}{.metadata.ownerReferences[0].kind}{"\n"}{end}' \
    | awk -F '\t' -v ns="$CONTROL_NS" '$1 != "" && $2 != "felis" && $3 != "felis" && $4 == "" && $5 !~ /^(Deployment|ReplicaSet|StatefulSet|DaemonSet|CronJob|Job)$/ { print ns "/" tolower($1) }'
}

# foreign_workloads prints what the cluster holds besides k3s with its gateway-api-crd chart and Felis, which includes Longhorn and the other controllers under high availability.
foreign_workloads() {
  local namespaces objects releases
  namespaces="$(kube get namespaces -o 'jsonpath={range .items[*]}{.metadata.name}{"\n"}{end}')" || return 1
  objects="$(kube -n default get deployments,statefulsets,daemonsets,cronjobs,jobs,pods,persistentvolumeclaims,services,configmaps,secrets -o name)" || return 1
  releases="$(kube get secrets -A -l owner=helm -o 'jsonpath={range .items[*]}{.metadata.labels.name}{"\n"}{end}')" || return 1
  awk -v felis=" ${FELIS_NAMESPACES[*]} " -v ha="$HA" \
    '$0 != "" && $0 != "default" && $0 !~ /^kube-/ && !index(felis, " " $0 " ") && !(ha && $0 == "longhorn-system") { print "namespace/" $0 }' <<< "$namespaces"
  awk '$0 != "" && $0 != "service/kubernetes" && $0 != "configmap/kube-root-ca.crt" { print "default/" $0 }' <<< "$objects"
  awk -v ha="$HA" '$0 != "" && $0 != "felis" && $0 != "gateway-api-crd" && !(ha && $0 == "longhorn") && !seen[$0]++ { print "helm-release/" $0 }' <<< "$releases"
  [ -z "$SHARED" ] || printf '%s\n' "$SHARED"
  [ "$HA" = 1 ] || awk 'NF { print "node/" $0 }' <<< "$SERVERS"
}

# kubelet_name prints the name k3s registered this host under, or nothing when it did not register it.
kubelet_name() {
  local name
  name="$(kube --kubeconfig "$KUBELET_KUBECONFIG" auth whoami -o 'jsonpath={.status.userInfo.username}' 2>/dev/null || true)"
  printf '%s\n' "${name#system:node:}"
}

# node_name prints this host's node name; without the installer's setting the running kubelet knows the name the user chose.
node_name() {
  local name
  name="$(awk -F'"' '/^node-name:/ { print $2; exit }' "$NODE_NAME_FILE" 2>/dev/null || true)"
  if [ -z "$name" ] && [ "$CLUSTER" = 1 ]; then
    name="$(kubelet_name)"
  fi
  printf '%s\n' "${name:-$(uname -n | tr '[:upper:]' '[:lower:]')}"
}

# other_controllers prints the other controllers and whether each is Ready; without Felis's high availability every k3s server counts as one.
other_controllers() {
  local label=node-role.kubernetes.io/control-plane
  [ "$HA" = 0 ] || label=felis.node-restriction.kubernetes.io/role=controller
  kube get nodes -l "$label" \
    -o 'jsonpath={range .items[*]}{.metadata.name} {.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}' \
    | awk -v self="$SELF" 'NF && $1 != self'
}

# worker_nodes prints the nodes that are not k3s servers.
worker_nodes() {
  kube get nodes -l '!node-role.kubernetes.io/control-plane' -o 'jsonpath={range .items[*]}{.metadata.name}{"\n"}{end}'
}

# k3s_answers succeeds once the cluster answers; a stopped k3s server gets two minutes to start and is stopped again if it does not answer.
k3s_answers() {
  kube get namespaces >/dev/null 2>&1 && return 0
  k3s_server && ! systemctl is-active --quiet k3s || return 1
  log "starting k3s, which is not running"
  systemctl start --no-block k3s || return 1
  for _ in $(seq 1 60); do
    sleep 2
    kube get namespaces >/dev/null 2>&1 && return 0
  done
  systemctl stop k3s || true
  return 1
}

# k3s_fault prints the last fatal error k3s logged in the past five minutes, or the last error when none was fatal.
k3s_fault() {
  { journalctl -u k3s --since -5min --no-pager -o cat 2>/dev/null || true; } |
    awk '/level=fatal/ { fatal = $0 } /level=error/ { error = $0 } END { print (fatal ? fatal : error) }'
}

ha_purge_unfinished() { [ "$PURGE" = 1 ] && [ -e "$HA_PURGE_MARK" ]; }

# decide_k3s keeps k3s by default so the kept data stays usable; a purge also removes a k3s that ran only Felis.
decide_k3s() {
  if ! k3s_present; then
    K3S_MODE=absent
    ! ha_purge_unfinished || HA=1
    return 0
  fi
  if k3s_agent && ! k3s_server; then
    [ "$K3S_MODE" = remove ] || die "this is a worker node: it cannot reach the cluster, so pass --remove-k3s"
    WORKER=1
    return 0
  fi
  if [ -d "$K3S_ETCD_DIR" ] && [ -f "$HA_CONFIG" ]; then
    HA=1
  fi
  ! k3s_answers || CLUSTER=1
  SELF="$(node_name)"
  if [ "$CLUSTER" = 0 ] && [ "$K3S_MODE" != keep ] && ha_purge_unfinished; then
    HA=1
    K3S_MODE=remove
    return 0
  fi
  if [ "$CLUSTER" = 0 ]; then
    local fault
    fault="$(k3s_fault)"
    [ "$K3S_MODE" = remove ] || die "k3s does not answer through ${KUBECONFIG}${fault:+ (k3s: ${fault})}; see: journalctl -u k3s -n 50. Repair it, or pass --remove-k3s to remove it with everything in it"
    return 0
  fi
  local controllers
  controllers="$(other_controllers)" || die "k3s did not list the other controllers; nothing was changed, rerun once it answers"
  SERVERS="$(awk 'NF { print $1 }' <<< "$controllers")"
  PEERS="$(awk '$2 == "True" { print $1 }' <<< "$controllers")"
  WORKERS="$(worker_nodes)" || die "k3s did not list the workers; nothing was changed, rerun once it answers"
  find_felis || die "k3s did not say which namespaces belong to Felis; nothing was changed, rerun once it answers"
  SHARED="$(foreign_objects)" || die "k3s did not list what the namespace ${CONTROL_NS} holds; nothing was changed, rerun once it answers"
  OTHERS="$(foreign_workloads)" || die "k3s did not list what it holds; nothing was changed, rerun once it answers"
  [ "$K3S_MODE" = auto ] || return 0
  K3S_MODE=keep
  [ "$PURGE" = 1 ] || return 0
  if [ -z "$OTHERS" ]; then
    K3S_MODE=remove
  else
    log "k3s also holds what Felis did not create (${OTHERS//$'\n'/ }); leaving k3s installed"
  fi
}

# leaves_ha succeeds when this run takes only this controller out of a highly available cluster.
leaves_ha() { [ "$HA" = 1 ] && [ "$K3S_MODE" = remove ] && [ "$PURGE" = 0 ]; }

# cluster_survives succeeds when the cluster goes on after this run, here or on other controllers.
cluster_survives() {
  [ "$CLUSTER" = 1 ] || return 1
  [ "$K3S_MODE" = keep ] || [ "$HA" = 1 ] || [ -n "$SERVERS" ]
}

# cluster_purge succeeds when this run deletes Felis's namespaces through the cluster, because removing k3s here would leave volumes on other nodes.
cluster_purge() {
  [ "$PURGE" = 1 ] && [ "$CLUSTER" = 1 ] || return 1
  cluster_survives || [ -n "$WORKERS" ]
}

# strands_workers succeeds when this run ends the cluster its workers belong to.
strands_workers() {
  [ "$K3S_MODE" = remove ] && [ -n "$WORKERS" ] && ! leaves_ha || return 1
  [ "$HA" = 1 ] || [ -z "$SERVERS" ]
}

# refuse_foreign_node stops a removal of k3s on a host that k3s never registered because another one has the same name, whose servers it would stop.
refuse_foreign_node() {
  [ "$K3S_MODE" = remove ] && [ "$CLUSTER" = 1 ] && [ "$(kubelet_name)" != "$SELF" ] || return 0
  local registered held address register="restart k3s"
  registered="$(kube get node "$SELF" --ignore-not-found -o 'jsonpath={.status.addresses[?(@.type=="InternalIP")].address}')" \
    || die "k3s did not say which host the node ${SELF} is; nothing was changed, rerun once it answers"
  held="$({ ip -o addr show 2>/dev/null || true; } | awk '{ split($4, a, "/"); print a[1] }')"
  [ "$HA" = 0 ] || register="rerun the installer with the same --join-controller options"
  for address in $registered; do
    grep -qxF "$address" <<< "$held" \
      || die "the node ${SELF} is another host of this cluster (${address}), and this uninstall would take that one out. Give this host a name of its own (sudo hostnamectl set-hostname <name>), ${register}, then run this uninstall again. Nothing was changed"
  done
}

# refuse_shared_purge stops a purge that would delete what somebody else keeps in Felis's control namespace.
refuse_shared_purge() {
  [ -n "$SHARED" ] && [ "$PURGE" = 1 ] && cluster_survives || return 0
  die "the namespace ${CONTROL_NS} also holds what Felis did not create (${SHARED//$'\n'/ }), and --purge deletes the whole namespace; move it to another namespace first, or uninstall without --purge. Nothing was changed"
}

# detect_longhorn_volumes treats a cluster that keeps Felis's volumes on Longhorn as highly available, whoever set up its etcd.
detect_longhorn_volumes() {
  [ "$HA" = 0 ] && [ "$K3S_MODE" = remove ] && [ "$PURGE" = 0 ] && [ "$CLUSTER" = 1 ] || return 0
  local volumes
  volumes="$(felis_volumes "${FELIS_NAMESPACES[@]}" "${GAME_NAMESPACES[@]}")" || die "k3s did not list the volumes; nothing was changed, rerun once it answers"
  [[ "$volumes" != *" driver.longhorn.io"* ]] || HA=1
}

# refuse_stranded_replicas stops the last controller online from leaving its cluster, which would leave Felis's volumes as bare Longhorn replicas.
refuse_stranded_replicas() {
  leaves_ha && [ "$CLUSTER" = 1 ] && [ -z "$PEERS" ] || return 0
  die "no other controller of this cluster is online, and removing k3s here would leave the database and worlds as bare Longhorn replicas in ${LONGHORN_DIR}; uninstall without --remove-k3s to keep them in the cluster, or copy them off and pass --purge"
}

# etcd_servers prints each member of etcd and whether it is up; a cordoned one counts as down, because a controller that is being taken out is cordoned first.
etcd_servers() {
  kube get nodes -l node-role.kubernetes.io/etcd \
    -o 'jsonpath={range .items[*]}{.metadata.name} {.status.conditions[?(@.type=="Ready")].status} {.spec.unschedulable}{"\n"}{end}' \
    | awk 'NF { print $1, ($2 == "True" && $3 != "true" ? "up" : "down") }'
}

# needs_majority succeeds when etcd has to keep running on the servers that stay; the controllers of a purged cluster go below its majority on purpose.
needs_majority() {
  [ "$K3S_MODE" = remove ] && [ "$CLUSTER" = 1 ] && [ -n "$SERVERS" ] && [ -d "$K3S_ETCD_DIR" ] || return 1
  [ "$HA" = 0 ] || [ "$PURGE" = 0 ]
}

# refuse_lost_majority stops when the servers that stay could not run etcd.
refuse_lost_majority() {
  needs_majority || return 0
  local members total up down advice="add a controller first"
  members="$(etcd_servers)" || die "k3s did not list the members of etcd, so nothing was removed; rerun once it answers"
  total="$(wc -l <<< "$members")"
  up="$(awk -v self="$SELF" '$1 != self && $2 == "up"' <<< "$members" | wc -l)"
  [ $((2 * up)) -le "$total" ] || return 0
  down="$(awk -v self="$SELF" '$1 != self && $2 == "down" { print $1 }' <<< "$members")"
  [ -z "$down" ] \
    || advice="bring back ${down//$'\n'/ } (a cordoned one with: sudo k3s kubectl uncordon <name>), delete those that are gone for good with: sudo k3s kubectl delete node <name>, or add a controller"
  die "removing k3s here would leave $((up)) of $((total)) controllers running, and the cluster stops with half of them or fewer; ${advice}. Without --remove-k3s this uninstall removes Felis and leaves k3s running. Nothing was removed"
}

# close_node cordons this host, which counts it as down for a run on another server, and then checks etcd again because another server may have left since the first check.
close_node() {
  kube cordon "$SELF" >/dev/null || die "k3s did not close ${SELF} to new Pods, so nothing was removed; rerun once it answers"
  if ! ( refuse_lost_majority ); then
    kube uncordon "$SELF" >/dev/null || warn "${SELF} takes no new Pods until you run: sudo k3s kubectl uncordon ${SELF}"
    exit 1
  fi
  CORDONED=1
}

# leave_ha_cluster makes removing k3s without --purge take only this controller out, so Felis and its Longhorn volumes stay on the others.
leave_ha_cluster() {
  leaves_ha || return 0
  RELEASE=0
}

# refuse_unkept_data stops where Felis's data shall stay in the cluster but Helm would delete the namespaces or volume claims of a release from before they were marked as kept.
refuse_unkept_data() {
  [ "$PURGE" = 0 ] && [ "$RELEASE" = 1 ] && cluster_survives || return 0
  local manifest unkept
  manifest="$(helm get manifest felis -n "$CONTROL_NS")" \
    || die "Helm did not show what the release felis holds; nothing was changed, check: helm status felis -n ${CONTROL_NS}"
  unkept="$(awk '
    function report() { if (kind ~ /^(Namespace|PersistentVolumeClaim)$/ && !kept) print tolower(kind) "/" name }
    /^---/ { report(); kind = name = ""; kept = 0 }
    /^kind:/ { kind = $2 }
    /^  name:/ && name == "" { name = $2 }
    /^ +"?helm\.sh\/resource-policy"?: *"?keep/ { kept = 1 }
    END { report() }' <<< "$manifest")"
  [ -z "$unkept" ] \
    || die "this version of Felis cannot be uninstalled with its data kept, because Helm would delete ${unkept//$'\n'/ }; update Felis first by running the installer again (with --dev if there is no newer release), or pass --purge to delete the data. Nothing was changed"
}

# require_retain_room stops before anything changes when the volumes have to be copied to another filesystem that cannot hold them.
require_retain_room() {
  [ "$K3S_MODE" = remove ] && [ "$PURGE" = 0 ] && [ -d "$K3S_STORAGE" ] || return 0
  local target="$DATA_DIR" need free
  [ -d "$target" ] || target="${target%/*}"
  [ "$(stat -c %d "$K3S_STORAGE")" != "$(stat -c %d "$target")" ] || return 0
  need="$({ du -sm "$K3S_STORAGE" 2>/dev/null || true; } | awk 'END { print $1 }')"
  free="$(df -P -m "$target" | awk 'NR == 2 { print $4 }')"
  [ "$need" -lt "$free" ] \
    || die "the volumes in ${K3S_STORAGE} take ${need} MiB and would be copied to ${target}, which has ${free} MiB free; make room there first, or pass --purge to delete them. Nothing was changed"
}

require_helm() {
  [ "$RELEASE" = 1 ] || return 0
  command -v helm >/dev/null 2>&1 \
    || die "the Helm release felis is installed but the helm command is missing; install Helm 3.14 or newer first"
}

confirm() {
  [ "$ASSUME_YES" = 1 ] && return 0
  local want="yes" answer=""
  [ "$PURGE" = 1 ] && want="purge"
  # A piped script has no stdin to read from; the terminal is asked directly.
  { exec 3<"$CONFIRM_TTY" 4>>"$CONFIRM_TTY"; } 2>/dev/null || die "no terminal to confirm on; re-run with --yes"
  printf 'Type "%s" to continue: ' "$want" >&4
  read -r answer <&3 || true
  exec 3<&- 4>&-
  [ "$answer" = "$want" ] || die "not confirmed; nothing was changed"
}

firewalld_active() {
  command -v firewall-cmd >/dev/null 2>&1 && systemctl is-active --quiet firewalld
}

# controller_cli succeeds when the felis command is the controllers' script; workers have a compiled program.
controller_cli() { [ "$(head -c 2 "$FELIS_CLI" 2>/dev/null)" = '#!' ]; }

# installer_ports prints the zone and port of each opening the installer made in firewalld, which it does on controllers only.
installer_ports() {
  local port zone
  if [ -e "$PORTS_OPENED" ]; then
    cat "$PORTS_OPENED"
    return 0
  fi
  # An earlier uninstall that closed the ports removed both files.
  [ "$WORKER" = 0 ] && { [ -e "$PORTS_OPEN_BEFORE" ] || controller_cli; } || return 0
  zone="$(firewall-cmd --get-default-zone)"
  for port in "${PANEL_NODEPORT}/tcp" "${GAME_PORT}/tcp"; do
    grep -qsxF "$port" "$PORTS_OPEN_BEFORE" || printf '%s %s\n' "$zone" "$port"
  done
}

# ufw_rules prints the rules that Felis added to ufw; those that name an address serve k3s and stay with it.
ufw_rules() {
  local rules
  command -v ufw >/dev/null 2>&1 || return 0
  rules="$({ ufw show added 2>/dev/null || true; } | sed -n "s/^ufw \(allow .*\) comment 'Felis'\$/\1/p")"
  [ "$K3S_MODE" != keep ] || rules="$(grep -v '^allow from ' <<< "$rules" || true)"
  [ -z "$rules" ] || printf '%s\n' "$rules"
}

# local_volumes prints the claims whose volumes are stored on this host, which local-path names <pv>_<namespace>_<claim>.
local_volumes() {
  local dir name
  for dir in "$K3S_STORAGE"/*_*_*/; do
    [ -d "$dir" ] || continue
    name="${dir%/}"
    name="${name##*/}"
    name="${name#*_}"
    printf '%s\n' "${name/_//}"
  done
}

print_leave_plan() {
  local volumes peers="${PEERS//$'\n'/ }"
  volumes="$(local_volumes)"
  log "  this controller leaves the high-availability cluster; Felis and its Longhorn volumes stay on ${peers:-the other controllers}"
  if [ "$CLUSTER" = 1 ]; then
    log "  the game servers on this host shut down and save their worlds; those on other nodes keep running"
    log "  the panel is away for a few minutes if it runs here, while its Pods move to another controller"
  else
    log "  k3s here does not answer, so the rest of the cluster is not checked; the Longhorn replicas in ${LONGHORN_DIR} stay"
    log "  game servers still running on this host are stopped without a save"
  fi
  [ -n "$volumes" ] || return 0
  log "  the volumes stored on this host leave the cluster and move to ${RETAIN_DIR}/ for copying files out by hand: ${volumes//$'\n'/ }"
  log "  to keep these servers in the cluster with their current worlds, migrate them to another node before this"
}

# print_purge_dirs names the directories a purge deletes on this host.
print_purge_dirs() {
  [ "$PURGE" = 1 ] || return 0
  log "  PURGE: ${DATA_DIR} on this host"
  [ ! -d "$RETAIN_DIR" ] || log "  PURGE: the volumes an earlier uninstall kept in ${RETAIN_DIR}"
  [ "$HA" = 0 ] || [ "$K3S_MODE" = keep ] || log "  PURGE: the Longhorn replicas on this host (${LONGHORN_DIR})"
}

# print_worker_plan names the workers that lose their controller.
print_worker_plan() {
  strands_workers || return 0
  if [ "$PURGE" = 1 ]; then
    log "  the workers ${WORKERS//$'\n'/ } keep k3s until this uninstall runs on each of them too"
  else
    log "  the workers ${WORKERS//$'\n'/ } lose their controller; the servers on them stop too, and their worlds stay there until this uninstall runs on each of them"
  fi
}

print_plan() {
  local ports="" ufw foreign_game
  ! firewalld_active || ports="$(installer_ports)"
  ufw="$(ufw_rules)"
  foreign_game="$(foreign_game_namespaces)"
  foreign_game="${foreign_game//$'\n'/ }"
  log "this will remove from $(uname -n):"
  log "  ${FELIS_CLI} and its link in /usr/bin, ${PROFILE_SCRIPT}, the installer's k3s node settings (${K3S_CONFIG_DIR}/config.yaml.d/10-felis-*.yaml)"
  [ -z "$ports" ] || log "  the firewalld openings for the panel and the game, by zone (${ports//$'\n'/, })"
  [ "$K3S_MODE" = keep ] || ! firewalld_active || log "  the firewalld openings k3s needs between nodes"
  [ -z "$ufw" ] || log "  the ufw rules Felis added (${ufw//$'\n'/, })"
  ! swap_present || log "  the swap file the installer created (${SWAP_FILE})"
  print_purge_dirs
  case "$K3S_MODE" in
    keep)
      if [ "$RELEASE" = 1 ]; then
        log "  the Helm release felis: every Felis Pod stops, and game servers shut down and save their worlds"
      elif [ "${#GAME_NAMESPACES[@]}" -gt 0 ]; then
        log "  game servers that still run shut down and save their worlds"
      fi
      if [ "${#FELIS_NAMESPACES[@]}" = 0 ]; then
        log "  no namespace in k3s, which holds none that Felis created"
        [ "$PURGE" = 0 ] || log "  PURGE: the ${FELIS_CRD} CRD, unless servers still use it, and the platform's registry in ${K3S_REGISTRIES}; k3s stays"
        return 0
      fi
      if [ "$PURGE" = 1 ]; then
        log "  PURGE: the namespaces ${FELIS_NAMESPACES[*]} with every volume in them (database, database bundles,"
        log "  registry, uploads, worlds and world archives) and the platform's registry in ${K3S_REGISTRIES}; k3s stays"
        if [ -z "$foreign_game" ]; then
          log "  PURGE: the ${FELIS_CRD} CRD, unless servers in other namespaces still use it"
        else
          log "  kept: the namespaces ${foreign_game} with their servers and volumes, which --purge leaves in place, and the ${FELIS_CRD} CRD"
        fi
      else
        [ "$BACKUP" = 1 ] && [ "$RELEASE" = 1 ] && log "  after a final database bundle onto the felis-backups volume"
        log "  kept in k3s: the namespaces ${FELIS_NAMESPACES[*]}${foreign_game:+ ${foreign_game}}, their volumes and Secrets, the servers and the CRD;"
        log "  rerunning the installer brings the install back with them"
      fi
      ;;
    remove)
      if [ "$HA" = 1 ]; then
        log "  k3s on this host (${K3S_BIN_DIR}/k3s-uninstall.sh); the other controllers keep running theirs"
      elif [ -n "$SERVERS" ]; then
        log "  k3s on this host with the volumes stored here (${K3S_BIN_DIR}/k3s-uninstall.sh); the cluster stays on: ${SERVERS//$'\n'/ }"
        [ "$RELEASE" = 0 ] || log "  the Helm release felis in the whole cluster: every Felis Pod stops, and game servers shut down and save their worlds"
      else
        log "  k3s, with everything in it (${K3S_BIN_DIR}/k3s-uninstall.sh or k3s-agent-uninstall.sh)"
        [ -z "$OTHERS" ] || log "  including what Felis did not create: ${OTHERS//$'\n'/ }"
      fi
      if leaves_ha; then
        print_leave_plan
      elif cluster_purge; then
        log "  PURGE: Felis's namespaces with every volume in them across the whole cluster, on this and every other node"
      elif [ "$PURGE" = 1 ]; then
        log "  PURGE: every volume on this host"
      else
        [ "$BACKUP" = 1 ] && [ "$RELEASE" = 1 ] && log "  after a final database bundle onto the felis-backups volume"
        log "  kept: the volume directories move to ${RETAIN_DIR}/ for copying files out by hand"
        if [ "$WORKER" = 0 ] && [ -z "$SERVERS" ]; then
          log "  a reinstall starts empty: accounts, servers and settings do not come back; to keep them for a reinstall, leave out --remove-k3s"
        fi
      fi
      if [ -n "$foreign_game" ] && [ -n "$SERVERS" ] && cluster_purge; then
        log "  kept on the other controllers: the namespaces ${foreign_game} with their servers, which --purge leaves in place"
      fi
      print_worker_plan
      ;;
    absent) ;;
  esac
}

# volume_path prints the host directory of a claim's volume.
volume_path() { # namespace claim
  local pv
  pv="$(kube -n "$1" get pvc "$2" -o 'jsonpath={.spec.volumeName}' 2>/dev/null || true)"
  [ -n "$pv" ] || return 0
  kube get pv "$pv" -o 'jsonpath={.spec.hostPath.path}{.spec.local.path}' 2>/dev/null || true
}

final_backup() {
  [ "$PURGE" = 0 ] && [ "$BACKUP" = 1 ] && [ "$RELEASE" = 1 ] || return 0
  local cronjob job state
  cronjob="$(kube -n "$CONTROL_NS" get cronjob felis-db-backup --ignore-not-found -o name)" \
    || die "k3s did not say whether this install has a job for database bundles, so nothing was removed; rerun once it answers, or pass --no-backup to go on without a bundle"
  if [ -z "$cronjob" ]; then
    warn "this install has no felis-db-backup job; skipping the final database bundle"
    return 0
  fi
  job="felis-db-backup-uninstall-$(date +%s)"
  log "taking a final database bundle"
  kube -n "$CONTROL_NS" create job "$job" --from=cronjob/felis-db-backup >/dev/null \
    || die "could not start the final database bundle, so nothing was removed; pass --no-backup to go on without one"
  for _ in $(seq 1 450); do
    state="$(kube -n "$CONTROL_NS" get job "$job" -o 'jsonpath={range .status.conditions[?(@.status=="True")]}{.type} {end}' 2>/dev/null || true)"
    case " $state " in
      *" Complete "*)
        ok "database bundle written to the felis-backups volume ($(volume_path "$CONTROL_NS" felis-backups))"
        return 0
        ;;
      *" Failed "*)
        die "the final database bundle failed, so nothing was removed (see: k3s kubectl -n ${CONTROL_NS} logs job/${job}); pass --no-backup to go on without one"
        ;;
    esac
    sleep 2
  done
  die "the final database bundle did not finish in 15 minutes, so nothing was removed; pass --no-backup to go on without one"
}

# retain_volumes keeps each Felis volume's directory even if its claim is deleted; the annotation tells the next install which reclaim policy to restore.
retain_volumes() {
  local volumes pv policy
  volumes="$(felis_volumes "${FELIS_NAMESPACES[@]}" "${GAME_NAMESPACES[@]}")" \
    || die "k3s did not list Felis's volumes, so nothing was removed; rerun once it answers"
  [ -n "$volumes" ] || return 0
  while read -r pv policy _; do
    [ "$policy" != Retain ] || continue
    kube patch pv "$pv" -p "{\"metadata\":{\"annotations\":{\"${RECLAIM_ANNOTATION}\":\"${policy}\"}},\"spec\":{\"persistentVolumeReclaimPolicy\":\"Retain\"}}" >/dev/null \
      || die "k3s did not set the volume ${pv} to Retain, so nothing was removed; rerun once it answers"
  done <<< "$volumes"
  ok "Felis's volumes set to Retain"
}

# felis_volumes prints each volume claimed from the namespaces given, its reclaim policy and its CSI driver, if it has one.
felis_volumes() {
  kube get pv -o 'jsonpath={range .items[*]}{.metadata.name} {.spec.claimRef.namespace} {.spec.persistentVolumeReclaimPolicy} {.spec.csi.driver}{"\n"}{end}' \
    | awk -v felis=" $* " '$2 != "" && index(felis, " " $2 " ") { print $1, $3, $4 }'
}

uninstall_release() {
  if [ "$RELEASE" = 1 ]; then
    log "uninstalling the Helm release felis"
    helm uninstall felis -n "$CONTROL_NS" --wait --timeout 5m >/dev/null \
      || die "helm uninstall felis failed; run it again or check: helm status felis -n ${CONTROL_NS}"
    ok "Helm release felis removed"
  fi
  # Only the chart's copy of the relay password carries the label, and the next install makes it again.
  kube delete secrets -A -l app.kubernetes.io/name=felis --field-selector metadata.name=felis-smtp >/dev/null \
    || warn "the copy of the mail relay password was not deleted; check: sudo k3s kubectl get secrets -A --field-selector metadata.name=felis-smtp"
}

# longest_grace prints the longest time in seconds that one of the selected Pods may take to stop, or nothing when there is none.
longest_grace() {
  kube get pods "$@" -o 'jsonpath={range .items[*]}{.spec.terminationGracePeriodSeconds}{"\n"}{end}' | sort -n | tail -n 1
}

# end_frozen_servers ends the hibernating servers of a namespace at once, or only those on the node given: a frozen process ignores the stop signal, and its world was saved before the freeze.
end_frozen_servers() {
  local servers name stage node pods=()
  servers="$(kube -n "$1" get minecraftservers -o 'jsonpath={range .items[*]}{.metadata.name} {.status.hibernation.stage} {.status.hibernation.node}{"\n"}{end}' 2>/dev/null || true)"
  while read -r name stage node; do
    [ "$stage" = Frozen ] && [ "${2:-$node}" = "$node" ] || continue
    pods+=("${name}-0")
  done <<< "$servers"
  [ "${#pods[@]}" = 0 ] || kube -n "$1" delete pod "${pods[@]}" --grace-period=1 --wait=false --ignore-not-found >/dev/null 2>&1 || true
}

# stop_servers_in shuts down the game servers of a namespace and succeeds once none is left.
stop_servers_in() {
  local ns="$1" sets grace limit
  local pods=(-n "$ns" -l "$SERVER_SELECTOR")
  sets="$(kube -n "$ns" get statefulsets -l "$SERVER_SELECTOR" -o name)" || return 1
  # A node keeps to the grace period a stop began with, so the short one comes first.
  end_frozen_servers "$ns"
  [ -z "$sets" ] || kube -n "$ns" scale statefulset -l "$SERVER_SELECTOR" --replicas=0 >/dev/null || return 1
  grace="$(longest_grace "${pods[@]}")" || return 1
  [ -n "$grace" ] || return 0
  limit=$((grace + 60))
  log "stopping the game servers in ${ns}, which takes up to $(((limit + 59) / 60)) minutes"
  kube wait --for=delete pod "${pods[@]}" --timeout="${limit}s" >/dev/null 2>&1 || true
  grace="$(longest_grace "${pods[@]}")" && [ -z "$grace" ]
}

# unsaved_servers prints the game servers of a namespace that still run; a node that is offline cannot report the end of its Pods, so those are left out.
unsaved_servers() {
  local offline
  offline="$(kube get nodes -o 'jsonpath={range .items[*]}{.metadata.name} {.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}' \
    | awk -v self="$SELF" 'NF && $1 != self && $2 != "True" { print $1 }')" || return 1
  kube -n "$1" get pods -l "$SERVER_SELECTOR" -o 'jsonpath={range .items[*]}{.metadata.name} {.spec.nodeName}{"\n"}{end}' \
    | awk -v offline=" ${offline//$'\n'/ } " 'NF == 2 && !index(offline, " " $2 " ") { print $1 }'
}

# report_unstopped names the game servers of a namespace that did not stop, and ends the run where removing k3s would cost them their unsaved worlds.
report_unstopped() {
  local ns="$1" running
  if [ "$K3S_MODE" = remove ] && [ "$PURGE" = 0 ]; then
    running="$(unsaved_servers "$ns")" \
      || die "k3s did not say whether game servers in ${ns} still run, so k3s stays; run the same command again once it answers"
    [ -z "$running" ] \
      || die "game servers in ${ns} still run (${running//$'\n'/ }), and removing k3s would end them before their worlds are saved, so k3s stays. Check them with: sudo k3s kubectl -n ${ns} get pods -o wide, then run the same command again. To give up what one has not saved, end it with: sudo k3s kubectl -n ${ns} delete pod <name> --grace-period=0 --force"
  fi
  warn "some game servers in ${ns} did not stop; check: sudo k3s kubectl -n ${ns} get pods -o wide"
}

# stop_game_servers shuts the servers down once the operator is gone; a reinstalled operator starts the running ones again.
stop_game_servers() {
  ! owned "$BUILD_NS" || kube -n "$BUILD_NS" delete jobs --all --ignore-not-found >/dev/null 2>&1 || true
  local ns
  for ns in "${GAME_NAMESPACES[@]}"; do
    if stop_servers_in "$ns"; then
      ok "game servers in ${ns} stopped"
    else
      report_unstopped "$ns"
    fi
  done
}

# stop_local_servers saves and stops the game servers on a controller that leaves the cluster; those on other nodes keep running.
stop_local_servers() {
  local here=(-A -l "$SERVER_SELECTOR" --field-selector "spec.nodeName=${SELF}") grace limit ns
  # The cordon keeps the StatefulSets from starting these Pods here again.
  close_node
  for ns in "${GAME_NAMESPACES[@]}"; do end_frozen_servers "$ns" "$SELF"; done
  grace="$(longest_grace "${here[@]}")" \
    || die "k3s did not list the game servers on this host, so nothing was removed; rerun once it answers"
  [ -n "$grace" ] || return 0
  limit=$((grace + 60))
  log "stopping the game servers on this host, which takes up to $(((limit + 59) / 60)) minutes"
  kube delete pods "${here[@]}" --timeout="${limit}s" >/dev/null \
    || die "game servers on this host are still running, so nothing was removed; check: sudo k3s kubectl get pods -A --field-selector spec.nodeName=${SELF}, then rerun"
  ok "game servers on this host stopped"
}

# move_platform_pods lets the other controllers take over the platform before k3s stops here, which would leave it down until this host's node is deleted.
move_platform_pods() {
  log "moving the platform to the other controllers, which takes up to 8 minutes"
  # Only the Pods of Deployments carry this label, and those start again on another node.
  kube delete pods -A -l pod-template-hash --field-selector "spec.nodeName=${SELF}" --timeout=180s >/dev/null || true
  if kube wait -A --for=condition=Available deployment -l app.kubernetes.io/name=felis --timeout=300s >/dev/null; then
    ok "the platform runs on the other controllers"
  else
    warn "the platform is not ready on the other controllers yet; if the panel stays away, delete this host's node on one of them: sudo k3s kubectl delete node ${SELF}"
  fi
}

# purge_namespaces deletes the namespaces Felis created with every volume in them, and fails while a namespace is left.
purge_namespaces() {
  log "deleting Felis's namespaces and volumes, which takes up to 10 minutes"
  local s pv policy volumes
  volumes="$(felis_volumes "${FELIS_NAMESPACES[@]}")" || die "k3s did not list Felis's volumes; run this uninstall again once it answers"
  # Volumes kept by an earlier uninstall are reclaimed too, so local-path deletes their directories.
  while read -r pv policy _; do
    [ -n "$pv" ] && [ "$policy" != Delete ] || continue
    if ! kube patch pv "$pv" -p '{"spec":{"persistentVolumeReclaimPolicy":"Delete"}}' >/dev/null; then
      warn "k3s did not set the volume ${pv} to Delete, so Felis's namespaces stay"
      return 1
    fi
  done <<< "$volumes"
  # Without the operator nothing clears a MinecraftServer finalizer, and the namespace would stay Terminating.
  while IFS= read -r s; do
    [ -n "$s" ] || continue
    kube -n "$GAME_NS" patch minecraftserver "$s" --type=merge -p '{"metadata":{"finalizers":null}}' >/dev/null 2>&1 || true
  done < <(kube -n "$GAME_NS" get minecraftservers -o 'jsonpath={range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)
  if ! kube delete namespace "${FELIS_NAMESPACES[@]}" --ignore-not-found --wait=true --timeout=300s >/dev/null; then
    warn "a namespace is still terminating; check: sudo k3s kubectl get namespaces"
    return 1
  fi
  wait_volumes_deleted || VOLUMES_LEFT=1
}

# wait_volumes_deleted gives the storage time to delete the directories of Felis's volumes, which needs k3s on every node that holds one.
wait_volumes_deleted() {
  local left
  for _ in $(seq 1 60); do
    left="$(felis_volumes "${FELIS_NAMESPACES[@]}")" && [ -z "$left" ] && return 0
    sleep 5
  done
  warn "some volumes are not deleted yet, which happens while a node that holds them is offline; check: sudo k3s kubectl get pv"
  return 1
}

# purge_crd deletes the CRD only when no server is left in the cluster, and fails when it could not tell or delete it.
purge_crd() {
  local holders
  if ! holders="$(server_namespaces)"; then
    warn "k3s did not list the servers, so the ${FELIS_CRD} CRD stays"
    return 1
  fi
  if [ -n "$holders" ]; then
    warn "the ${FELIS_CRD} CRD stays, because these namespaces still hold servers: ${holders//$'\n'/ }"
    return 0
  fi
  kube delete crd "$FELIS_CRD" --ignore-not-found >/dev/null
}

# drop_registry_mirror takes the platform's registry out of registries.yaml, unless the file holds settings the installer does not write.
drop_registry_mirror() {
  local hub
  if grep -Evq '^([[:space:]]*|mirrors:|  "?(docker\.io|registry\.[a-z0-9-]+\.svc:5000)"?:|    endpoint:|      - "?https?://[^"[:space:]]+"?)$' "$K3S_REGISTRIES"; then
    warn "${K3S_REGISTRIES} also holds other settings and stays; remove its registry.${CONTROL_NS}.svc:5000 entry by hand"
    return 0
  fi
  hub="$(awk '/^  [^ ]/ { found = /docker[.]io/ } found && NF' "$K3S_REGISTRIES")"
  if [ -n "$hub" ]; then
    printf 'mirrors:\n%s\n' "$hub" | install -m 0600 /dev/stdin "${K3S_REGISTRIES}.new"
    mv -f "${K3S_REGISTRIES}.new" "$K3S_REGISTRIES"
  else
    rm -f "$K3S_REGISTRIES"
  fi
  systemctl restart k3s
}

# purge_from_cluster also finishes a purge that was interrupted after its namespaces were gone.
purge_from_cluster() {
  [ "${#FELIS_NAMESPACES[@]}" = 0 ] || purge_namespaces || PURGE_LEFT=1
  purge_crd || PURGE_LEFT=1
  if [ "$K3S_MODE" = keep ] && grep -qs "registry\.${CONTROL_NS}\.svc" "$K3S_REGISTRIES"; then
    drop_registry_mirror
  fi
  [ "$PURGE_LEFT" = 1 ] || [ "$VOLUMES_LEFT" = 1 ] || ok "Felis removed from the cluster"
}

# clear_cluster stops the game servers and takes Felis out of the cluster before k3s goes from this host; a controller that leaves the others takes only itself out.
clear_cluster() {
  if leaves_ha; then
    stop_local_servers
    move_platform_pods
    return 0
  fi
  ! needs_majority || close_node
  [ "$PURGE" = 1 ] || retain_volumes
  uninstall_release
  stop_game_servers
  ! cluster_purge || purge_from_cluster
}

# mark_ha_purge lets a rerun finish a purge that is cut while k3s is removed, after which nothing else shows that the Longhorn replicas are Felis's.
mark_ha_purge() {
  [ "$HA" = 1 ] && [ "$PURGE" = 1 ] || return 0
  mkdir -p "$DATA_DIR"
  : > "$HA_PURGE_MARK"
}

remove_k3s() {
  local stamp unit=k3s
  k3s_server || ! k3s_agent || unit=k3s-agent
  if [ "$PURGE" = 0 ] && [ -d "$K3S_STORAGE" ]; then
    # k3s-killall.sh stops every Pod and unmounts the volumes, so nothing writes while they move.
    "${K3S_BIN_DIR}/k3s-killall.sh" >/dev/null 2>&1 || systemctl stop "$unit" \
      || die "${unit} did not stop, so its volumes stay in ${K3S_STORAGE}; run the same command again once it has stopped"
    stamp="$(date -u +%Y%m%dT%H%M%SZ)"
    install -d -m 0700 "$RETAIN_DIR"
    mv "$K3S_STORAGE" "${RETAIN_DIR}/k3s-storage-${stamp}"
    ok "volumes moved to ${RETAIN_DIR}/k3s-storage-${stamp}"
  fi
  if ! k3s_server && ! k3s_agent; then
    warn "k3s is at ${K3S_BIN_DIR}/k3s but its uninstall script is missing; remove k3s by hand"
    return 0
  fi
  log "running ${unit}-uninstall.sh"
  if "${K3S_BIN_DIR}/${unit}-uninstall.sh" >/dev/null 2>&1; then
    ok "${unit} removed"
  else
    warn "${unit}-uninstall.sh reported an error; check ${K3S_BIN_DIR}/k3s, /var/lib/rancher and /etc/rancher"
  fi
}

# remove_longhorn_dir deletes this host's Longhorn replicas after a purge that also removed k3s.
remove_longhorn_dir() {
  [ "$PURGE" = 1 ] && [ "$K3S_MODE" != keep ] && [ -d "$LONGHORN_DIR" ] || return 0
  if [ "$HA" = 0 ]; then
    warn "${LONGHORN_DIR} stays, because nothing here shows that its Longhorn volumes were Felis's; delete it if no other program uses it"
    return 0
  fi
  rm -rf "$LONGHORN_DIR" || warn "some of ${LONGHORN_DIR} could not be deleted; delete it by hand"
}

# close_opening takes the opening that the --remove-* option $2 names out of the firewalld zone $1, if it is there.
close_opening() {
  firewall-cmd --permanent --zone="$1" "${2/--remove-/--query-}" >/dev/null 2>&1 || return 0
  firewall-cmd --permanent --zone="$1" "$2" >/dev/null
  FIREWALL_CHANGED=1
}

# node_rules prints the zone and text of each firewalld rule that admits another node to k3s.
node_rules() {
  local zone
  for zone in $(firewall-cmd --permanent --get-zones); do
    firewall-cmd --permanent --zone="$zone" --list-rich-rules 2>/dev/null \
      | awk -v zone="$zone" '/port="(6443|2379-2380|10250|8472)"/ { print zone, $0 }' || true
  done
}

# remove_firewalld_rules takes back what the installer and `felis node allow-peer` opened; the k3s ones stay with k3s.
remove_firewalld_rules() {
  firewalld_active || return 0
  local zone port rule
  while read -r zone port; do
    close_opening "$zone" --remove-port="$port"
  done < <(installer_ports)
  if [ "$K3S_MODE" != keep ]; then
    close_opening trusted --remove-source="$POD_CIDR"
    close_opening trusted --remove-source="$SERVICE_CIDR"
    while read -r zone rule; do
      close_opening "$zone" --remove-rich-rule="$rule"
    done < <(node_rules)
  fi
  if [ "$FIREWALL_CHANGED" = 1 ]; then
    firewall-cmd --reload >/dev/null
    ok "firewalld openings removed"
  fi
  PORTS_CLOSED=1
}

# remove_ufw_rules takes back what the installer and `felis node` commands added to ufw, and names each rule.
remove_ufw_rules() {
  local rule
  while read -r rule; do
    # shellcheck disable=SC2086 # ufw takes each word of a rule as an argument.
    if ufw delete $rule </dev/null >/dev/null; then
      ok "removed from ufw: ${rule}"
    else
      warn "ufw kept the rule: ${rule}; remove it with: sudo ufw delete ${rule}"
    fi
  done < <(ufw_rules)
}

# swap_present also finds a swap file whose unit an interrupted install never wrote.
swap_present() {
  [ -e "$SWAP_UNIT" ] || [ -e "$SWAP_FILE" ]
}

# remove_swap takes back the installer's swap file, or leaves it active while free memory cannot hold what is in it.
remove_swap() {
  swap_present || return 0
  local used free
  used="$(awk -v file="$SWAP_FILE" '$1 == file { print $4 }' /proc/swaps)"
  free="$(awk '/^MemAvailable:/ { print $2 }' /proc/meminfo)"
  if [ "${used:-0}" -ge "$free" ] || { [ -e "$SWAP_UNIT" ] && ! systemctl stop "${SWAP_UNIT##*/}" >/dev/null 2>&1; }; then
    warn "the swap file ${SWAP_FILE} is still in use and does not fit in free memory; it stays. Remove it after a restart: sudo systemctl disable --now ${SWAP_UNIT##*/} && sudo rm -r ${SWAP_UNIT} ${SWAP_FILE%/*}"
    return 0
  fi
  systemctl disable "${SWAP_UNIT##*/}" >/dev/null 2>&1 || true
  rm -f "$SWAP_UNIT" "$SWAP_FILE"
  rmdir "${SWAP_FILE%/*}" 2>/dev/null || true
  systemctl daemon-reload || true
  ok "swap file removed"
}

remove_host_files() {
  rm -f "$FELIS_CLI" "$PROFILE_SCRIPT" "$SWAPPINESS_FILE" \
    "${K3S_CONFIG_DIR}/config.yaml.d/10-felis-controller.yaml" \
    "${K3S_CONFIG_DIR}/config.yaml.d/10-felis-worker.yaml" \
    "${K3S_CONFIG_DIR}/felis-worker-token"
  # Without k3s these belong to an --ha or --join-controller run that never started it.
  [ "$K3S_MODE" != absent ] || [ -d "${K3S_ETCD_DIR%/db/etcd}" ] \
    || rm -f "$HA_CONFIG" "$NODE_NAME_FILE" "${K3S_CONFIG_DIR}/felis-server-token"
  # The next install records the open ports afresh.
  [ "$PORTS_CLOSED" = 0 ] || rm -f "$PORTS_OPENED" "$PORTS_OPEN_BEFORE"
  local name
  for name in felis k3s; do
    if [ "$(readlink "/usr/bin/${name}")" = "/usr/local/bin/${name}" ] && [ ! -e "/usr/bin/${name}" ]; then
      rm -f "/usr/bin/${name}"
    fi
  done
  if [ "$PURGE" = 1 ] && [ -e "$SWAP_FILE" ]; then
    find "$DATA_DIR" -mindepth 1 -maxdepth 1 ! -path "${SWAP_FILE%/*}" -exec rm -rf {} +
  elif [ "$PURGE" = 1 ]; then
    rm -rf "$DATA_DIR"
  fi
  ok "${FELIS_CLI} and the installer's host settings removed"
}

# print_worker_steps says what is left to do on the workers that lost their controller.
print_worker_steps() {
  strands_workers || return 0
  local options="--remove-k3s"
  [ "$PURGE" = 0 ] || options="--purge --remove-k3s"
  log "now run this uninstall with ${options} on each worker: ${WORKERS//$'\n'/ }"
}

main() {
  parse_args "$@"
  [ "$(id -u)" = 0 ] || die "please run as root (e.g. via sudo)"
  k3s_present || [ -e "$FELIS_CLI" ] || [ -e "$PROFILE_SCRIPT" ] || swap_present \
    || die "no Felis install here (${K3S_BIN_DIR}/k3s, ${FELIS_CLI} and ${PROFILE_SCRIPT} are all absent)"
  exec 9>"$LOCK_FILE"
  flock -n 9 || die "another run of the Felis installer or uninstaller is in progress on this host; wait for it to finish"
  [ -z "$INHERITED_KUBECONFIG" ] || [ "$INHERITED_KUBECONFIG" = "$KUBECONFIG" ] \
    || warn "ignoring KUBECONFIG=${INHERITED_KUBECONFIG}: this script works only on the k3s of this host"
  decide_k3s
  refuse_foreign_node
  refuse_shared_purge
  detect_longhorn_volumes
  refuse_stranded_replicas
  refuse_lost_majority
  leave_ha_cluster
  require_helm
  refuse_unkept_data
  require_retain_room
  print_plan
  confirm
  final_backup

  case "$K3S_MODE" in
    keep)
      [ "$PURGE" = 1 ] || retain_volumes
      uninstall_release
      stop_game_servers
      [ "$PURGE" = 0 ] || purge_from_cluster
      ;;
    remove)
      [ "$CLUSTER" = 0 ] || clear_cluster
      mark_ha_purge
      remove_k3s
      ;;
    absent) ;;
  esac
  remove_longhorn_dir
  remove_firewalld_rules
  remove_ufw_rules
  remove_swap
  remove_host_files

  if leaves_ha; then
    ok "this controller has left the high-availability cluster"
    [ ! -d "$RETAIN_DIR" ] || log "the volumes that were stored on this host are in ${RETAIN_DIR}"
    log "delete its node on another controller: sudo k3s kubectl delete node ${SELF}"
    log "then take back its openings on every remaining controller: sudo felis node revoke-controller <this host's address>"
  elif [ "$PURGE" = 1 ] && [ "$PURGE_LEFT" = 1 ] && [ "$K3S_MODE" = keep ]; then
    warn "k3s still holds what is named above; run this uninstall again with --purge --keep-k3s"
  elif [ "$PURGE" = 1 ] && [ "$VOLUMES_LEFT" = 1 ] && [ "$K3S_MODE" = keep ]; then
    warn "Felis is removed except for the volumes that are not deleted yet; k3s deletes those of an offline node once the node is back"
  elif [ "$PURGE" = 1 ]; then
    ok "Felis is gone from this host"
    if [ "$HA" = 1 ] && [ "$K3S_MODE" = remove ] && [ -n "$PEERS" ]; then
      log "remove k3s from the other controllers by running this uninstall with --purge on each: ${PEERS//$'\n'/ }"
    fi
  elif [ "$K3S_MODE" = keep ] && [ "${#FELIS_NAMESPACES[@]}" -gt 0 ]; then
    ok "Felis is removed; its volumes, Secrets, namespaces and servers stay in k3s"
    log "rerunning the installer brings the install back with them: https://docs.felismc.com/en/operations/uninstall#reinstall"
  elif [ "$K3S_MODE" = remove ] && ! k3s_present && [ -d "$RETAIN_DIR" ]; then
    ok "Felis and k3s are removed; the volume directories stay in ${RETAIN_DIR}"
    [ "$WORKER" = 1 ] || [ -n "$SERVERS" ] || log "a reinstall starts empty: accounts, servers and settings do not come back on their own"
  else
    ok "Felis is removed from this host"
  fi
  print_worker_steps
  if [ "$HA" = 0 ] && [ "$K3S_MODE" = remove ] && [ -n "$SERVERS" ]; then
    log "delete this host's node on another k3s server: sudo k3s kubectl delete node ${SELF}"
    [ "$PURGE_LEFT" = 0 ] || warn "the cluster still holds what is named above; run this uninstall with --purge --keep-k3s on another k3s server"
  fi
}

if [ "${FELIS_UNINSTALL_SOURCED:-0}" != 1 ]; then
  main "$@"
fi
