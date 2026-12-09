#!/usr/bin/env bash
# Default uninstall backs up and retains data; explicit purge deletes state while packages and swap remain.
set -Eeuo pipefail

case ":$PATH:" in
  *:/usr/local/bin:*) ;;
  *) export PATH="/usr/local/bin:$PATH" ;;
esac

STATE_DIR="${STATE_DIR:-/etc/felis}"
DATA_DIR="${DATA_DIR:-/var/lib/felis}"
RETAIN_DIR="${DATA_DIR}/retained"
HOST_BIN="${HOST_BIN:-/usr/local/bin/felis}"
HOST_BIN_LINK="${HOST_BIN_LINK:-/usr/bin/felis}"
OPT_DIR="${OPT_DIR:-/opt/felis}"
UNIT_DIR="${UNIT_DIR:-/etc/systemd/system}"
K3S_BIN_DIR="${K3S_BIN_DIR:-/usr/local/bin}"
K3S_STORAGE="${K3S_STORAGE:-/var/lib/rancher/k3s/storage}"
K3S_REGISTRIES="${K3S_REGISTRIES:-/etc/rancher/k3s/registries.yaml}"
export KUBECONFIG="${KUBECONFIG:-/etc/rancher/k3s/k3s.yaml}"
CLOUDFLARED_BIN="${CLOUDFLARED_BIN:-/usr/local/bin/cloudflared}"
VELOCITY_USER="felis-velocity"
NANO_USER="felis-nano"
DB_NAME="felis"
DB_USER="felis"
CONTROL_NS="felis"
# The database bootstrap runs in k3s, its cluster on a hostPath under DATA_DIR, and the
# marker bootstrap leaves once it moved a host PostgreSQL's felis database into it.
PG_DEPLOYMENT="felis-postgres"
PG_DATA_DIR="${DATA_DIR}/postgres"
PG_MOVED_MARKER="${DATA_DIR}/postgres-moved"
POD_CIDR="10.42.0.0/16"
SERVICE_CIDR="10.43.0.0/16"
FELIS_PANEL_NODEPORT="${FELIS_PANEL_NODEPORT:-30443}"
# Remove host firewall, node socket, and floating-address artifacts outside systemd unit files.
TMPFILES_DIR="${TMPFILES_DIR:-/etc/tmpfiles.d}"
NODE_CONTROL_RUN_DIR="${NODE_CONTROL_RUN_DIR:-/run/felis-node-control}"
NODE_CONTROL_SELINUX_MODULE="felis-node-control"
NODE_FIREWALL_CHAINS=(FELIS-HOST FELIS-FORWARD FELIS-NODEPORT FELIS-CONTROL)
KEEPALIVED_CONF="${KEEPALIVED_CONF:-/etc/keepalived/keepalived.conf}"
KEEPALIVED_MARKER="# Written by the Felis installer"
CONFIRM_TTY="${CONFIRM_TTY:-/dev/tty}"
FELIS_NAMESPACES=(felis minecraft felis-build)
FELIS_CRD="minecraftservers.felis.lolicon.best"
# Every unit the installer and `felis setup` write. Timers first, so none fires into a
# service that is already gone.
FELIS_UNITS=(
  felis-db-backup.timer felis-watchdog.timer felis-offsite.timer felis-build-tools.timer felis-update-check.timer
  felis-db-backup.service felis-watchdog.service felis-watchdog-failed.service felis-offsite.service felis-build-tools.service felis-update-check.service
  felis-velocity.service felis-nano.service cloudflared-felis.service
  felis-edge-fence.service felis-postgres-firewall.service felis-node-control.service
  felis-control-firewall.timer felis-control-firewall.service felis-node-firewall.service
)

PURGE=0
K3S_MODE=auto
BACKUP=1
ASSUME_YES=0
TUNNEL_CONFIG=""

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
k3s_present() { [ -x "${K3S_BIN_DIR}/k3s" ]; }

# foreign_namespaces prints the namespaces that are neither k3s's own nor Felis's, one per
# line. A cluster with none of them exists for Felis alone, and removing k3s takes nothing
# else with it.
foreign_namespaces() {
  kube get namespaces -o 'jsonpath={range .items[*]}{.metadata.name}{"\n"}{end}' \
    | awk '$0 != "" && $0 != "default" && $0 !~ /^kube-/ && $0 != "felis" && $0 != "minecraft" && $0 != "felis-build"'
}

