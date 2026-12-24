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
NODE_NAME_FILE="${K3S_CONFIG_DIR}/config.yaml.d/05-node-name.yaml"
LONGHORN_DIR="${LONGHORN_DIR:-/var/lib/longhorn}"
export KUBECONFIG="${KUBECONFIG:-/etc/rancher/k3s/k3s.yaml}"
CONTROL_NS="${FELIS_NAMESPACE:-felis}"
GAME_NS="minecraft"
BUILD_NS="felis-build"
FELIS_NAMESPACES=("$CONTROL_NS" "$GAME_NS" "$BUILD_NS")
FELIS_CRD="minecraftservers.felis.lolicon.best"
SERVER_SELECTOR="felis.lolicon.best/managed-by=felis-operator"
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
CLUSTER=0
HA=0
PEERS=""
SELF=""

log()  { printf '\033[1;36m[felis]\033[0m %s\n' "$*"; }
ok()   { printf '\033[1;32m[ ok ]\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m[warn]\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[1;31m[fail]\033[0m %s\n' "$*" >&2; exit 1; }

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

# foreign_workloads prints what the cluster holds besides k3s and Felis, which includes Longhorn under high availability.
foreign_workloads() {
  local namespaces objects releases
  namespaces="$(kube get namespaces -o 'jsonpath={range .items[*]}{.metadata.name}{"\n"}{end}')" || return 1
  objects="$(kube -n default get deployments,statefulsets,daemonsets,cronjobs,jobs,pods,persistentvolumeclaims,services,configmaps,secrets -o name)" || return 1
  releases="$(kube get secrets -A -l owner=helm -o 'jsonpath={range .items[*]}{.metadata.labels.name}{"\n"}{end}')" || return 1
  awk -v c="$CONTROL_NS" -v g="$GAME_NS" -v b="$BUILD_NS" -v ha="$HA" \
    '$0 != "" && $0 != "default" && $0 !~ /^kube-/ && $0 != c && $0 != g && $0 != b && !(ha && $0 == "longhorn-system") { print "namespace/" $0 }' <<< "$namespaces"
  awk '$0 != "" && $0 != "service/kubernetes" && $0 != "configmap/kube-root-ca.crt" { print "default/" $0 }' <<< "$objects"
  awk -v ha="$HA" '$0 != "" && $0 != "felis" && !(ha && $0 == "longhorn") && !seen[$0]++ { print "helm-release/" $0 }' <<< "$releases"
}

node_name() {
  local name
  name="$(awk -F'"' '/^node-name:/ { print $2; exit }' "$NODE_NAME_FILE" 2>/dev/null || true)"
  printf '%s\n' "${name:-$(hostname | tr '[:upper:]' '[:lower:]')}"
}