# decide_k3s turns K3S_MODE=auto into keep or remove.
decide_k3s() {
  k3s_present || { K3S_MODE=absent; return 0; }
  [ "$K3S_MODE" = auto ] || return 0
  local others
  if ! others="$(foreign_namespaces)"; then
    die "k3s does not answer, so this cannot tell whether it runs anything besides Felis; start it (systemctl start k3s) or pass --keep-k3s or --remove-k3s"
  fi
  if [ -z "$others" ]; then
    K3S_MODE=remove
  else
    K3S_MODE=keep
    log "k3s also runs namespaces Felis did not create ($(printf '%s' "$others" | tr '\n' ' ')); leaving k3s installed"
  fi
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

# felis_bin_link reports whether HOST_BIN_LINK is the installer's link to HOST_BIN; anything else there stays.
felis_bin_link() { [ -L "$HOST_BIN_LINK" ] && [ "$(readlink "$HOST_BIN_LINK")" = "$HOST_BIN" ]; }

print_plan() {
  log "this will remove from $(uname -n):"
  log "  the felis-* systemd units, cloudflared-felis.service, the ${VELOCITY_USER} and ${NANO_USER} users,"
  log "  ${OPT_DIR}, ${HOST_BIN}, the felis_postgres and felis_edge nftables tables and the firewalld and ufw openings"
  if felis_bin_link; then
    log "  the ${HOST_BIN_LINK} link to ${HOST_BIN}"
  fi
  if [ -f "${UNIT_DIR}/felis-node-firewall.service" ]; then
    log "  the FELIS-* iptables chains of the multi-node host firewall"
  fi
  if felis_keepalived_config; then
    log "  keepalived's configuration for the controllers' floating address, and keepalived stops"
  fi
  case "$K3S_MODE" in
    remove) log "  k3s, with everything in it (${K3S_BIN_DIR}/k3s-uninstall.sh)" ;;
    keep) log "  Felis's namespaces (${FELIS_NAMESPACES[*]}) and the ${FELIS_CRD} CRD; k3s stays" ;;
    absent) ;;
  esac
  if [ "$PURGE" = 1 ]; then
    log "  PURGE: ${STATE_DIR} (secrets), ${DATA_DIR} (the ${DB_NAME} database's cluster, the database"
    log "  bundles and anything set aside before), the ${DB_NAME} database and role in a host PostgreSQL,"
    log "  every world and archive, the Felis images and Docker's build cache"
  else
    [ "$BACKUP" = 1 ] && log "  after a final database bundle into ${DATA_DIR}/db-backups"
    log "  kept: ${STATE_DIR}, ${DATA_DIR} (the ${DB_NAME} database in ${PG_DATA_DIR}); the volumes move to ${RETAIN_DIR}/"
  fi
}

final_backup() {
  [ "$PURGE" = 0 ] && [ "$BACKUP" = 1 ] || return 0
  [ -x "$HOST_BIN" ] && [ -r "${STATE_DIR}/felis.host.toml" ] || {
    warn "no ${HOST_BIN} or ${STATE_DIR}/felis.host.toml; skipping the final database bundle"
    return 0
  }
  log "taking a final database bundle"
  "$HOST_BIN" db backup -config "${STATE_DIR}/felis.host.toml" -label manual \
    || die "the final database bundle failed, so nothing was removed. Fix the database (sudo felis db check), or pass --no-backup to go on without one"
  ok "database bundle written to ${DATA_DIR}/db-backups"
}

# game_port reads the proxy's port from velocity.toml before /opt/felis goes.
game_port() {
  local toml="${OPT_DIR}/velocity/velocity.toml" port=""
  [ -r "$toml" ] && port="$(sed -n 's/^bind *= *"[^"]*:\([0-9][0-9]*\)".*/\1/p' "$toml" | sed -n 1p)"
  printf '%s\n' "${FELIS_GAME_PORT:-${port:-25565}}"
}

# tunnel_config reads the cloudflared config felis setup pointed its unit at (by default
# /etc/felis/cloudflared.yml) before the unit goes.
tunnel_config() {
  local unit="${UNIT_DIR}/cloudflared-felis.service" path=""
  [ -r "$unit" ] && path="$(sed -n 's/^ExecStart=.* --config \([^ ]*\) tunnel run$/\1/p' "$unit" | sed -n 1p)"
  printf '%s\n' "${path:-${STATE_DIR}/cloudflared.yml}"
}

# nano_port and nano_panel_port read felis-nano's ports from its unit before the unit goes.
nano_port() {
  local unit="${UNIT_DIR}/felis-nano.service"
  [ -r "$unit" ] || return 0
  sed -n 's/^ExecStart=.* -listen [^ ]*:\([0-9][0-9]*\).*$/\1/p' "$unit" | sed -n 1p
}

nano_panel_port() {
  local unit="${UNIT_DIR}/felis-nano.service"
  [ -r "$unit" ] || return 0
  sed -n 's/^ExecStart=.* -panel-port \([0-9][0-9]*\).*$/\1/p' "$unit" | sed -n 1p
}

remove_units() {
  local unit removed=0
  for unit in "${FELIS_UNITS[@]}"; do
    [ -f "${UNIT_DIR}/${unit}" ] || continue
    systemctl disable --now "$unit" >/dev/null 2>&1 || systemctl stop "$unit" >/dev/null 2>&1 || true
    rm -f "${UNIT_DIR}/${unit}"
    removed=$((removed + 1))
  done
  systemctl daemon-reload
  systemctl reset-failed >/dev/null 2>&1 || true
  ok "${removed} systemd unit(s) removed"
}

remove_nft_tables() {
  command -v nft >/dev/null 2>&1 || return 0
  local t
  for t in felis_postgres felis_edge; do
    if nft list table inet "$t" >/dev/null 2>&1; then
      nft delete table inet "$t"
      ok "nftables table inet ${t} removed"
    fi
  done
}

# Delete node firewall hooks after removing the unit that recreates them.
remove_node_firewall() {
  local bin hook table parent chain removed=0
  for bin in iptables ip6tables; do
    command -v "$bin" >/dev/null 2>&1 || continue
    "$bin" -w 10 -S FELIS-HOST >/dev/null 2>&1 || "$bin" -w 10 -t raw -S FELIS-NODEPORT >/dev/null 2>&1 || continue
    for hook in filter:INPUT:FELIS-HOST filter:FORWARD:FELIS-FORWARD raw:PREROUTING:FELIS-NODEPORT; do
      IFS=: read -r table parent chain <<<"$hook"
      while "$bin" -w 10 -t "$table" -D "$parent" -j "$chain" >/dev/null 2>&1; do :; done
    done
    # FELIS-HOST and FELIS-NODEPORT jump to FELIS-CONTROL: every chain is flushed before
    # any is deleted.
    for table in filter raw; do
      for chain in "${NODE_FIREWALL_CHAINS[@]}"; do
        "$bin" -w 10 -t "$table" -F "$chain" >/dev/null 2>&1 || true
      done
      for chain in "${NODE_FIREWALL_CHAINS[@]}"; do
        "$bin" -w 10 -t "$table" -X "$chain" >/dev/null 2>&1 || true
      done
    done
    removed=1
  done
  [ "$removed" = 0 ] || ok "the node firewall's iptables chains removed"
}

# Remove the node-control socket, tmpfiles rule, and SELinux policy/file-context entries.
remove_node_control_leftovers() {
  rm -f "${TMPFILES_DIR}/felis-node-control.conf"
  rm -rf "$NODE_CONTROL_RUN_DIR"
  command -v semodule >/dev/null 2>&1 || return 0
  # awk reads the whole list: a grep -q that stops early would fail the pipe under pipefail.
  semodule -l 2>/dev/null | awk -v m="$NODE_CONTROL_SELINUX_MODULE" '$1 == m { found = 1 } END { exit !found }' || return 0
  if command -v semanage >/dev/null 2>&1; then
    semanage fcontext -d '/var/run/felis-node-control(/.*)?' >/dev/null 2>&1 || true
  fi
  semodule -r "$NODE_CONTROL_SELINUX_MODULE" >/dev/null 2>&1 \
    || warn "could not remove the ${NODE_CONTROL_SELINUX_MODULE} SELinux module; remove it with: semodule -r ${NODE_CONTROL_SELINUX_MODULE}"
  ok "the node service's SELinux policy removed"
}

# felis_keepalived_config succeeds when keepalived's configuration is the one the installer
# wrote for a controller with high availability, recognised by its first line.
felis_keepalived_config() {
  [ -f "$KEEPALIVED_CONF" ] || return 1
  case "$(head -n 1 "$KEEPALIVED_CONF")" in
    "$KEEPALIVED_MARKER"*) return 0 ;;
    *) return 1 ;;
  esac
}