controller_peers() {
  kube get nodes -l felis.node-restriction.kubernetes.io/role=controller \
    -o 'jsonpath={range .items[*]}{.metadata.name} {.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}' \
    | awk -v self="$SELF" '$1 != self && $2 == "True" { print $1 }'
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

# k3s_fatal prints the last fatal error k3s logged in the past five minutes.
k3s_fatal() {
  { journalctl -u k3s --since -5min --no-pager -o cat 2>/dev/null || true; } | awk '/level=fatal/ { line = $0 } END { print line }'
}

# decide_k3s keeps k3s by default so the kept data stays usable; a purge also removes a k3s that ran only Felis.
decide_k3s() {
  if ! k3s_present; then
    K3S_MODE=absent
    return 0
  fi
  if k3s_agent && ! k3s_server; then
    [ "$K3S_MODE" = remove ] || die "this is a worker node: it cannot reach the cluster, so pass --remove-k3s"
    return 0
  fi
  [ ! -d "$K3S_ETCD_DIR" ] || HA=1
  if ! k3s_answers; then
    local fatal
    fatal="$(k3s_fatal)"
    [ "$K3S_MODE" = remove ] || die "k3s does not answer${fatal:+ (k3s: ${fatal})}; see: journalctl -u k3s -n 50. Repair it, or pass --remove-k3s to remove it with everything in it"
    return 0
  fi
  CLUSTER=1
  [ "$HA" = 0 ] || PEERS="$(controller_peers)" || die "k3s did not list the other controllers; nothing was changed, rerun once it answers"
  if [ -n "$(kube -n "$CONTROL_NS" get secret -l owner=helm,name=felis -o name 2>/dev/null)" ]; then
    RELEASE=1
  fi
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

# leave_ha_cluster makes removing k3s without --purge take only this controller out, so Felis and its Longhorn volumes stay on the others.
leave_ha_cluster() {
  [ "$HA" = 1 ] && [ "$K3S_MODE" = remove ] && [ "$PURGE" = 0 ] || return 0
  if [ "$CLUSTER" = 1 ] && [ -z "$PEERS" ]; then
    die "no other controller of this high-availability cluster is online, and removing k3s here would leave the database and worlds as bare Longhorn replicas in ${LONGHORN_DIR}; uninstall without --remove-k3s to keep them in the cluster, or copy them off and pass --purge"
  fi
  RELEASE=0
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

print_plan() {
  log "this will remove from $(uname -n):"
  log "  ${FELIS_CLI} and its link in /usr/bin, ${PROFILE_SCRIPT}, the installer's k3s node settings (${K3S_CONFIG_DIR}/config.yaml.d/10-felis-*.yaml)"
  log "  and the firewalld openings for the panel (${PANEL_NODEPORT}/tcp) and the game port (${GAME_PORT}/tcp)"
  ! swap_present || log "  the swap file the installer created (${SWAP_FILE})"
  case "$K3S_MODE" in
    keep)
      [ "$RELEASE" = 1 ] && log "  the Helm release felis: every Felis Pod stops, and game servers shut down and save their worlds"
      if [ "$PURGE" = 1 ]; then
        log "  PURGE: the namespaces ${FELIS_NAMESPACES[*]} with every volume in them (database, database bundles,"
        log "  registry, uploads, worlds and world archives), the ${FELIS_CRD} CRD and the installer's mirror in ${K3S_REGISTRIES}; k3s stays"
      else
        [ "$BACKUP" = 1 ] && [ "$RELEASE" = 1 ] && log "  after a final database bundle onto the felis-backups volume"
        log "  kept in k3s: the namespaces ${FELIS_NAMESPACES[*]}, their volumes and Secrets, the servers and the CRD;"
        log "  rerunning the installer brings the install back with them"
      fi
      ;;
    remove)
      if [ "$HA" = 1 ]; then
        log "  k3s on this host (${K3S_BIN_DIR}/k3s-uninstall.sh); the other controllers keep running theirs"
      else
        log "  k3s, with everything in it (${K3S_BIN_DIR}/k3s-uninstall.sh or k3s-agent-uninstall.sh)"
        [ -z "$OTHERS" ] || log "  including what Felis did not create: ${OTHERS//$'\n'/ }"
      fi
      if [ "$HA" = 1 ] && [ "$PURGE" = 1 ]; then
        log "  PURGE: Felis's namespaces with every volume in them across the whole cluster, including the Longhorn"
        log "  replicas on the other controllers, then ${DATA_DIR} and ${LONGHORN_DIR} on this host"
      elif [ "$HA" = 1 ]; then
        log "  this controller leaves the high-availability cluster; Felis and its Longhorn volumes stay on: ${PEERS//$'\n'/ }"
        [ "$CLUSTER" = 1 ] || log "  k3s here does not answer, so the rest of the cluster is not checked; the Longhorn replicas in ${LONGHORN_DIR} stay"
      elif [ "$PURGE" = 1 ]; then
        log "  PURGE: every volume and ${DATA_DIR}"
      else
        [ "$BACKUP" = 1 ] && [ "$RELEASE" = 1 ] && log "  after a final database bundle onto the felis-backups volume"
        log "  kept: the volume directories move to ${RETAIN_DIR}/ for copying files out by hand"
      fi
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
  if ! kube -n "$CONTROL_NS" get cronjob felis-db-backup >/dev/null 2>&1; then
    warn "this install has no felis-db-backup job; skipping the final database bundle"
    return 0
  fi
  local job state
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

# retain_volumes keeps each Felis volume's directory even if its claim is deleted later.
retain_volumes() {
  local pv
  while IFS= read -r pv; do
    [ -n "$pv" ] || continue
    kube patch pv "$pv" -p '{"spec":{"persistentVolumeReclaimPolicy":"Retain"}}' >/dev/null
  done < <(felis_volumes)
  ok "Felis's volumes set to Retain"
}

felis_volumes() {
  kube get pv -o 'jsonpath={range .items[*]}{.metadata.name} {.spec.claimRef.namespace}{"\n"}{end}' \
    | awk -v c="$CONTROL_NS" -v g="$GAME_NS" -v b="$BUILD_NS" '$2 == c || $2 == g || $2 == b { print $1 }'
}

uninstall_release() {
  [ "$RELEASE" = 1 ] || return 0
  log "uninstalling the Helm release felis"
  helm uninstall felis -n "$CONTROL_NS" --wait --timeout 5m >/dev/null \
    || die "helm uninstall felis failed; run it again or check: helm status felis -n ${CONTROL_NS}"
  ok "Helm release felis removed"
}

# stop_game_servers shuts the servers down once the operator is gone; a reinstalled operator starts the running ones again.
stop_game_servers() {
  kube get namespace "$GAME_NS" >/dev/null 2>&1 || return 0
  kube -n "$GAME_NS" scale statefulset --all --replicas=0 >/dev/null 2>&1 || true
  kube -n "$BUILD_NS" delete jobs --all --ignore-not-found >/dev/null 2>&1 || true
  if kube -n "$GAME_NS" wait --for=delete pod -l "$SERVER_SELECTOR" --timeout=300s >/dev/null 2>&1; then
    ok "game servers stopped"
  else
    warn "some game servers did not stop within 5 minutes; check: k3s kubectl -n ${GAME_NS} get pods"
  fi
}

purge_from_cluster() {
  log "deleting Felis's namespaces, volumes and CRD"
  local s pv
  # Volumes kept by an earlier uninstall are reclaimed too, so local-path deletes their directories.
  while IFS= read -r pv; do
    [ -n "$pv" ] || continue
    kube patch pv "$pv" -p '{"spec":{"persistentVolumeReclaimPolicy":"Delete"}}' >/dev/null || true
  done < <(felis_volumes)
  # Without the operator nothing clears a MinecraftServer finalizer, and the namespace would stay Terminating.
  while IFS= read -r s; do
    [ -n "$s" ] || continue
    kube -n "$GAME_NS" patch minecraftserver "$s" --type=merge -p '{"metadata":{"finalizers":null}}' >/dev/null 2>&1 || true
  done < <(kube -n "$GAME_NS" get minecraftservers -o 'jsonpath={range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)
  kube delete namespace "${FELIS_NAMESPACES[@]}" --ignore-not-found --wait=true --timeout=300s >/dev/null \
    || warn "a namespace is still terminating; check: k3s kubectl get namespaces"
  kube delete crd "$FELIS_CRD" --ignore-not-found >/dev/null || true
  if [ -f "$K3S_REGISTRIES" ] && grep -q "registry\.${CONTROL_NS}\.svc" "$K3S_REGISTRIES"; then
    # The installer's own file is exactly its four-line mirror; anything else belongs to the administrator.
    if [ "$(wc -l < "$K3S_REGISTRIES")" = 4 ]; then
      rm -f "$K3S_REGISTRIES"
      systemctl restart k3s
    else
      warn "${K3S_REGISTRIES} also holds other mirrors and stays; remove its registry.${CONTROL_NS}.svc:5000 entry by hand"
    fi
  fi
  ok "Felis removed from the cluster; k3s stays"
}

remove_k3s() {
  local stamp
  if [ "$PURGE" = 0 ] && [ -d "$K3S_STORAGE" ]; then
    # k3s-killall.sh stops every Pod and unmounts the volumes, so nothing writes while they move.
    "${K3S_BIN_DIR}/k3s-killall.sh" >/dev/null 2>&1 || systemctl stop k3s
    stamp="$(date -u +%Y%m%dT%H%M%SZ)"
    install -d -m 0700 "$RETAIN_DIR"
    mv "$K3S_STORAGE" "${RETAIN_DIR}/k3s-storage-${stamp}"
    ok "volumes moved to ${RETAIN_DIR}/k3s-storage-${stamp}"
  fi
  if k3s_server; then
    log "running k3s-uninstall.sh"
    "${K3S_BIN_DIR}/k3s-uninstall.sh" >/dev/null 2>&1 || warn "k3s-uninstall.sh reported an error; check /var/lib/rancher and /etc/rancher"
    ok "k3s removed"
  elif k3s_agent; then
    log "running k3s-agent-uninstall.sh"
    "${K3S_BIN_DIR}/k3s-agent-uninstall.sh" >/dev/null 2>&1 || warn "k3s-agent-uninstall.sh reported an error; check /var/lib/rancher and /etc/rancher"
    ok "k3s-agent removed"
  else
    warn "k3s is at ${K3S_BIN_DIR}/k3s but its uninstall script is missing; remove k3s by hand"
  fi
}

# remove_firewalld_rules takes back what the installer and `felis node allow-peer` opened; the k3s ones stay with k3s.
remove_firewalld_rules() {
  command -v firewall-cmd >/dev/null 2>&1 || return 0
  systemctl is-active --quiet firewalld || return 0
  local port cidr rule changed=0
  for port in "${PANEL_NODEPORT}/tcp" "${GAME_PORT}/tcp"; do
    if firewall-cmd --permanent --query-port="$port" >/dev/null 2>&1; then
      firewall-cmd --permanent --remove-port="$port" >/dev/null
      changed=1
    fi
  done
  if [ "$K3S_MODE" = remove ]; then
    for cidr in "$POD_CIDR" "$SERVICE_CIDR"; do
      if firewall-cmd --permanent --zone=trusted --query-source="$cidr" >/dev/null 2>&1; then
        firewall-cmd --permanent --zone=trusted --remove-source="$cidr" >/dev/null
        changed=1
      fi
    done
    while IFS= read -r rule; do
      case "$rule" in
        *'port="6443"'*|*'port="2379-2380"'*|*'port="10250"'*|*'port="8472"'*)
          firewall-cmd --permanent --remove-rich-rule="$rule" >/dev/null
          changed=1
          ;;
      esac
    done < <(firewall-cmd --permanent --list-rich-rules 2>/dev/null)
  fi
  if [ "$changed" = 1 ]; then
    firewall-cmd --reload >/dev/null
    ok "firewalld openings removed"
  fi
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

main() {
  parse_args "$@"
  [ "$(id -u)" = 0 ] || die "run as root: sudo bash $0"
  k3s_present || [ -e "$FELIS_CLI" ] || [ -e "$PROFILE_SCRIPT" ] || swap_present \
    || die "no Felis install here (${K3S_BIN_DIR}/k3s, ${FELIS_CLI} and ${PROFILE_SCRIPT} are all absent)"
  SELF="$(node_name)"
  decide_k3s
  leave_ha_cluster
  require_helm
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
      if [ "$RELEASE" = 1 ]; then
        uninstall_release
        stop_game_servers
      fi
      # Removing k3s here leaves the Longhorn volumes on the other controllers, so a purge deletes them through the cluster first.
      if [ "$HA" = 1 ] && [ "$PURGE" = 1 ] && [ "$CLUSTER" = 1 ]; then
        purge_from_cluster
      fi
      remove_k3s
      if [ "$HA" = 1 ] && [ "$PURGE" = 1 ]; then
        rm -rf "$LONGHORN_DIR"
      fi
      ;;
    absent) ;;
  esac
  remove_firewalld_rules
  remove_swap
  remove_host_files

  if [ "$HA" = 1 ] && [ "$K3S_MODE" = remove ] && [ "$PURGE" = 0 ]; then
    ok "this controller has left the high-availability cluster"
    log "delete its node on another controller: sudo k3s kubectl delete node ${SELF}"
    log "then take back its openings on every remaining controller: sudo felis node revoke-controller <this host's address>"
  elif [ "$PURGE" = 1 ]; then
    ok "Felis is gone from this host"
    if [ "$HA" = 1 ] && [ "$K3S_MODE" = remove ] && [ -n "$PEERS" ]; then
      log "remove k3s from the other controllers by running this uninstall with --purge on each: ${PEERS//$'\n'/ }"
    fi
  elif [ "$K3S_MODE" = keep ]; then
    ok "Felis is removed; its volumes, Secrets, namespaces and servers stay in k3s"
    log "rerunning the installer brings the install back with them: https://docs.felismc.com/en/operations/uninstall#reinstall"
  elif [ "$K3S_MODE" = remove ] && [ -d "$RETAIN_DIR" ]; then
    ok "Felis and k3s are removed; the volume directories stay in ${RETAIN_DIR}"
  else
    ok "Felis is removed from this host"
  fi
}

if [ "${FELIS_UNINSTALL_SOURCED:-0}" != 1 ]; then
  main "$@"
fi