# Stop and remove only Felis-owned keepalived configuration, preserving external configuration and packages.
remove_keepalived_config() {
  felis_keepalived_config || return 0
  systemctl disable --now keepalived >/dev/null 2>&1 || systemctl stop keepalived >/dev/null 2>&1 || true
  rm -f "$KEEPALIVED_CONF"
  ok "keepalived stopped and its Felis configuration removed"
}

# remove_firewalld_rules takes back what configure_k3s_firewall, configure_velocity_firewall
# and the nano setup opened. The k3s ones stay when k3s does.
remove_firewalld_rules() { # game-port nano-port nano-panel-port
  command -v firewall-cmd >/dev/null 2>&1 || return 0
  systemctl is-active --quiet firewalld || return 0
  local game="$1" nano="$2" nano_panel="${3:-}" port rule changed=0
  local ports=("${game}/tcp" "${FELIS_PANEL_NODEPORT}/tcp")
  [ -n "$nano" ] && ports+=("${nano}/tcp")
  [ -n "$nano_panel" ] && ports+=("${nano_panel}/tcp")
  [ "$K3S_MODE" = remove ] && ports+=("6443/tcp" "8472/udp" "30000-32767/tcp" "30000-32767/udp")
  for port in "${ports[@]}"; do
    if firewall-cmd --permanent --query-port="$port" >/dev/null 2>&1; then
      firewall-cmd --permanent --remove-port="$port" >/dev/null
      changed=1
    fi
  done
  if [ -n "$nano" ]; then
    while IFS= read -r rule; do
      case "$rule" in
        *"port=\"${nano}\""*) firewall-cmd --permanent --remove-rich-rule="$rule" >/dev/null; changed=1 ;;
      esac
    done < <(firewall-cmd --permanent --list-rich-rules 2>/dev/null)
  fi
  if [ "$K3S_MODE" = remove ]; then
    local cidr
    for cidr in "$POD_CIDR" "$SERVICE_CIDR"; do
      if firewall-cmd --permanent --zone=trusted --query-source="$cidr" >/dev/null 2>&1; then
        firewall-cmd --permanent --zone=trusted --remove-source="$cidr" >/dev/null
        changed=1
      fi
    done
    while IFS= read -r rule; do
      case "$rule" in
        *'port="6443"'*|*'port="8472"'*)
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

# Delete numbered ufw rules from highest to lowest, including IPv6 twins, because deletion renumbers later rules.
remove_ufw_rules() {
  command -v ufw >/dev/null 2>&1 || return 0
  local status nums n keep_k3s=1
  status="$(LC_ALL=C ufw status numbered 2>/dev/null)" || return 0
  [ "$(printf '%s\n' "$status" | sed -n 1p)" = "Status: active" ] || return 0
  [ "$K3S_MODE" = keep ] || keep_k3s=""
  nums="$(printf '%s\n' "$status" | awk -v keep_k3s="$keep_k3s" '
    match($0, /# felis-[a-z0-9-]+ *$/) {
      tag = substr($0, RSTART + 2)
      sub(/ +$/, "", tag)
      if (keep_k3s != "" && tag ~ /^felis-k3s-/) next
      if (match($0, /^\[ *[0-9]+\]/)) {
        n = substr($0, RSTART + 1, RLENGTH - 2)
        gsub(/ /, "", n)
        print n
      }
    }' | sort -rn)"
  [ -n "$nums" ] || return 0
  for n in $nums; do
    ufw --force delete "$n" >/dev/null
  done
  ok "ufw rules removed"
}

# retain_volumes_in_cluster keeps every volume Felis's claims are bound to when the
# namespaces go: local-path deletes a Delete-policy volume's directory with its claim.
retain_volumes_in_cluster() {
  local pv
  while IFS= read -r pv; do
    [ -n "$pv" ] || continue
    kube patch pv "$pv" -p '{"spec":{"persistentVolumeReclaimPolicy":"Retain"}}' >/dev/null
  done < <(kube get pv -o 'jsonpath={range .items[*]}{.metadata.name} {.spec.claimRef.namespace}{"\n"}{end}' \
    | awk '$2 == "felis" || $2 == "minecraft" || $2 == "felis-build" { print $1 }')
  ok "Felis's volumes set to Retain; their directories stay under ${K3S_STORAGE}"
}

remove_from_cluster() {
  [ "$PURGE" = 1 ] || retain_volumes_in_cluster
  if command -v helm >/dev/null 2>&1 && helm status felis -n "$CONTROL_NS" >/dev/null 2>&1; then
    log "uninstalling Felis Helm release"
    helm uninstall felis -n "$CONTROL_NS" >/dev/null 2>&1 || true
  fi
  log "deleting Felis's namespaces and CRD"
  # The operator is part of what goes, so nothing would clear a MinecraftServer finalizer
  # and the minecraft namespace would stay Terminating. Drop them first.
  local s
  while IFS= read -r s; do
    [ -n "$s" ] || continue
    kube -n minecraft patch minecraftserver "$s" --type=merge -p '{"metadata":{"finalizers":null}}' >/dev/null 2>&1 || true
  done < <(kube -n minecraft get minecraftservers -o 'jsonpath={range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)
  kube delete namespace "${FELIS_NAMESPACES[@]}" --ignore-not-found --wait=true --timeout=300s >/dev/null \
    || warn "a namespace is still terminating; check: k3s kubectl get namespaces"
  kube delete crd "$FELIS_CRD" --ignore-not-found >/dev/null || true
  kube delete clusterrole,clusterrolebinding \
    "felis-api-nodes-${CONTROL_NS}" \
    "felis-operator-nodes-${CONTROL_NS}" \
    "felis-watchdog-nodes-${CONTROL_NS}" \
    "felis-control-plane-${CONTROL_NS}" \
    --ignore-not-found >/dev/null 2>&1 || true
  if [ "$PURGE" = 1 ]; then
    local pv
    while IFS= read -r pv; do
      [ -n "$pv" ] && kube delete pv "$pv" --ignore-not-found >/dev/null
    done < <(kube get pv -o 'jsonpath={range .items[*]}{.metadata.name} {.spec.claimRef.namespace}{"\n"}{end}' \
      | awk '$2 == "felis" || $2 == "minecraft" || $2 == "felis-build" { print $1 }')
  fi
  if [ -f "$K3S_REGISTRIES" ] && grep -q 'registry\.felis\.svc' "$K3S_REGISTRIES"; then
    rm -f "$K3S_REGISTRIES"
    systemctl restart k3s
  fi
  ok "Felis removed from the cluster; k3s stays"
}

# stop_database_pod shuts felis-postgres down cleanly: k3s-killall.sh SIGKILLs every
# container, and the cluster it leaves in PG_DATA_DIR is what a reinstall starts from.
stop_database_pod() {
  kube -n "$CONTROL_NS" scale deployment "$PG_DEPLOYMENT" --replicas=0 >/dev/null 2>&1 || return 0
  kube -n "$CONTROL_NS" wait --for=delete pod -l app.kubernetes.io/name=felis,app.kubernetes.io/component=postgres \
    --timeout=120s >/dev/null 2>&1 \
    || warn "${PG_DEPLOYMENT} did not stop within 2 minutes; its cluster recovers from its WAL on the next start"
}

# Remove k3s environment drop-ins separately because k3s-uninstall leaves their directory behind.
remove_k3s_service_dropin() {
  [ -f "${UNIT_DIR}/k3s.service.d/50-felis.conf" ] || return 0
  rm -f "${UNIT_DIR}/k3s.service.d/50-felis.conf"
  rmdir "${UNIT_DIR}/k3s.service.d" 2>/dev/null || true
  ok "k3s service environment removed"
}

remove_k3s() {
  local stamp
  [ "$PURGE" = 1 ] || stop_database_pod
  if [ "$PURGE" = 0 ] && [ -d "$K3S_STORAGE" ]; then
    # k3s-killall.sh stops every pod and unmounts their volumes, so nothing is writing a
    # world while it moves.
    "${K3S_BIN_DIR}/k3s-killall.sh" >/dev/null 2>&1 || systemctl stop k3s
    stamp="$(date -u +%Y%m%dT%H%M%SZ)"
    install -d -m 0700 "$RETAIN_DIR"
    mv "$K3S_STORAGE" "${RETAIN_DIR}/k3s-storage-${stamp}"
    ok "volumes moved to ${RETAIN_DIR}/k3s-storage-${stamp}"
  fi
  if [ -x "${K3S_BIN_DIR}/k3s-uninstall.sh" ]; then
    log "running k3s-uninstall.sh"
    "${K3S_BIN_DIR}/k3s-uninstall.sh" >/dev/null 2>&1 || warn "k3s-uninstall.sh reported an error; check /var/lib/rancher and /etc/rancher"
    remove_k3s_service_dropin
    ok "k3s removed"
  elif [ -x "${K3S_BIN_DIR}/k3s-agent-uninstall.sh" ]; then
    log "running k3s-agent-uninstall.sh"
    "${K3S_BIN_DIR}/k3s-agent-uninstall.sh" >/dev/null 2>&1 || warn "k3s-agent-uninstall.sh reported an error; check /var/lib/rancher and /etc/rancher"
    remove_k3s_service_dropin
    ok "k3s-agent removed"
  else
    warn "k3s is at ${K3S_BIN_DIR}/k3s but ${K3S_BIN_DIR}/k3s-uninstall.sh is missing; remove k3s by hand"
  fi
}

# remove_cloudflared_binary deletes the binary the installer put in /usr/local/bin, unless
# a unit other than Felis's still runs it.
remove_cloudflared_binary() {
  [ -x "$CLOUDFLARED_BIN" ] || return 0
  local others
  others="$(grep -ls "$CLOUDFLARED_BIN" "${UNIT_DIR}"/*.service /lib/systemd/system/*.service /usr/lib/systemd/system/*.service 2>/dev/null || true)"
  if [ -n "$others" ]; then
    log "leaving ${CLOUDFLARED_BIN}: $(printf '%s' "$others" | tr '\n' ' ')uses it"
    return 0
  fi
  rm -f "$CLOUDFLARED_BIN"
  ok "${CLOUDFLARED_BIN} removed"
}

remove_host_files() {
  local user
  for user in "$VELOCITY_USER" "$NANO_USER"; do
    if id "$user" >/dev/null 2>&1; then
      userdel "$user" >/dev/null 2>&1 || warn "could not remove the ${user} user"
    fi
  done
  rm -rf "$OPT_DIR"
  rm -f "$HOST_BIN" "${HOST_BIN}.new" "${HOST_BIN}.prev"
  if felis_bin_link; then rm -f "$HOST_BIN_LINK"; fi
  rm -f /etc/profile.d/felis.sh /etc/rancher/k3s/config.yaml.d/10-felis-worker.yaml /etc/rancher/k3s/config.yaml.d/10-felis-controller.yaml /etc/rancher/k3s/felis-worker-token
  # The release assets an install that stopped part way left for its rerun: downloads, not
  # data, so keep-data mode drops them too.
  rm -rf "${DATA_DIR}/artifacts"
  remove_cloudflared_binary
  if [ "$PURGE" = 0 ]; then
    # What describes the removed install goes; what a reinstall reuses stays. Without
    # bootstrap.done the next run takes the first-install path.
    rm -f "${STATE_DIR}/bootstrap.done" "${STATE_DIR}/system-server-images" \
      "${STATE_DIR}/velocity.fingerprint" "${STATE_DIR}/previous-felis-image"
  fi
  ok "${OPT_DIR} and ${HOST_BIN} removed"
}

as_postgres() { (cd / && runuser -u postgres -- "$@"); }

# remove_hba_block drops the block bootstrap heads pg_hba.conf with (the rules of an
# install on the host server, or the lockout the move into k3s left), and nothing else.
remove_hba_block() { # file
  local tmp
  tmp="$(mktemp)"
  awk '
    $0 == "# BEGIN FELIS MANAGED HBA" { skip = 1; next }
    $0 == "# END FELIS MANAGED HBA" { skip = 0; blank = 1; next }
    blank && $0 == "" { blank = 0; next }
    { blank = 0 }
    !skip { print }
  ' "$1" > "$tmp"
  cat "$tmp" > "$1"
  rm -f "$tmp"
}

# Check database/role dependencies before any destructive uninstall steps.
check_database_purge() {
  [ "$PURGE" = 1 ] || return 0
  systemctl is-active --quiet postgresql 2>/dev/null || return 0
  local sql held err
  read -r -d '' sql <<SQL || true
WITH r AS (SELECT oid FROM pg_roles WHERE rolname = '${DB_USER}'),
     f AS (SELECT oid FROM pg_database WHERE datname = '${DB_NAME}')
SELECT DISTINCT CASE
    WHEN s.classid = 'pg_database'::regclass THEN 'database ' || (SELECT datname FROM pg_database WHERE oid = s.objid)
    WHEN s.classid = 'pg_tablespace'::regclass THEN 'tablespace ' || (SELECT spcname FROM pg_tablespace WHERE oid = s.objid)
    ELSE 'objects in database ' || (SELECT datname FROM pg_database WHERE oid = s.dbid)
  END || CASE s.deptype WHEN 'o' THEN ' (owned)' ELSE ' (privileges)' END
FROM pg_shdepend s
WHERE s.refclassid = 'pg_authid'::regclass AND s.refobjid = (SELECT oid FROM r)
  AND s.dbid IS DISTINCT FROM (SELECT oid FROM f)
  AND NOT (s.classid = 'pg_database'::regclass AND s.objid IS NOT DISTINCT FROM (SELECT oid FROM f))
ORDER BY 1;
SQL
  err="$(mktemp)"
  if ! held="$(as_postgres psql -v ON_ERROR_STOP=1 -tAq 2>"$err" <<<"$sql")"; then
    held="$(cat "$err")"
    rm -f "$err"
    die "could not ask PostgreSQL what the ${DB_USER} role still holds, so nothing was removed: ${held}"
  fi
  rm -f "$err"
  [ -n "$held" ] || return 0
  die "the ${DB_USER} role still holds $(printf '%s' "$held" | paste -sd ';' - | sed 's/;/; /g'), so DROP ROLE would fail halfway through the purge; nothing was removed. Hand them to postgres first (sudo -u postgres psql -c 'ALTER DATABASE <name> OWNER TO postgres', or REASSIGN OWNED BY ${DB_USER} TO postgres; DROP OWNED BY ${DB_USER}; inside that database), or rerun without --purge"
}

# Purge retained host PostgreSQL data as well as cluster data; report late failures with manual recovery guidance.
purge_database() {
  [ "$PURGE" = 1 ] || return 0
  local hba started=0
  if ! systemctl is-active --quiet postgresql 2>/dev/null; then
    [ -e "$PG_MOVED_MARKER" ] && systemctl cat postgresql >/dev/null 2>&1 || return 0
    if ! systemctl start postgresql >/dev/null 2>&1; then
      warn "could not start the host PostgreSQL, so its copy of the ${DB_NAME} database from before the move into k3s stays in it; drop it once it runs: sudo -u postgres dropdb ${DB_NAME}; sudo -u postgres dropuser ${DB_USER}"
      return 0
    fi
    started=1
  fi
  hba="$(as_postgres psql -tAc 'SHOW hba_file;' 2>/dev/null || true)"
  if ! as_postgres psql -v ON_ERROR_STOP=1 -q <<SQL
SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '${DB_NAME}' AND pid <> pg_backend_pid();
DROP DATABASE IF EXISTS ${DB_NAME};
DROP ROLE IF EXISTS ${DB_USER};
ALTER SYSTEM RESET listen_addresses;
SQL
  then
    [ "$started" = 0 ] || systemctl stop postgresql >/dev/null 2>&1 || true
    warn "could not drop the ${DB_NAME} database and role from the host PostgreSQL; drop them by hand: sudo -u postgres dropdb ${DB_NAME}; sudo -u postgres dropuser ${DB_USER}"
    return 0
  fi
  if [ -n "$hba" ] && [ -f "$hba" ]; then
    remove_hba_block "$hba"
    rm -f "${hba}.pre-pg-move"
  fi
  if [ "$started" = 1 ]; then
    systemctl stop postgresql
    ok "the host PostgreSQL's copy of '${DB_NAME}' from before the move into k3s dropped; the server stays stopped"
  else
    systemctl restart postgresql
    ok "database and role '${DB_NAME}' dropped; PostgreSQL listens on its default address again"
  fi
}

purge_images() {
  [ "$PURGE" = 1 ] || return 0
  command -v docker >/dev/null 2>&1 || return 0
  # The installer stops Docker after its builds; start it just long enough to clean up.
  local was_active=1 refs
  systemctl is-active --quiet docker || { was_active=0; systemctl start docker >/dev/null 2>&1 || return 0; }
  refs="$(docker image ls --format '{{.Repository}}:{{.Tag}}' | grep -E '^(registry\.felis\.svc:5000/felis/|felis/)' || true)"
  # Build cache is pruned only where Felis built images; a host whose Docker serves others keeps theirs.
  if [ -n "$refs" ]; then
    # shellcheck disable=SC2086 # one ref per word
    docker image rm -f $refs >/dev/null 2>&1 || true
    docker builder prune -af >/dev/null 2>&1 || true
    ok "Felis images and Docker's build cache removed"
  fi
  [ "$was_active" = 1 ] || systemctl stop docker docker.socket >/dev/null 2>&1 || true
}

purge_state() {
  [ "$PURGE" = 1 ] || return 0
  # Remove tunnel credentials but retain account-wide cert.pem; delete the Cloudflare tunnel separately in the account.
  local cred=""
  [ -r "$TUNNEL_CONFIG" ] \
    && cred="$(sed -n 's/^credentials-file: *"\{0,1\}\([^"]*\)"\{0,1\} *$/\1/p' "$TUNNEL_CONFIG" | sed -n 1p)"
  if [ -n "$cred" ]; then rm -f "$cred"; fi
  rm -f "$TUNNEL_CONFIG"
  # The file-context rule bootstrap gave the database's cluster directory.
  if command -v semanage >/dev/null 2>&1; then
    semanage fcontext -d "${PG_DATA_DIR}(/.*)?" >/dev/null 2>&1 || true
  fi
  rm -rf "$STATE_DIR" "$DATA_DIR"
  ok "${STATE_DIR} and ${DATA_DIR} removed"
}

main() {
  parse_args "$@"
  [ "$(id -u)" = 0 ] || die "run as root: sudo bash $0"
  [ -e "$STATE_DIR" ] || [ -e "$HOST_BIN" ] || [ -e "$OPT_DIR" ] \
    || die "no Felis install here (${STATE_DIR}, ${HOST_BIN} and ${OPT_DIR} are all absent)"
  decide_k3s
  check_database_purge
  print_plan
  confirm
  final_backup

  local game nano nano_panel
  game="$(game_port)"
  nano="$(nano_port)"
  nano_panel="$(nano_panel_port)"
  TUNNEL_CONFIG="$(tunnel_config)"
  remove_units
  case "$K3S_MODE" in
    remove) remove_k3s ;;
    keep) remove_from_cluster ;;
    # k3s was removed some other way; what it left of the installer's goes too.
    absent) remove_k3s_service_dropin ;;
  esac
  remove_nft_tables
  remove_node_firewall
  remove_node_control_leftovers
  remove_keepalived_config
  remove_firewalld_rules "$game" "$nano" "$nano_panel"
  remove_ufw_rules
  remove_host_files
  purge_database
  purge_images
  purge_state

  if [ "$PURGE" = 1 ]; then
    ok "Felis is gone from this host"
  else
    ok "Felis is removed; the data stays in ${STATE_DIR} and ${DATA_DIR}, the ${DB_NAME} database in ${PG_DATA_DIR}"
    log "reinstalling reuses it: see https://docs.felismc.com/en/operations/uninstall#reinstall"
  fi
}

if [ "${FELIS_UNINSTALL_SOURCED:-0}" != 1 ]; then
  main "$@"
fi
