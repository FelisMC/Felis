#!/usr/bin/env bash
# Pure installer for Felis (installs software only; zero cluster/domain/token configuration); --help prints usage.
set -euo pipefail

usage() {
  cat <<'EOF'
Controller:
  curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash
  curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --dev [--accept-eula]
--version vX.Y.Z installs that release (default: the latest one); --dev installs the current build of main.
--public-ip <IPv4|none> names the public address panel links use when no domain is set (default: read from the cloud provider's metadata when the host only has a private address).
--no-swap leaves the host's swap as it is (default: create a swap file when the host has none, so idle servers can hibernate).

Worker (installs k3s-agent binary + felis CLI only; bind later with `sudo felis node join`):
  curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --worker
  ... | sudo bash -s -- --worker --version vX.Y.Z --cli-sha256 <sha256>
--cli-sha256 checks the felis CLI against the checksum `sudo felis node token` prints on the controller; it needs that controller's --version.
Rerunning the worker command on a joined worker updates its k3s; it stays joined.
Rerunning the controller command after a worker joins turns on multi-node mode.

Controller high availability (fresh installs; three or more controllers):
  first controller:   ... | sudo bash -s -- --ha
  another controller: ... | sudo bash -s -- --join-controller --server https://<controller-ip>:6443 --token-file <file> [--peer <controller-ip>]...
  The token file holds /var/lib/rancher/k3s/server/token from a controller; --peer names each other controller when firewalld runs,
  and on a worker (with --worker) each controller.
EOF
}

case ":$PATH:" in
  *:/usr/local/bin:*) ;;
  *) export PATH="/usr/local/bin:$PATH" ;;
esac

# installed_namespace prints the control namespace the felis command of an earlier install uses.
installed_namespace() {
  sed -n 's/^NS="${FELIS_NAMESPACE:-\([a-z0-9-]*\)}"$/\1/p' /usr/local/bin/felis 2>/dev/null || true
}

MODE="controller"
CHANNEL="${FELIS_CHANNEL:-}"
NAMESPACE="${FELIS_NAMESPACE:-$(installed_namespace)}"
NAMESPACE="${NAMESPACE:-felis}"
CHART_OCI="${FELIS_CHART_OCI:-oci://ghcr.io/felismc/charts/felis}"
DEFAULT_HELM_VERSION="v4.3.3"
HELM_VERSION="${HELM_VERSION:-$DEFAULT_HELM_VERSION}"
HELM_SHA256_AMD64="6cdf79e68da335e67f615c89c9ff090ff4733dbfef5ee8fd5f93ffbdd7460656"
HELM_SHA256_ARM64="4df87b2eb63600185b960efb3eb16524e4cc50a0165555943639fae4ca462637"
K3S_VERSION="${INSTALL_K3S_VERSION:-v1.37.4+k3s1}"
DEFAULT_K3S_INSTALL_SHA256="ed01f89fd977bf20ac1516bbebf8370bf3ddbaa55dac8aba610956a4c78cc00b"
K3S_INSTALL_SHA256="${FELIS_K3S_INSTALL_SHA256:-$DEFAULT_K3S_INSTALL_SHA256}"
FELIS_REPO="${FELIS_REPO:-FelisMC/Felis}"
CLI_SHA256="${FELIS_CLI_SHA256:-}"
ACCEPT_EULA="${FELIS_ACCEPT_EULA:-false}"
PUBLIC_IP="${FELIS_PUBLIC_IP:-}"
NO_SWAP="${FELIS_NO_SWAP:-false}"
NO_SWAP_MARK=/var/lib/felis/no-swap
SWAP_DIR=/var/lib/felis/swap
SWAP_FILE="${SWAP_DIR}/swapfile"
SWAP_UNIT=var-lib-felis-swap-swapfile.swap
SWAPPINESS_FILE=/etc/sysctl.d/99-zz-felis-swappiness.conf
LOCK_FILE=/run/felis-install.lock
PORTS_OPEN_BEFORE=/var/lib/felis/ports-open-before
# HA_MODE is "init" for the first controller of a highly available cluster and "join" for each further one.
HA_MODE=""
JOIN_SERVER=""
JOIN_TOKEN_FILE=""
HA_PEERS=()
K3S_ETCD_DIR=/var/lib/rancher/k3s/server/db/etcd
HA_CONFIG=/etc/rancher/k3s/config.yaml.d/20-felis-ha.yaml
LONGHORN_VERSION="1.13.1"
LONGHORN_CHART_SHA256="8f1fce6959cb6fd900213d56a2b9ae39764302bfc26f08df6e81d12c7f834f4d"
LONGHORN_DIR=/var/lib/longhorn
# Every controller of a highly available cluster stores 85 GiB of volumes sized in the chart's values.yaml and 3 GiB for the login space and the lobby.
HA_VOLUMES_GIB=88

is_valid_semver_tag() {
  [[ "$1" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$ ]]
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --dev) CHANNEL="dev"; shift ;;
    --version)
      val="${2:?--version requires a tag like v0.1.0}"
      if ! is_valid_semver_tag "$val"; then
        printf '[felis] invalid --version %q (expected vX.Y.Z or vX.Y.Z-prerelease)\n' "$val" >&2
        exit 2
      fi
      CHANNEL="$val"
      shift 2
      ;;
    --worker) MODE="worker"; shift ;;
    --accept-eula) ACCEPT_EULA="true"; shift ;;
    --public-ip) PUBLIC_IP="${2:?--public-ip requires an IPv4 address or none}"; shift 2 ;;
    --no-swap) NO_SWAP="true"; shift ;;
    --cli-sha256) CLI_SHA256="${2:?--cli-sha256 requires the felis CLI checksum the controller printed}"; shift 2 ;;
    --ha) HA_MODE="init"; shift ;;
    --join-controller) HA_MODE="join"; shift ;;
    --server) JOIN_SERVER="${2:?--server requires https://<controller-ip>:6443}"; shift 2 ;;
    --token-file) JOIN_TOKEN_FILE="${2:?--token-file requires the file holding the server token of a controller}"; shift 2 ;;
    --peer) HA_PEERS+=("${2:?--peer requires a controller address}"); shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) printf '[felis] unknown option: %s\n' "$1" >&2; exit 2 ;;
  esac
done

log() { printf '[felis] %s\n' "$*"; }
die() { printf '[felis] ERROR: %s\n' "$*" >&2; exit 1; }
download() {
  curl -fsSL --retry 5 --retry-connrefused "$@"
}

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "$WORK_DIR"' EXIT

if [ -n "$CHANNEL" ] && [ "$CHANNEL" != "dev" ] && ! is_valid_semver_tag "$CHANNEL"; then
  die "invalid FELIS_CHANNEL ${CHANNEL}; expected empty, 'dev', or semver tag vX.Y.Z"
fi
case "$ACCEPT_EULA" in
  true|false) ;;
  *) die "invalid FELIS_ACCEPT_EULA ${ACCEPT_EULA}; expected true or false" ;;
esac
case "$NO_SWAP" in
  true|false) ;;
  *) die "invalid FELIS_NO_SWAP ${NO_SWAP}; expected true or false" ;;
esac

is_ipv4() {
  local octet='(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])'
  [[ "$1" =~ ^${octet}(\.${octet}){3}$ ]]
}

# is_private_ipv4 succeeds for the private and carrier-grade NAT ranges.
is_private_ipv4() {
  [[ "$1" =~ ^(10|192\.168|172\.(1[6-9]|2[0-9]|3[01])|100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7]))\. ]]
}

if [ -n "$PUBLIC_IP" ]; then
  [ "$PUBLIC_IP" = "none" ] || is_ipv4 "$PUBLIC_IP" || die "--public-ip ${PUBLIC_IP} is neither an IPv4 address nor none"
  [ "$MODE" = "controller" ] || die "--public-ip goes with a controller; leave out --worker"
fi
[[ "$FELIS_REPO" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || die "invalid FELIS_REPO ${FELIS_REPO}; expected owner/name"
if [ -n "$CLI_SHA256" ]; then
  CLI_SHA256="${CLI_SHA256,,}"
  [[ "$CLI_SHA256" =~ ^[0-9a-f]{64}$ ]] || die "--cli-sha256 must be 64 hexadecimal characters"
  [ "$MODE" = "worker" ] && [[ "$CHANNEL" == v* ]] || die "--cli-sha256 goes with --worker and the controller's --version"
fi
[ -z "$HA_MODE" ] || [ "$MODE" = "controller" ] || die "--ha and --join-controller install a controller; leave out --worker"
if [ "$HA_MODE" = "join" ]; then
  [[ "$JOIN_SERVER" =~ ^https://[^/[:space:]]+:6443$ ]] || die "--join-controller needs --server https://<controller-ip>:6443"
  [ -f "$JOIN_TOKEN_FILE" ] && [ -r "$JOIN_TOKEN_FILE" ] || die "--join-controller needs --token-file with the server token from /var/lib/rancher/k3s/server/token on a controller"
  [[ "$(head -n1 "$JOIN_TOKEN_FILE")" =~ ^K10[0-9a-f]{64}::server:[^[:space:]]+$ ]] \
    || die "${JOIN_TOKEN_FILE} holds no server token; copy /var/lib/rancher/k3s/server/token from a controller (a 'felis node token' joins workers only)"
elif [ -n "$JOIN_SERVER$JOIN_TOKEN_FILE" ]; then
  die "--server and --token-file go with --join-controller"
fi
for peer in "${HA_PEERS[@]+"${HA_PEERS[@]}"}"; do
  [ "$HA_MODE" = "join" ] || [ "$MODE" = "worker" ] || die "--peer goes with --join-controller or --worker"
  [[ "$peer" =~ ^[0-9A-Fa-f.:]+(/[0-9]{1,3})?$ ]] || die "--peer ${peer} is not an IP address or CIDR"
done

[ "$(id -u)" -eq 0 ] || die "please run as root (e.g. via sudo)"
[ "$(uname -s)" = "Linux" ] || die "Linux host required"

exec 9>"$LOCK_FILE"
flock -n 9 || die "another run of the Felis installer or uninstaller is in progress on this host; wait for it to finish"

arch="$(uname -m)"
case "$arch" in
  x86_64|amd64)  arch="amd64" ;;
  aarch64|arm64) arch="arm64" ;;
  *) die "unsupported architecture: $arch" ;;
esac

sha256_file() {
  sha256sum "$1" | cut -d' ' -f1
}

verify_sha256() {
  local file="$1" expected="$2" label="$3" actual
  expected="${expected,,}"
  [[ "$expected" =~ ^[0-9a-f]{64}$ ]] || die "invalid expected SHA256 for ${label}: ${expected}"
  actual="$(sha256_file "$file")"
  if [ "$actual" != "$expected" ]; then
    die "SHA256 mismatch for ${label}: expected ${expected}, got ${actual}"
  fi
}

# release_sum prints the checksum SHA256SUMS (on stdin) lists for one asset.
release_sum() {
  awk -v a="$1" '$2 == a {print $1; exit}'
}

resolve_latest_release_tag() {
  local url tag
  url="$(download -I -o /dev/null -w '%{url_effective}' "https://github.com/${FELIS_REPO}/releases/latest")" || return 1
  tag="${url##*/}"
  is_valid_semver_tag "$tag" || return 1
  printf '%s\n' "$tag"
}

if [ -z "$CHANNEL" ]; then
  CHANNEL="$(resolve_latest_release_tag)" || die "no stable Felis release found for ${FELIS_REPO}; pass --version vX.Y.Z or --dev"
  log "the stable channel is ${CHANNEL}"
fi

# Controllers of a highly available cluster reach each other on the k3s API, etcd, the kubelet and Flannel VXLAN.
CONTROLLER_PEER_PORTS=(6443/tcp 2379-2380/tcp 10250/tcp 8472/udp)

# firewall_add applies permanent firewalld --add-* options that are not in place yet.
firewall_add() {
  firewall-cmd --permanent "${@/--add-/--query-}" >/dev/null 2>&1 || firewall-cmd --permanent "$@" >/dev/null
}

# allow_from opens each port/protocol pair after the first argument to that address or CIDR.
allow_from() {
  local addr="$1" family=ipv4 spec
  shift
  [[ "$addr" != *:* ]] || family=ipv6
  for spec in "$@"; do
    firewall_add --add-rich-rule="rule family=\"${family}\" source address=\"${addr}\" port port=\"${spec%/*}\" protocol=\"${spec#*/}\" accept"
  done
}

firewalld_active() {
  command -v firewall-cmd >/dev/null 2>&1 && systemctl is-active --quiet firewalld 2>/dev/null
}

# host_firewall names the firewall that filters connections to this host.
host_firewall() {
  if firewalld_active; then
    printf 'firewalld\n'
  elif command -v ufw >/dev/null 2>&1 && [[ "$(LC_ALL=C ufw status 2>/dev/null || true)" == "Status: active"* ]]; then
    printf 'ufw\n'
  elif { iptables -S INPUT 2>/dev/null || true; } | grep -E '^(-P INPUT DROP|-A INPUT -j (DROP|REJECT))' >/dev/null; then
    printf 'filtered\n'
  else
    printf 'none\n'
  fi
}

# panel_access names how the panel is served: tunnel, proxy or direct, which is also the state of a fresh host.
panel_access() {
  local type config
  type="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get service felis-api -o jsonpath='{.spec.type}' --request-timeout=10s 2>/dev/null || true)"
  config="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get secret felis-config -o jsonpath='{.data.felis\.toml}' --request-timeout=10s 2>/dev/null | base64 -d 2>/dev/null || true)"
  if [ "$type" = "ClusterIP" ]; then
    printf 'tunnel\n'
  elif grep -E '^[[:space:]]*client_ip_header *= *"[^"]+"' <<< "$config" >/dev/null; then
    printf 'proxy\n'
  else
    printf 'direct\n'
  fi
}

# explain_firewall prints what a firewall the installer does not manage must admit; blocked Pod ranges keep felis-api from becoming Ready.
explain_firewall() {
  local rule rules=("allow from 10.42.0.0/16" "allow from 10.43.0.0/16")
  if [ "$MODE" = "controller" ]; then
    rules=("allow 25565/tcp" "${rules[@]}")
    [ "$(panel_access)" != "direct" ] || rules=("allow 30443/tcp" "${rules[@]}")
  fi
  case "$(host_firewall)" in
    ufw)
      log "WARNING: ufw is active and the installer does not change it; run these commands so players, the panel and Felis itself can connect:"
      for rule in "${rules[@]}"; do
        log "  sudo ufw ${rule}"
      done
      ;;
    filtered)
      log "WARNING: iptables on this host rejects connections it has no rule for, and the installer does not change it; make it:"
      for rule in "${rules[@]}"; do
        log "  ${rule}"
      done
      ;;
  esac
  if [ "$MODE" = "worker" ]; then
    log "open 8472/udp on this worker to your controllers only and keep it closed to the internet."
    return 0
  fi
  log "For multi-node only: open 6443/tcp and 8472/udp to your workers only and keep both closed to the internet."
  [ -z "$HA_MODE" ] || log "WARNING: open 6443/tcp, 2379-2380/tcp, 10250/tcp and 8472/udp between the controllers only."
}

# report_public_ports names what a cloud security group or router in front of this host must admit.
report_public_ports() {
  local port
  port="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get service felis-api -o jsonpath='{.spec.ports[0].nodePort}' 2>/dev/null || true)"
  port="${port:-30443}"
  case "$(panel_access)" in
    tunnel) log "open to the internet: 25565/tcp (game); the panel is served through Cloudflare Tunnel and needs no open port." ;;
    proxy) log "open to the internet: 25565/tcp (game), and 80/tcp and 443/tcp on the reverse proxy; let only the proxy reach ${port}/tcp." ;;
    *) log "open to the internet, in the cloud provider's security group and any firewall in front of this host: 25565/tcp (game) and ${port}/tcp (panel)." ;;
  esac
  log "servers with extra ports also need the ports the panel shows (30000-32767)."
}

# remember_open_ports records which of Felis's ports are open before the first install, so an uninstall leaves those open.
remember_open_ports() {
  local port
  [ ! -e "$PORTS_OPEN_BEFORE" ] && [ ! -e /usr/local/bin/felis ] || return 0
  mkdir -p "${PORTS_OPEN_BEFORE%/*}"
  : > "$PORTS_OPEN_BEFORE"
  for port in 30443/tcp 25565/tcp; do
    ! firewall-cmd --permanent --query-port="$port" >/dev/null 2>&1 || printf '%s\n' "$port" >> "$PORTS_OPEN_BEFORE"
  done
}

configure_firewalld_for_k3s() {
  local peer
  if ! firewalld_active; then
    explain_firewall
    return 0
  fi
  log "configuring firewalld for k3s overlay..."
  if [ "$MODE" = "controller" ]; then
    remember_open_ports
    [ "$(panel_access)" != "direct" ] || firewall_add --add-port=30443/tcp
    firewall_add --add-port=25565/tcp
  fi
  firewall_add --zone=trusted --add-source=10.42.0.0/16
  firewall_add --zone=trusted --add-source=10.43.0.0/16
  for peer in "${HA_PEERS[@]+"${HA_PEERS[@]}"}"; do
    if [ "$MODE" = "controller" ]; then
      allow_from "$peer" "${CONTROLLER_PEER_PORTS[@]}"
    else
      allow_from "$peer" 8472/udp
    fi
  done
  firewall-cmd --reload >/dev/null
  if [ "$MODE" = "controller" ]; then
    log "k3s API (6443/tcp) and VXLAN (8472/udp) remain closed publicly; run 'sudo felis node allow-peer <worker-ip>' before joining a remote worker."
  else
    log "VXLAN (8472/udp) remains closed publicly; 'felis node join' opens it to the controller."
  fi
}

# disk_swap_kb adds up the active swap, leaving out compressed memory.
disk_swap_kb() {
  awk 'NR > 1 && $1 !~ /^\/dev\/zram/ { sum += $3 } END { print sum + 0 }' /proc/swaps
}

# disk_figures prints the size and the free space in MiB, then the mount point, of the filesystem that holds $1 or will hold it once it exists.
disk_figures() {
  local dir="$1"
  while [ ! -d "$dir" ]; do
    dir="${dir%/*}"
    dir="${dir:-/}"
  done
  df -P -m "$dir" | awk 'NR == 2 { print $2, $4, $6 }'
}

# swap_file_mib prints the size of the swap file: as large as the memory, at most half of the free disk, leaving a fifth of the disk and 10 GiB free, or what Longhorn needs on its disk; 0 when 2 GiB do not fit.
swap_file_mib() {
  local want size avail mount reserve room longhorn_mount=""
  want=$(( $(awk '/^MemTotal:/ { print $2 }' /proc/meminfo) / 1024 ))
  read -r size avail mount < <(disk_figures "$SWAP_DIR")
  if [ -n "$HA_MODE" ] || [ -f "$HA_CONFIG" ]; then
    read -r _ _ longhorn_mount < <(disk_figures "$LONGHORN_DIR")
  fi
  reserve=$(( size / 5 ))
  [ "$reserve" -ge 10240 ] || reserve=10240
  [ "$mount" != "$longhorn_mount" ] || reserve=$(( size / 4 + HA_VOLUMES_GIB * 1024 ))
  room=$(( avail - reserve ))
  [ "$room" -le "$(( avail / 2 ))" ] || room=$(( avail / 2 ))
  [ "$want" -ge 2048 ] || want=2048
  [ "$want" -le "$room" ] || want="$room"
  [ "$want" -ge 2048 ] || want=0
  printf '%s\n' "$want"
}

# make_swap_file creates a swap file of $1 MiB and has systemd use it now and at every boot.
make_swap_file() {
  local mib="$1"
  if [ "$(stat -f -c %T "$SWAP_DIR")" = "btrfs" ]; then
    btrfs filesystem mkswapfile --size "${mib}m" "$SWAP_FILE" >/dev/null 2>&1 || return 1
  else
    install -m 0600 /dev/null "$SWAP_FILE" || return 1
    fallocate -l "${mib}M" "$SWAP_FILE" 2>/dev/null \
      || dd if=/dev/zero of="$SWAP_FILE" bs=1M count="$mib" status=none 2>/dev/null || return 1
    mkswap "$SWAP_FILE" >/dev/null 2>&1 || return 1
  fi
  printf '[Unit]\nDescription=Felis swap file\n\n[Swap]\nWhat=%s\n\n[Install]\nWantedBy=swap.target\n' "$SWAP_FILE" \
    > "/etc/systemd/system/${SWAP_UNIT}"
  systemctl daemon-reload && systemctl enable --now "$SWAP_UNIT" >/dev/null 2>&1
}

drop_swap_file() {
  systemctl disable --now "$SWAP_UNIT" >/dev/null 2>&1 || true
  swapoff "$SWAP_FILE" >/dev/null 2>&1 || true
  rm -f "/etc/systemd/system/${SWAP_UNIT}" "$SWAP_FILE"
  systemctl daemon-reload || true
}

# prepare_swap_dir makes the swap file's directory, on btrfs as its own subvolume because a snapshot of its parent fails otherwise.
prepare_swap_dir() {
  local parent="${SWAP_DIR%/*}"
  [ ! -d "$SWAP_DIR" ] || return 0
  mkdir -p "$parent" || return 1
  if [ "$(stat -f -c %T "$parent")" = "btrfs" ]; then
    btrfs subvolume create "$SWAP_DIR" >/dev/null 2>&1 || return 1
  fi
  install -d -m 0700 "$SWAP_DIR"
}

# ensure_swap_space creates a swap file on a host that has no swap on disk; a host that cannot hold one installs without it.
ensure_swap_space() {
  local have memory mib
  if [ -f "/etc/systemd/system/${SWAP_UNIT}" ]; then
    systemctl enable --now "$SWAP_UNIT" >/dev/null 2>&1 || log "WARNING: could not start ${SWAP_UNIT}; idle servers stop instead of hibernating. See: systemctl status ${SWAP_UNIT}"
    return 0
  fi
  have=$(( $(disk_swap_kb) / 1024 ))
  if [ "$have" -gt 0 ]; then
    memory=$(( $(awk '/^MemTotal:/ { print $2 }' /proc/meminfo) / 1024 ))
    [ "$have" -ge "$memory" ] \
      || log "WARNING: swap is ${have} MiB, less than the ${memory} MiB of memory; an idle server that does not fit in it stops instead of hibernating."
    return 0
  fi
  if systemd-detect-virt --container --quiet; then
    log "WARNING: this host is a container and cannot add swap; idle servers stop instead of hibernating."
    return 0
  fi
  if ! prepare_swap_dir; then
    log "WARNING: could not create ${SWAP_DIR} for a swap file; idle servers stop instead of hibernating."
    return 0
  fi
  mib="$(swap_file_mib)"
  if [ "$mib" = 0 ]; then
    log "WARNING: the disk has no room for a swap file; idle servers stop instead of hibernating."
    return 0
  fi
  log "creating a ${mib} MiB swap file so idle servers can hibernate (skip with --no-swap)..."
  if ! make_swap_file "$mib"; then
    drop_swap_file
    log "WARNING: this host could not use ${SWAP_FILE} as swap; idle servers stop instead of hibernating."
  fi
}

# ensure_swappiness raises a vm.swappiness of 0, under which the kernel moves no server memory to swap.
ensure_swappiness() {
  [ "$(disk_swap_kb)" -gt 0 ] && [ "$(sysctl -n vm.swappiness 2>/dev/null || true)" = 0 ] || return 0
  printf 'vm.swappiness = 60\n' > "$SWAPPINESS_FILE"
  sysctl -q -p "$SWAPPINESS_FILE" || true
  log "vm.swappiness was 0, which keeps swap unused; set it to 60 in ${SWAPPINESS_FILE}."
}

# ensure_swap leaves the host's swap alone once --no-swap was given, on later reruns too.
ensure_swap() {
  if [ "$NO_SWAP" = "true" ]; then
    mkdir -p "${NO_SWAP_MARK%/*}"
    : > "$NO_SWAP_MARK"
  fi
  if [ -e "$NO_SWAP_MARK" ]; then
    log "leaving the host's swap as it is; delete ${NO_SWAP_MARK} and rerun to have a swap file created."
    return 0
  fi
  ensure_swap_space
  ensure_swappiness
}

install_shell_profile() {
  cat > /etc/profile.d/felis.sh <<'EOF'
case ":$PATH:" in
  *:/usr/local/bin:*) ;;
  *) export PATH="/usr/local/bin:$PATH" ;;
esac
if [ -r /etc/rancher/k3s/k3s.yaml ] && [ -z "${KUBECONFIG:-}" ]; then
  export KUBECONFIG=/etc/rancher/k3s/k3s.yaml
fi
EOF
  chmod 0644 /etc/profile.d/felis.sh
}

install_controller_cli_wrapper() {
  cat > /usr/local/bin/felis <<EOF
#!/usr/bin/env bash
set -euo pipefail

NS="\${FELIS_NAMESPACE:-${NAMESPACE}}"
WORKER_INSTALL='${WORKER_INSTALL}'
EOF
  cat >> /usr/local/bin/felis <<'EOF'
KUBECTL="/usr/local/bin/k3s kubectl"

parse_ttl_seconds() {
  local rest="$1" total=0 num
  [ -n "$rest" ] || return 1
  while [[ "$rest" =~ ^([0-9]{1,5})([hms])(.*)$ ]]; do
    num=$((10#${BASH_REMATCH[1]}))
    case "${BASH_REMATCH[2]}" in
      h) total=$(( total + num * 3600 )) ;;
      m) total=$(( total + num * 60 )) ;;
      s) total=$(( total + num )) ;;
    esac
    rest="${BASH_REMATCH[3]}"
  done
  [ -z "$rest" ] && [ "$total" -gt 0 ] && [ "$total" -le 3600 ] || return 1
  printf '%s\n' "$total"
}

snapshot_node_names() {
  local names="|" n
  for n in $($KUBECTL get nodes -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true); do
    names="${names}${n}|"
  done
  printf '%s\n' "$names"
}

start_token_reaper() {
  local tok_id="$1" deadline="$2" existing="$3"
  local jp='{range .items[*]}{.metadata.name} {.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}'
  local script='
    tok_id="$1"; deadline="$2"; existing="$3"; jp="$4"
    while [ "$(date +%s)" -le "$deadline" ]; do
      sleep 2
      while IFS=" " read -r name ready; do
        [ -n "$name" ] || continue
        [ "$ready" = "True" ] || continue
        case "$existing" in
          *"|${name}|"*) continue ;;
        esac
        /usr/local/bin/k3s token delete "$tok_id" >/dev/null 2>&1 || true
        exit 0
      done < <(/usr/local/bin/k3s kubectl get nodes -o "jsonpath=${jp}" 2>/dev/null || true)
    done
    /usr/local/bin/k3s token delete "$tok_id" >/dev/null 2>&1 || true
  '
  systemd-run --quiet --no-block --unit="felis-token-reap-${tok_id}" /usr/bin/env bash -c "$script" _ "$tok_id" "$deadline" "$existing" "$jp" >/dev/null 2>&1 || true
}

handle_node_token() {
  case "${1:-}" in
    list)
      shift
      exec /usr/local/bin/k3s token list "$@"
      ;;
    revoke)
      shift
      local id="${1:-}"
      if [[ ! "$id" =~ ^[a-z0-9]{6}$ ]]; then
        printf 'felis node token revoke: valid 6-char token ID required\n' >&2
        exit 2
      fi
      exec /usr/local/bin/k3s token delete "$id"
      ;;
  esac

  local ttl="10m" out_file=""
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --ttl)
        [ "$#" -ge 2 ] || { printf 'felis node token: %s needs a value\n' "$1" >&2; exit 2; }
        ttl="$2"
        shift 2
        ;;
      --out)
        [ "$#" -ge 2 ] || { printf 'felis node token: %s needs a value\n' "$1" >&2; exit 2; }
        out_file="$2"
        shift 2
        ;;
      -*)
        printf 'felis node token: unknown option: %s\n' "$1" >&2
        exit 2
        ;;
      *)
        ttl="$1"
        shift
        ;;
    esac
  done

  local ttl_secs
  if ! ttl_secs="$(parse_ttl_seconds "$ttl")"; then
    printf 'felis node token: invalid lifetime %q (must be > 0 and <= 1h, e.g. 10m, 1h)\n' "$ttl" >&2
    exit 2
  fi

  if [ -n "$out_file" ] && ! ( umask 077 && set -C && : > "$out_file" ) 2>/dev/null; then
    printf 'felis node token: cannot create %s: it already exists, or its folder does not\n' "$out_file" >&2
    exit 1
  fi

  local existing_nodes tok tok_short tok_id deadline
  existing_nodes="$(snapshot_node_names)"
  if ! tok="$(/usr/local/bin/k3s token create --ttl "${ttl_secs}s" --description "felis-worker-join")"; then
    [ -z "$out_file" ] || rm -f "$out_file"
    exit 1
  fi
  tok_short="${tok##*::}"
  tok_id="${tok_short%%.*}"
  deadline=$(( $(date +%s) + ttl_secs ))
  if [[ "$tok_id" =~ ^[a-z0-9]{6}$ ]]; then
    start_token_reaper "$tok_id" "$deadline" "$existing_nodes"
  fi

  if [ -n "$out_file" ]; then
    printf '%s\n' "$tok" > "$out_file"
    printf 'Join token written to %s (ID %s, expires in %ss, single-use)\n' "$out_file" "$tok_id" "$ttl_secs" >&2
  else
    printf '%s\n' "$tok"
    printf 'Join token created (ID %s, expires in %ss; revoked after first worker becomes Ready).\n' "$tok_id" "$ttl_secs" >&2
  fi
  if [ -n "$WORKER_INSTALL" ]; then
    printf 'Install the worker software at this controller'"'"'s release; the CLI must match the checksum recorded here:\n  %s\n' "$WORKER_INSTALL" >&2
  fi
  printf 'On the worker, pass the token by file or stdin (avoid --token in argv):\n' >&2
  printf '  sudo felis node join --server https://<controller-ip>:6443 --token-file /path/to/token\n' >&2
  printf '  sudo felis node join --server https://<controller-ip>:6443 --token-file -\n' >&2
}

ipv6_hextet_count() {
  local side="$1"
  local -a parts=()
  if [ -z "$side" ]; then
    printf '0\n'
    return 0
  fi
  [[ "$side" != :* && "$side" != *: && "$side" != *::* ]] || return 1
  IFS=: read -ra parts <<< "$side"
  local g
  for g in "${parts[@]}"; do
    [[ "$g" =~ ^[0-9A-Fa-f]{1,4}$ ]] || return 1
  done
  printf '%s\n' "${#parts[@]}"
}

peer_cidr_family() {
  local raw="$1" addr prefix=""
  [ -n "$raw" ] || return 1
  if [[ "$raw" == */* ]]; then
    addr="${raw%%/*}"
    prefix="${raw#*/}"
    [[ "$prefix" =~ ^(0|[1-9][0-9]*)$ ]] || return 1
  else
    addr="$raw"
  fi
  if [[ "$addr" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then
    [ "$addr" != "0.0.0.0" ] || return 1
    local IFS=. o1 o2 o3 o4 o
    read -r o1 o2 o3 o4 <<< "$addr"
    for o in "$o1" "$o2" "$o3" "$o4"; do
      [[ "$o" =~ ^(0|[1-9][0-9]*)$ ]] || return 1
      [ "$((10#$o))" -le 255 ] || return 1
    done
    if [ -n "$prefix" ]; then
      [ "$((10#$prefix))" -ge 1 ] && [ "$((10#$prefix))" -le 32 ] || return 1
    fi
    printf 'ipv4\n'
    return 0
  fi
  if [[ "$addr" == *:* ]] && [[ "$addr" =~ ^[0-9A-Fa-f:]+$ ]]; then
    if [[ "$addr" == *::* ]]; then
      local rest="${addr#*::}"
      [[ "$rest" != *::* ]] || return 1
      local left="${addr%%::*}" right="$rest" lc rc
      lc="$(ipv6_hextet_count "$left")" || return 1
      rc="$(ipv6_hextet_count "$right")" || return 1
      [ "$((lc + rc))" -ge 1 ] && [ "$((lc + rc))" -le 7 ] || return 1
    else
      local total
      total="$(ipv6_hextet_count "$addr")" || return 1
      [ "$total" -eq 8 ] || return 1
    fi
    if [ -n "$prefix" ]; then
      [ "$((10#$prefix))" -ge 1 ] && [ "$((10#$prefix))" -le 128 ] || return 1
    fi
    printf 'ipv6\n'
    return 0
  fi
  return 1
}

handle_node_peer() {
  local action="$1" peer="${2:-}"
  if [ "$#" -ne 2 ]; then
    printf 'Usage: felis node %s <ip-or-cidr>\n' "$action" >&2
    exit 2
  fi
  local family
  if ! family="$(peer_cidr_family "$peer")"; then
    printf 'felis node %s: invalid IPv4/IPv6 IP or CIDR %q (non-zero prefix required)\n' "$action" "$peer" >&2
    exit 2
  fi
  local specs=('6443:tcp' '8472:udp') ports='k3s API (6443/tcp) and Flannel VXLAN (8472/udp)'
  case "$action" in
    allow-controller|revoke-controller)
      specs+=('2379-2380:tcp' '10250:tcp')
      ports='k3s API (6443/tcp), etcd (2379-2380/tcp), kubelet (10250/tcp) and Flannel VXLAN (8472/udp)'
      ;;
  esac
  if ! command -v firewall-cmd >/dev/null 2>&1 || ! systemctl is-active --quiet firewalld 2>/dev/null; then
    printf 'felis node %s: firewalld is not active; configure %s for %s manually\n' "$action" "$ports" "$peer" >&2
    exit 1
  fi
  local spec port proto rule
  for spec in "${specs[@]}"; do
    port="${spec%%:*}"
    proto="${spec#*:}"
    rule="rule family=\"${family}\" source address=\"${peer}\" port port=\"${port}\" protocol=\"${proto}\" accept"
    if [[ "$action" == allow-* ]]; then
      firewall-cmd --permanent --query-rich-rule="$rule" >/dev/null 2>&1 || firewall-cmd --permanent --add-rich-rule="$rule" >/dev/null
    elif firewall-cmd --permanent --query-rich-rule="$rule" >/dev/null 2>&1; then
      firewall-cmd --permanent --remove-rich-rule="$rule" >/dev/null
    fi
  done
  firewall-cmd --reload >/dev/null
  if [[ "$action" == allow-* ]]; then
    printf 'Allowed %s from %s\n' "$ports" "$peer"
  else
    printf 'Revoked %s access from %s\n' "$ports" "$peer"
  fi
}

case "${1:-}" in
  ""|-h|--help|help)
    cat <<'USAGE'
felis — Felis control-plane CLI

Usage:
  felis setup-link [-new-link]   Generate or regenerate one-time Web /setup link
  felis status                   Show control-plane pods, services and cronjobs
  felis logs [api|operator|postgres|velocity|artifacts|registry]
                                 Tail control-plane logs (default: api)
  felis mirror-build-tools [-only tool,...]
                                 Copy the servers' Java runtimes into the platform registry now
  felis node list                List cluster nodes
  felis node token [ttl] [--ttl dur] [--out file]
                                 Create a single-use worker join token (default: 10m, max: 1h)
  felis node token list|revoke <id>
                                 List or revoke active join tokens
  felis node allow-peer <ip-or-cidr>
                                 Allow k3s API (6443/tcp) & VXLAN (8472/udp) from a worker IP/CIDR
  felis node revoke-peer <ip-or-cidr>
                                 Revoke k3s API (6443/tcp) & VXLAN (8472/udp) access from an IP/CIDR
  felis node allow-controller <ip-or-cidr>
                                 Allow k3s API, etcd (2379-2380/tcp), kubelet (10250/tcp) & VXLAN from another controller
  felis node revoke-controller <ip-or-cidr>
                                 Revoke a removed controller's access
  felis node approve -name <node>
                                 Approve a joined worker for game servers
  felis node fence [-yes] -name <node>
                                 Take an offline worker out of service and release its servers
  felis converge [-user-rcon]    Repair the player entry and fill defaults older servers lack
  felis domain check             Check every surface that carries the domain
  felis domain set [-yes] <root-domain>
                                 Move the installation to a new root domain
  felis server-migrate start|status|retry|abort -name <server> ...
                                 Move a stopped server to another worker
  felis break-glass              Open emergency break-glass console
  felis version                  Show running Felis version
  felis <subcommand> [args...]   Run any felis subcommand inside deploy/felis-api
USAGE
    exit 0
    ;;
  status)
    $KUBECTL get namespace "$NS" -o name >/dev/null || exit 1
    exec $KUBECTL -n "$NS" get pods,svc,cronjobs
    ;;
  mirror-build-tools)
    shift
    only=""
    while [ $# -gt 0 ]; do
      case "$1" in
        -only|--only)
          [ $# -ge 2 ] || { echo "felis mirror-build-tools: $1 needs a value" >&2; exit 2; }
          only="$2"
          shift 2
          ;;
        -only=*|--only=*)
          only="${1#*=}"
          shift
          ;;
        *)
          echo "felis mirror-build-tools: unknown argument $1 (usage: felis mirror-build-tools [-only tool,...])" >&2
          exit 2
          ;;
      esac
    done
    job="felis-build-tools-$(date +%s)"
    if [ -z "$only" ]; then
      exec $KUBECTL -n "$NS" create job "$job" --from=cronjob/felis-build-tools
    fi
    case "$only" in
      *[!A-Za-z0-9,._-]*)
        echo "felis mirror-build-tools: -only takes comma-separated tool names" >&2
        exit 2
        ;;
    esac
    args_path=/spec/template/spec/containers/0/args/-
    $KUBECTL -n "$NS" create job "$job" --from=cronjob/felis-build-tools --dry-run=client -o json \
      | $KUBECTL patch --local -f - --type json -o json \
          -p "[{\"op\":\"add\",\"path\":\"${args_path}\",\"value\":\"-only\"},{\"op\":\"add\",\"path\":\"${args_path}\",\"value\":\"${only}\"}]" \
      | $KUBECTL -n "$NS" create -f -
    exit 0
    ;;
  logs)
    shift
    target="${1:-api}"
    case "$target" in
      api|operator|postgres|artifacts)
        shift || true
        exec $KUBECTL -n "$NS" logs -f "deploy/felis-${target}" "$@"
        ;;
      velocity)
        shift
        # Under controller high availability the proxy is a DaemonSet with one Pod per controller.
        if [ -n "$($KUBECTL -n "$NS" get daemonset felis-velocity --ignore-not-found -o name)" ]; then
          exec $KUBECTL -n "$NS" logs -f -l app.kubernetes.io/component=velocity -c velocity --prefix --max-log-requests=20 --tail=-1 "$@"
        fi
        exec $KUBECTL -n "$NS" logs -f deploy/felis-velocity "$@"
        ;;
      registry)
        shift || true
        exec $KUBECTL -n "$NS" logs -f deploy/registry "$@"
        ;;
      -*)
        exec $KUBECTL -n "$NS" logs -f deploy/felis-api "$@"
        ;;
      *)
        printf 'felis logs: unknown component %s (api, operator, postgres, velocity, artifacts or registry)\n' "$target" >&2
        exit 2
        ;;
    esac
    ;;
  node)
    case "${2:-}" in
      list)
        shift 2
        exec $KUBECTL get nodes -o wide "$@"
        ;;
      token)
        shift 2
        handle_node_token "$@"
        exit 0
        ;;
      allow-peer|revoke-peer|allow-controller|revoke-controller)
        peer_action="$2"
        shift 2
        handle_node_peer "$peer_action" "$@"
        exit 0
        ;;
    esac
    ;;
esac

case "${1:-}" in
  break-glass|setup-link)
    # An image older than this command does not know the flag.
    help="$($KUBECTL -n "$NS" exec deploy/felis-api -c api -- /usr/local/bin/felis "$1" -h 2>&1 || true)"
    if [[ "$help" == *-os-user* ]]; then
      verb="$1"
      shift
      set -- "$verb" -os-user "${SUDO_USER:-root}" "$@"
    fi
    ;;
esac

if [ -t 0 ] && [ -t 1 ]; then
  exec $KUBECTL -n "$NS" exec -it deploy/felis-api -c api -- /usr/local/bin/felis "$@"
elif [ "${1:-}" = apply ]; then
  exec $KUBECTL -n "$NS" exec -i deploy/felis-api -c api -- /usr/local/bin/felis "$@"
else
  exec $KUBECTL -n "$NS" exec deploy/felis-api -c api -- /usr/local/bin/felis "$@"
fi
EOF
  chmod 0755 /usr/local/bin/felis
}

install_felis_cli() {
  if [ -x /usr/local/bin/felis ] && { [ -z "$CLI_SHA256" ] || [ "$(sha256_file /usr/local/bin/felis)" = "$CLI_SHA256" ]; }; then
    log "felis CLI already installed"
    return 0
  fi
  local base_url asset url sums_url expected_sha
  asset="felis-linux-${arch}"
  if [[ "$CHANNEL" == v* ]]; then
    base_url="https://github.com/${FELIS_REPO}/releases/download/${CHANNEL}"
  else
    base_url="https://github.com/${FELIS_REPO}/releases/latest/download"
  fi
  url="${base_url}/${asset}"
  sums_url="${base_url}/SHA256SUMS"
  log "downloading felis CLI (${arch}) and verifying SHA256..."
  if [ -n "$CLI_SHA256" ]; then
    expected_sha="$CLI_SHA256"
  else
    download "$sums_url" -o "${WORK_DIR}/SHA256SUMS" \
      || die "failed to download ${sums_url}; ensure a GitHub Release with SHA256SUMS exists or place felis at /usr/local/bin/felis"
    expected_sha="$(release_sum "$asset" < "${WORK_DIR}/SHA256SUMS")"
  fi
  [[ "$expected_sha" =~ ^[0-9a-f]{64}$ ]] || die "missing or invalid checksum entry for ${asset} in ${sums_url}"
  download "$url" -o "${WORK_DIR}/${asset}" \
    || die "failed to download felis CLI from ${url}; ensure a GitHub Release exists or place felis at /usr/local/bin/felis"
  verify_sha256 "${WORK_DIR}/${asset}" "$expected_sha" "$asset"
  install -m 0755 "${WORK_DIR}/${asset}" /usr/local/bin/felis
}

# link_host_commands puts felis, k3s and helm on sudo's default PATH, which leaves out /usr/local/bin on RHEL-family hosts.
link_host_commands() {
  local name
  for name in felis k3s helm; do
    if [ -x "/usr/local/bin/${name}" ] && [ ! -e "/usr/bin/${name}" ]; then
      ln -sf "/usr/local/bin/${name}" "/usr/bin/${name}" \
        || log "WARNING: could not link /usr/bin/${name}; if sudo does not find ${name}, run sudo /usr/local/bin/${name}"
    fi
  done
}

run_verified_k3s_installer() {
  local role="$1" k3s_tag_url install_url script="${WORK_DIR}/k3s-install.sh"
  k3s_tag_url="${K3S_VERSION//+/%2B}"
  install_url="https://raw.githubusercontent.com/k3s-io/k3s/${k3s_tag_url}/install.sh"
  download "$install_url" -o "$script" || die "failed to download k3s installer from ${install_url}"
  verify_sha256 "$script" "$K3S_INSTALL_SHA256" "k3s install.sh (${K3S_VERSION})"
  if [ "$role" = "worker" ]; then
    INSTALL_K3S_VERSION="$K3S_VERSION" \
    INSTALL_K3S_SELINUX_WARN=true \
    INSTALL_K3S_SKIP_START=true \
    INSTALL_K3S_SKIP_ENABLE=true \
    INSTALL_K3S_EXEC="agent" \
    sh "$script"
  else
    INSTALL_K3S_VERSION="$K3S_VERSION" \
    INSTALL_K3S_SELINUX_WARN=true \
    INSTALL_K3S_EXEC="server --disable traefik --disable servicelb" \
    sh "$script"
  fi
}

# install_k3s_binary puts the K3S_VERSION binary in place and restarts the service $1 if it runs; the service keeps its own flags and environment.
install_k3s_binary() {
  local service="$1" asset=k3s base dir="${WORK_DIR}/k3s-binary"
  [ "$arch" = amd64 ] || asset="k3s-${arch}"
  base="https://github.com/k3s-io/k3s/releases/download/${K3S_VERSION//+/%2B}"
  mkdir -p "$dir"
  download "${base}/sha256sum-${arch}.txt" -o "${dir}/SHA256SUMS" || die "failed to download the k3s ${K3S_VERSION} checksums"
  download "${base}/${asset}" -o "${dir}/${asset}" || die "failed to download k3s ${K3S_VERSION}"
  verify_sha256 "${dir}/${asset}" "$(release_sum "$asset" < "${dir}/SHA256SUMS")" "k3s ${K3S_VERSION}"
  install -m 0755 "${dir}/${asset}" /usr/local/bin/k3s
  chcon -u system_u -r object_r -t container_runtime_exec_t /usr/local/bin/k3s >/dev/null 2>&1 || true
  if systemctl is-active --quiet "$service"; then
    systemctl restart "$service"
  fi
}

# installed_k3s_version prints the installed k3s version, such as v1.37.4+k3s1, or nothing without a working k3s binary.
installed_k3s_version() {
  { /usr/local/bin/k3s --version 2>/dev/null || true; } | awk '$1 == "k3s" && $2 == "version" { print $3; exit }'
}

k3s_minor() {
  local v="${1#v}"
  v="${v#*.}"
  printf '%s\n' "${v%%.*}"
}

# k3s_older succeeds when version $1 sorts before version $2.
k3s_older() {
  [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n1)" = "$1" ]
}

# k3s_update_allowed succeeds when k3s $1 may move to K3S_VERSION: Kubernetes moves up one minor version at a time.
k3s_update_allowed() {
  local have="$1"
  [ -n "$have" ] && k3s_older "$have" "$K3S_VERSION" || return 1
  if [ "$(( $(k3s_minor "$K3S_VERSION") - $(k3s_minor "$have") ))" -gt 1 ]; then
    log "WARNING: k3s ${have} is more than one minor version behind ${K3S_VERSION} and stays as it is; update it one minor version at a time (https://docs.felismc.com/en/operations/upgrade#k3s)."
    return 1
  fi
}

# controller_k3s_version prints the version of the controller this worker has joined, or nothing before it joins.
controller_k3s_version() {
  local kubeconfig=/var/lib/rancher/k3s/agent/kubelet.kubeconfig
  [ -f "$kubeconfig" ] || return 0
  { /usr/local/bin/k3s kubectl --kubeconfig "$kubeconfig" --request-timeout=10s version -o json 2>/dev/null || true; } \
    | sed -n 's/.*"gitVersion": *"\([^"]*\)".*/\1/p' | tail -n1
}

# helm_too_old is true for Helm before 3.14, which lacks --reset-then-reuse-values.
helm_too_old() {
  local v major minor
  v="$(helm version --template '{{.Version}}' 2>/dev/null || true)"
  v="${v#v}"
  major="${v%%.*}"
  minor="${v#*.}"
  minor="${minor%%.*}"
  [[ "$major" =~ ^[0-9]+$ && "$minor" =~ ^[0-9]+$ ]] || return 0
  [ "$major" -lt 3 ] || { [ "$major" -eq 3 ] && [ "$minor" -lt 14 ]; }
}

install_helm() {
  if command -v helm >/dev/null 2>&1; then
    if helm_too_old; then
      die "$(command -v helm) is Helm $(helm version --short 2>/dev/null || echo '(unknown version)'); Felis needs Helm 3.14 or newer. Upgrade it, or remove it so this installer installs Helm ${HELM_VERSION}."
    fi
    return 0
  fi
  command -v tar >/dev/null 2>&1 || die "tar is missing, and this installer needs it to unpack Helm; install it (sudo dnf install -y tar, or sudo apt install -y tar) and rerun"
  local expected_sha=""
  if [ -n "${FELIS_HELM_SHA256:-}" ]; then
    expected_sha="$FELIS_HELM_SHA256"
  elif [ "$HELM_VERSION" = "$DEFAULT_HELM_VERSION" ]; then
    case "$arch" in
      amd64) expected_sha="$HELM_SHA256_AMD64" ;;
      arm64) expected_sha="$HELM_SHA256_ARM64" ;;
    esac
  else
    die "FELIS_HELM_SHA256 must be set when overriding HELM_VERSION (${HELM_VERSION})"
  fi
  log "installing helm ${HELM_VERSION} (${arch})..."
  local tgz="${WORK_DIR}/helm.tgz"
  download "https://get.helm.sh/helm-${HELM_VERSION}-linux-${arch}.tar.gz" -o "$tgz" || die "failed to download helm ${HELM_VERSION}"
  verify_sha256 "$tgz" "$expected_sha" "helm ${HELM_VERSION} (${arch})"
  tar -xzf "$tgz" -C "$WORK_DIR"
  install -m 0755 "${WORK_DIR}/linux-${arch}/helm" /usr/local/bin/helm
  hash -r
}

# helm_apply_flag makes Helm 4 merge on the client as Helm 3 does, because a server-side apply fails on every field the panel has changed.
helm_apply_flag() {
  [[ "$(helm version --template '{{.Version}}')" == v3.* ]] || printf '%s\n' --server-side=false
}

# release_installed succeeds once the control namespace holds the Helm release felis.
release_installed() {
  [ -n "$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get secret -l owner=helm,name=felis -o name --request-timeout=10s 2>/dev/null || true)" ]
}

# check_ports_free stops an install that has no Felis release yet while another program listens on the panel or game port, whose connections Felis would take over.
check_ports_free() {
  local spec port busy holder
  ! release_installed || return 0
  command -v ss >/dev/null 2>&1 || return 0
  for spec in 30443:panel 25565:'game proxy'; do
    port="${spec%%:*}"
    busy="$(ss -Hltnp "sport = :${port}" 2>/dev/null || true)"
    [ -n "$busy" ] || continue
    holder="$(sed -n 's/.*users:(("\([^"]*\)",pid=\([0-9]*\).*/\1 (pid \2)/p' <<< "$busy")"
    holder="${holder%%$'\n'*}"
    die "${holder:-another program} listens on port ${port}/tcp, where Felis serves its ${spec#*:} and would take over that program's connections; stop it or move it to another port, then rerun"
  done
}

# require_kernel_modules stops when the running Red Hat kernel lacks the netfilter modules k3s needs.
require_kernel_modules() {
  command -v dnf >/dev/null 2>&1 && command -v modprobe >/dev/null 2>&1 && [ -d "/lib/modules/$(uname -r)" ] || return 0
  ! modprobe -nq xt_comment || return 0
  die "the running kernel $(uname -r) lacks the netfilter modules k3s needs; run: sudo dnf install -y kernel-modules-extra && sudo reboot, then rerun this installer"
}

# refuse_foreign_namespaces stops an install without a Felis release when a namespace Felis needs belongs to something else or to a Felis with another control namespace.
refuse_foreign_namespaces() {
  local ns owner held
  ! release_installed || return 0
  for ns in minecraft felis-build; do
    owner="$(/usr/local/bin/k3s kubectl get namespace "$ns" --ignore-not-found --request-timeout=10s \
      -o 'jsonpath={.metadata.name} {.metadata.annotations.meta\.helm\.sh/release-name} {.metadata.annotations.meta\.helm\.sh/release-namespace}' 2>/dev/null || true)"
    case "$owner" in
      ""|"${ns} felis ${NAMESPACE}") ;;
      "${ns} felis "?*) die "Felis is installed in the namespace ${owner##* }; rerun with FELIS_NAMESPACE=${owner##* } set after sudo" ;;
      *) die "this cluster already has a namespace ${ns}, which Felis did not create and needs for itself; move what it holds to another namespace, delete it, then rerun. Nothing in it was changed" ;;
    esac
  done
  # An uninstall that kept the data leaves this claim behind.
  [ -z "$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get pvc felis-postgres-data --ignore-not-found -o name --request-timeout=10s 2>/dev/null || true)" ] || return 0
  held="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get deployments,statefulsets,daemonsets,cronjobs,jobs,pods,persistentvolumeclaims \
    -l 'app.kubernetes.io/name!=felis' -o name --request-timeout=10s 2>/dev/null || true)"
  [ -z "$held" ] \
    || die "the namespace ${NAMESPACE} already holds what Felis did not create (${held//$'\n'/ }); rerun with FELIS_NAMESPACE=<another name> set after sudo. Nothing in it was changed"
}

# check_update_window stops a rerun before the maintenance window set in the panel opens; an API that is down or lacks the check stops nothing.
check_update_window() {
  local out
  [ "${FELIS_IGNORE_MAINTENANCE_WINDOW:-0}" != 1 ] || return 0
  if out="$(timeout 30 /usr/local/bin/k3s kubectl -n "$NAMESPACE" exec --pod-running-timeout=10s deploy/felis-api -c api -- \
    /usr/local/bin/felis update --window-check 2>&1)"; then
    [ -z "$out" ] || log "$out"
    return 0
  fi
  # kubectl also exits 1 when it cannot run the command, so its last line tells the two apart.
  [[ "$out" == *"command terminated with exit code 1" ]] || return 0
  die "${out%$'\n'*}
  To update this host now, rerun with FELIS_IGNORE_MAINTENANCE_WINDOW=1 set after sudo. Nothing was changed"
}

# installed_version prints the version stamp of the Felis this cluster runs: a release tag, or dev-<commit> for a build of main.
installed_version() {
  command -v helm >/dev/null 2>&1 || return 0
  { KUBECONFIG=/etc/rancher/k3s/k3s.yaml timeout 30 helm history felis -n "$NAMESPACE" -o json 2>/dev/null || true; } \
    | tr '}' '\n' | sed -n 's/.*"status":"deployed".*"app_version":"\([^"]*\)".*/\1/p' | tail -n1
}

# newer_than_release succeeds when the version stamp $1 is known to be newer than the release $2; GitHub orders a build of main and a release by their commits.
newer_than_release() {
  local have="$1" release="$2" tilde='~' order
  if is_valid_semver_tag "$have"; then
    # A version sort puts 1.0~rc before 1.0, and 1.0-rc after it.
    k3s_older "${release/-/$tilde}" "${have/-/$tilde}"
    return
  fi
  [[ "$have" =~ ^dev-([0-9a-f]{7,40})$ ]] || return 1
  order="$(download -m 30 --retry 0 "https://api.github.com/repos/${FELIS_REPO}/compare/${release}...${BASH_REMATCH[1]}?per_page=1" 2>/dev/null \
    | grep -Eo '"status": *"(ahead|behind|identical|diverged)"' || true)"
  [[ "${order%%$'\n'*}" == *'"ahead"' ]]
}

# refuse_downgrade stops a run that would put an older release over the installed Felis; an order that cannot be determined stops nothing.
refuse_downgrade() {
  local have advice
  [ "$CHANNEL" != "dev" ] || return 0
  have="$(installed_version)"
  [ -n "$have" ] && newer_than_release "$have" "$CHANNEL" || return 0
  case "$have" in
    dev-*) advice="Rerun with --dev to update to the newest development snapshot, or wait for a release that is newer than the installed snapshot" ;;
    *) advice="Rerun with --version ${have} or a newer release" ;;
  esac
  die "this installation runs Felis ${have}, and ${CHANNEL} is older; an older version cannot use the database of a newer one. ${advice}. Felis was not changed"
}

# require_longhorn_space stops a new controller of a highly available cluster on whose disk Longhorn could not place the control-plane volumes.
require_longhorn_space() {
  local size avail need_size need_free
  [ -n "$HA_MODE" ] && [ ! -f "${LONGHORN_DIR}/longhorn-disk.cfg" ] || return 0
  # A k3s without high availability is refused further below, whatever its disk.
  [ ! -f /etc/rancher/k3s/k3s.yaml ] || [ -f "$HA_CONFIG" ] || return 0
  read -r size avail _ < <(disk_figures "$LONGHORN_DIR") || return 0
  size=$(( size / 1024 ))
  avail=$(( avail / 1024 ))
  # Longhorn reserves 30% of a disk for other programs and places nothing on one with less than 25% free.
  need_size=$(( HA_VOLUMES_GIB * 100 / 70 + 1 ))
  need_free=$(( size / 4 + 1 ))
  [ "$need_free" -ge "$HA_VOLUMES_GIB" ] || need_free="$HA_VOLUMES_GIB"
  [ "$size" -lt "$need_size" ] || [ "$avail" -lt "$need_free" ] || return 0
  [ "$size" -ge "$need_size" ] || need_free="$HA_VOLUMES_GIB"
  die "the disk that holds ${LONGHORN_DIR} has ${size} GiB with ${avail} GiB free; a controller of a highly available cluster needs a disk of at least ${need_size} GiB with at least ${need_free} GiB free. Each controller keeps a full copy of the platform's volumes (${HA_VOLUMES_GIB} GiB), and Longhorn leaves part of the disk unused. Enlarge the disk or mount another one at ${LONGHORN_DIR}, then rerun. Nothing was changed"
}

require_kernel_modules
if [ "$MODE" = "controller" ]; then
  ! systemctl cat k3s-agent >/dev/null 2>&1 \
    || die "this host is a k3s worker (k3s-agent.service), which a controller cannot share; remove it first with: sudo /usr/local/bin/k3s-agent-uninstall.sh"
  check_ports_free
  refuse_foreign_namespaces
  refuse_downgrade
  require_longhorn_space
  check_update_window
  install_helm
elif systemctl cat k3s >/dev/null 2>&1; then
  die "this host runs a k3s server (k3s.service), which a worker cannot share; install the worker on another host, or uninstall that k3s first"
fi

configure_firewalld_for_k3s
ensure_swap

if [ "$MODE" = "worker" ]; then
  have="$(installed_k3s_version)"
  controller="$(controller_k3s_version)"
  joined=false
  if [ -f /var/lib/rancher/k3s/agent/kubelet.kubeconfig ]; then
    joined=true
    log "this worker has already joined a controller; updating its software."
  fi
  if [ ! -x /usr/local/bin/k3s ] || ! systemctl cat k3s-agent >/dev/null 2>&1; then
    log "installing k3s agent binary ${K3S_VERSION} (not started yet)..."
    run_verified_k3s_installer worker
  elif [ -z "$have" ]; then
    log "the k3s binary is damaged; installing k3s ${K3S_VERSION} again..."
    install_k3s_binary k3s-agent
  elif [ "$joined" = "true" ] && [ -z "$controller" ] && [ "$have" != "$K3S_VERSION" ]; then
    log "WARNING: could not read the controller's k3s version; k3s on this worker stays at ${have}. Rerun once the controller answers."
  elif [ -n "$controller" ] && k3s_older "$controller" "$K3S_VERSION"; then
    log "WARNING: the controller runs k3s ${controller}, older than ${K3S_VERSION}; k3s on this worker stays at ${have} until the controller is updated first."
  elif k3s_update_allowed "$have"; then
    log "updating k3s agent ${have} -> ${K3S_VERSION}..."
    install_k3s_binary k3s-agent
  else
    log "k3s ${have} already installed"
  fi
  if [ "$joined" = "true" ] && [ -z "$have" ]; then
    log "WARNING: could not read the controller's k3s version; this worker now runs k3s ${K3S_VERSION}. If the controller runs an older k3s, update the controller."
  fi
  install_shell_profile
  install_felis_cli
  link_host_commands
  if [ "$joined" = "true" ]; then
    log "worker software updated; this worker stays joined and needs no new token or approval."
  else
    log "worker software installed."
    log "next step — bind this worker to your controller:"
    log "  sudo felis node join"
    log "  (or: sudo felis node join --server https://<controller-ip>:6443 --token-file /path/to/token)"
  fi
  log "if a server on this worker uses extra ports, open the ports the panel shows (30000-32767) on this worker as well."
  exit 0
fi

NODE_NAME_FILE=/etc/rancher/k3s/config.yaml.d/05-node-name.yaml

controller_node_name() {
  local name
  name="$(awk -F'"' '/^node-name:/ { print $2; exit }' "$NODE_NAME_FILE" 2>/dev/null || true)"
  printf '%s\n' "${name:-$(uname -n | tr '[:upper:]' '[:lower:]')}"
}

# pin_node_name writes $1 as the k3s node name unless the settings already hold one, so renaming the host does not register a second node.
pin_node_name() {
  local tmp
  [ ! -f "$NODE_NAME_FILE" ] || return 0
  if grep -qsE '^node-name:' /etc/rancher/k3s/config.yaml /etc/rancher/k3s/config.yaml.d/*.yaml \
    || grep -qsE -- '--node-name|K3S_NODE_NAME' /etc/systemd/system/k3s.service /etc/systemd/system/k3s.service.env; then
    return 0
  fi
  mkdir -p "$(dirname "$NODE_NAME_FILE")"
  tmp="$(mktemp)"
  printf 'node-name: "%s"\n' "$1" > "$tmp"
  install -m 0600 "$tmp" "$NODE_NAME_FILE"
  rm -f "$tmp"
}

# first_node_of_host prints the oldest control-plane node registered from the machine that runs node $1.
first_node_of_host() {
  { /usr/local/bin/k3s kubectl get nodes -l node-role.kubernetes.io/control-plane --sort-by=.metadata.creationTimestamp \
    -o jsonpath='{range .items[*]}{.metadata.name}{"\t"}{.status.nodeInfo.machineID}{"\t"}{.status.nodeInfo.systemUUID}{"\n"}{end}' 2>/dev/null || true; } \
    | awk -F'\t' -v self="$1" '
      { name[NR] = $1; machine[NR] = $2 "/" $3 }
      $1 == self { own = machine[NR] }
      END { for (i = 1; i <= NR; i++) if (machine[i] == own) { print name[i]; exit } }'
}

# reclaim_renamed_node returns a renamed controller to its first node, where its volumes are bound.
reclaim_renamed_node() {
  local current first pinned running
  current="$(uname -n | tr '[:upper:]' '[:lower:]')"
  # The nodes of an etcd cluster are separate servers, so this host keeps its own name there.
  if [ -d "$K3S_ETCD_DIR" ]; then
    pin_node_name "$current"
    return 0
  fi
  running="$(/usr/local/bin/k3s kubectl --kubeconfig /var/lib/rancher/k3s/agent/kubelet.kubeconfig auth whoami -o jsonpath='{.status.userInfo.username}' 2>/dev/null || true)"
  running="${running#system:node:}"
  if [ ! -f "$NODE_NAME_FILE" ]; then
    # A k3s that has just started under a new name registers its node a moment later.
    wait_node_ready 30 "${running:-$current}" || true
    first="$(first_node_of_host "${running:-$current}")"
    [ -z "$first" ] || pin_node_name "$first"
  fi
  [ -f "$NODE_NAME_FILE" ] || return 0
  pinned="$(sed -n 's/^node-name: "\(.*\)"$/\1/p' "$NODE_NAME_FILE")"
  [ -n "$pinned" ] && [ -n "$running" ] && [ "$pinned" != "$running" ] || return 0
  log "k3s runs this host as ${running}, but its volumes are on ${pinned}; restarting k3s as ${pinned}..."
  systemctl restart k3s
  wait_node_ready 90 "$pinned" || die "k3s node ${pinned} did not become Ready after the restart; see: journalctl -u k3s -n 50"
  /usr/local/bin/k3s kubectl delete node "$running" --wait=false >/dev/null 2>&1 || true
}

# follow_host_address restarts k3s when this node still carries an address the host no longer holds, so it registers the current one.
follow_host_address() {
  local node registered held a
  node="$(controller_node_name)"
  registered="$(/usr/local/bin/k3s kubectl get node "$node" -o jsonpath='{.status.addresses[?(@.type=="InternalIP")].address}' 2>/dev/null || true)"
  held="$(ip -o addr show 2>/dev/null | awk '{ split($4, a, "/"); print a[1] }')"
  for a in $registered; do
    if ! grep -qxF "$a" <<< "$held"; then
      log "this host no longer holds ${a}, the address its k3s node registered; restarting k3s so the node takes the current address..."
      systemctl restart k3s
      return 0
    fi
  done
}

# Felis admits only kubelets that register quarantined, and a restarted controller registers again; its existing Node keeps its own taints.
quarantine_controller_registration() {
  local file=/etc/rancher/k3s/config.yaml.d/10-felis-controller.yaml tmp
  tmp="$(mktemp)"
  printf 'node-taint+:\n  - "felis.lolicon.best/unapproved=true:NoSchedule"\n' > "$tmp"
  if [ -f "$file" ] && cmp -s "$tmp" "$file"; then
    rm -f "$tmp"
    return 0
  fi
  mkdir -p "$(dirname "$file")"
  install -m 0600 "$tmp" "$file"
  rm -f "$tmp"
}

# ha_installed succeeds on a controller this installer put on embedded etcd; a k3s the user started that way stays as it is.
ha_installed() {
  [ -d "$K3S_ETCD_DIR" ] && [ -f "$HA_CONFIG" ]
}

# configure_ha_k3s starts embedded etcd on the first controller and makes each further one join it as a server.
configure_ha_k3s() {
  local dir=/etc/rancher/k3s tmp
  mkdir -p "${dir}/config.yaml.d"
  tmp="$(mktemp)"
  if [ "$HA_MODE" = "init" ]; then
    printf 'cluster-init: true\n' > "$tmp"
  else
    (umask 077 && head -n1 "$JOIN_TOKEN_FILE" > "${tmp}.token")
    install -m 0600 "${tmp}.token" "${dir}/felis-server-token"
    rm -f "${tmp}.token"
    printf 'server: "%s"\ntoken-file: "%s"\n' "$JOIN_SERVER" "${dir}/felis-server-token" > "$tmp"
  fi
  install -m 0600 "$tmp" "${dir}/config.yaml.d/20-felis-ha.yaml"
  rm -f "$tmp"
}

if [ -n "$HA_MODE" ] && [ -f /etc/rancher/k3s/k3s.yaml ] && ! ha_installed; then
  die "this host already runs k3s without Felis's high availability, which starts from a fresh install: copy the backups off-site and rebuild the installation on controllers installed with --ha (https://docs.felismc.com/en/guide/distributed#controller-ha)"
fi
if [ -n "$HA_MODE" ]; then
  configure_ha_k3s
fi
if [ "$HA_MODE" = "join" ]; then
  quarantine_controller_registration
fi

# start_k3s starts a stopped k3s and enables it at boot without waiting, since its unit has no start timeout.
start_k3s() {
  systemctl is-active --quiet k3s && return 0
  log "k3s is not running; starting it..."
  systemctl enable --now --no-block k3s >/dev/null 2>&1 || die "could not start k3s; see: journalctl -u k3s -n 50"
}

if [ -f /etc/rancher/k3s/k3s.yaml ] && systemctl cat k3s >/dev/null 2>&1; then
  have="$(installed_k3s_version)"
  if [ -z "$have" ]; then
    log "the k3s binary is missing; installing k3s ${K3S_VERSION} for the existing service..."
    install_k3s_binary k3s
  elif k3s_update_allowed "$have"; then
    # Running pods keep running while k3s restarts on the new version.
    log "updating k3s ${have} -> ${K3S_VERSION}..."
    install_k3s_binary k3s
  else
    log "k3s ${have} already installed"
  fi
  start_k3s
  follow_host_address
else
  pin_node_name "$(uname -n | tr '[:upper:]' '[:lower:]')"
  log "installing k3s controller ${K3S_VERSION}..."
  run_verified_k3s_installer controller
fi

install_shell_profile
export KUBECONFIG=/etc/rancher/k3s/k3s.yaml

# label_controller_nodes marks the controllers; under high availability it also gives each one a Longhorn disk and admits a joined one.
label_controller_nodes() {
  local nodes n extra=()
  nodes="$(/usr/local/bin/k3s kubectl get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[*].metadata.name}' 2>/dev/null || true)"
  ! ha_installed || extra=(node.longhorn.io/create-default-disk=true)
  for n in $nodes; do
    /usr/local/bin/k3s kubectl label node "$n" \
      felis.node-restriction.kubernetes.io/role=controller \
      "felis.node-restriction.kubernetes.io/identity=${n}" \
      "${extra[@]+"${extra[@]}"}" \
      --overwrite >/dev/null
    if ha_installed; then
      /usr/local/bin/k3s kubectl taint node "$n" felis.lolicon.best/unapproved:NoSchedule- >/dev/null 2>&1 || true
    fi
  done
}

# wait_node_ready polls $1 times, two seconds apart, until one of the nodes named after it (or any node) is Ready.
wait_node_ready() {
  local tries="$1"
  shift
  for _ in $(seq 1 "$tries"); do
    /usr/local/bin/k3s kubectl get nodes "$@" 2>/dev/null | grep " Ready " >/dev/null && return 0
    sleep 2
  done
  return 1
}

# k3s_fault prints the last fatal error k3s logged in the past five minutes, or the last error when none was fatal.
k3s_fault() {
  { journalctl -u k3s --since -5min --no-pager -o cat 2>/dev/null || true; } |
    awk '/level=fatal/ { fatal = $0 } /level=error/ { error = $0 } END { print (fatal ? fatal : error) }'
}

# refuse_join_without_ha stops a controller that joined a cluster whose Felis runs without high availability.
refuse_join_without_ha() {
  local values
  [ "$HA_MODE" = "join" ] && release_installed || return 0
  values="$(helm get values felis -n "$NAMESPACE" -o json)" || die "could not read the values of the Helm release felis; rerun this installer"
  ! grep -Eq '"controllerHA":\{([^}]*,)?"enabled":true' <<< "$values" || return 0
  die "Felis on this cluster was installed without --ha and takes no further controller. Take this host out again in this order: sudo /usr/local/bin/k3s kubectl --server ${JOIN_SERVER} delete node $(controller_node_name) && sudo /usr/local/bin/k3s-uninstall.sh. Several controllers need an installation started with --ha (https://docs.felismc.com/en/guide/distributed#controller-ha)"
}

# A joining controller waits for its own node; the others are Ready already.
READY_NODE=()
[ "$HA_MODE" != "join" ] || READY_NODE=("$(controller_node_name)")
log "waiting for k3s node to become Ready..."
if ! wait_node_ready 90 "${READY_NODE[@]+"${READY_NODE[@]}"}"; then
  fault="$(k3s_fault)"
  die "k3s node did not become Ready in time${fault:+ (k3s: ${fault})}; see: systemctl status k3s and journalctl -u k3s -n 50"
fi
# The first checks found nothing on a k3s that was stopped or not installed yet.
refuse_foreign_namespaces
refuse_downgrade
refuse_join_without_ha
reclaim_renamed_node
label_controller_nodes

# allow_cluster_peers opens this controller to every other controller and worker, which a highly available cluster reaches it from.
allow_cluster_peers() {
  local addr
  firewalld_active || return 0
  while read -r addr; do
    allow_from "$addr" "${CONTROLLER_PEER_PORTS[@]}"
  done < <(node_addresses node-role.kubernetes.io/control-plane)
  while read -r addr; do
    allow_from "$addr" 6443/tcp 8472/udp
  done < <(node_addresses '!node-role.kubernetes.io/control-plane')
  firewall-cmd --reload >/dev/null
}

node_addresses() {
  /usr/local/bin/k3s kubectl get nodes -l "$1" \
    -o jsonpath='{range .items[*]}{range .status.addresses[?(@.type=="InternalIP")]}{.address}{"\n"}{end}{end}' 2>/dev/null || true
}

if ha_installed; then
  allow_cluster_peers
fi

quarantine_controller_registration

# install_iscsi installs and starts the iSCSI initiator Longhorn attaches volumes with.
install_iscsi() {
  if ! command -v iscsiadm >/dev/null 2>&1; then
    log "installing the iSCSI initiator Longhorn needs..."
    if command -v apt-get >/dev/null 2>&1; then
      apt-get update -qq >/dev/null && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq open-iscsi >/dev/null
    elif command -v dnf >/dev/null 2>&1; then
      dnf install -y -q iscsi-initiator-utils >/dev/null
    elif command -v yum >/dev/null 2>&1; then
      yum install -y -q iscsi-initiator-utils >/dev/null
    elif command -v zypper >/dev/null 2>&1; then
      zypper --non-interactive --quiet install open-iscsi >/dev/null
    elif command -v pacman >/dev/null 2>&1; then
      pacman -S --noconfirm --needed open-iscsi >/dev/null
    else
      die "Longhorn needs open-iscsi; install it with this host's package manager and rerun"
    fi || die "could not install open-iscsi, which Longhorn needs"
  fi
  systemctl enable --now iscsid >/dev/null 2>&1 || systemctl enable --now iscsid.socket >/dev/null 2>&1 \
    || die "could not start iscsid, which Longhorn needs"
  modprobe iscsi_tcp 2>/dev/null || true
  # multipathd would claim the iSCSI disks Longhorn attaches, so it leaves them alone.
  if systemctl is-active --quiet multipathd 2>/dev/null && [ ! -f /etc/multipath/conf.d/felis-longhorn.conf ]; then
    mkdir -p /etc/multipath/conf.d
    printf 'blacklist {\n  device {\n    vendor "IET"\n    product "VIRTUAL-DISK"\n  }\n}\n' > /etc/multipath/conf.d/felis-longhorn.conf
    systemctl reload multipathd || die "could not reload multipathd, which would claim Longhorn's disks"
  fi
}

# install_longhorn keeps the controllers' volumes as Longhorn replicas; worker volumes stay on the default local-path class.
install_longhorn() {
  local chart="${WORK_DIR}/longhorn-${LONGHORN_VERSION}.tgz" controller=felis.node-restriction.kubernetes.io/role=controller apply
  apply="$(helm_apply_flag)"
  download "https://github.com/longhorn/charts/releases/download/longhorn-${LONGHORN_VERSION}/longhorn-${LONGHORN_VERSION}.tgz" -o "$chart" \
    || die "failed to download the Longhorn ${LONGHORN_VERSION} chart"
  verify_sha256 "$chart" "$LONGHORN_CHART_SHA256" "Longhorn chart ${LONGHORN_VERSION}"
  log "installing Longhorn ${LONGHORN_VERSION} on the controllers..."
  if ! helm upgrade --install longhorn "$chart" --namespace longhorn-system --create-namespace \
    --set persistence.defaultClass=false \
    --set defaultSettings.createDefaultDiskLabeledNodes=true \
    --set defaultSettings.nodeDownPodDeletionPolicy=delete-both-statefulset-and-deployment-pod \
    --set-string "defaultSettings.systemManagedComponentsNodeSelector=${controller/=/:}" \
    --set-string "longhornManager.nodeSelector.${controller//./\\.}" \
    --set-string "longhornGlobalManager.nodeSelector.${controller//./\\.}" \
    --set-string "longhornDriver.nodeSelector.${controller//./\\.}" \
    --set-string "longhornUI.nodeSelector.${controller//./\\.}" \
    ${apply:+"$apply"} --wait --timeout 15m >/dev/null; then
    die "Longhorn ${LONGHORN_VERSION} did not become ready; see 'kubectl -n longhorn-system get pods'"
  fi
}

if ha_installed; then
  install_iscsi
  install_longhorn
fi

# recover_stuck_helm_release clears a Helm release that an interrupted install or upgrade left pending.
recover_stuck_helm_release() {
  local status
  status="$(helm history felis -n "$NAMESPACE" --max 1 -o json 2>/dev/null | sed -n 's/.*"status":"\([^"]*\)".*/\1/p' || true)"
  case "$status" in
    pending-install)
      log "previous install was interrupted (${status}); cleaning up stuck Helm release..."
      helm uninstall felis -n "$NAMESPACE" --no-hooks
      ;;
    pending-upgrade|pending-rollback)
      # Deleting the unfinished revision's record lets this run upgrade from the last revision without re-applying an older manifest.
      log "previous upgrade was interrupted (${status}); discarding its unfinished Helm revision..."
      /usr/local/bin/k3s kubectl -n "$NAMESPACE" delete secret -l "owner=helm,name=felis,status=${status}"
      ;;
  esac
}

# host_cidrs prints a single-host CIDR for each IP address on stdin and drops other lines.
host_cidrs() {
  sed -nE -e 's|^([0-9]{1,3}\.){3}[0-9]{1,3}$|&/32|p' -e 's|^[0-9A-Fa-f]*:[0-9A-Fa-f:]*$|&/128|p'
}

# list_set_args prints one Helm --set per line on stdin, which together fill the list $1 without duplicates.
list_set_args() {
  sort -u | awk -v key="$1" 'NF { printf "--set\n%s[%d]=%s\n", key, n++, $0 }'
}

# metadata_get asks a cloud metadata service and prints nothing when it does not answer.
metadata_get() {
  curl -fsS --noproxy '*' --max-time 2 "$@" 2>/dev/null || true
}

# cloud_public_ipv4 prints the public address the cloud provider maps to this host's address $1; the hardware vendor picks the endpoint, since on any other network anyone could answer for it.
cloud_public_ipv4() {
  local host_ip="$1" dmi=/sys/class/dmi/id base=http://169.254.169.254 vendor token ip=""
  vendor="$(cat "${dmi}/sys_vendor" "${dmi}/product_name" "${dmi}/chassis_asset_tag" "${dmi}/bios_version" 2>/dev/null || true)"
  case "$vendor" in
    *"Alibaba Cloud"*)
      ip="$(metadata_get http://100.100.100.200/latest/meta-data/eipv4)"
      ip="${ip:-$(metadata_get http://100.100.100.200/latest/meta-data/public-ipv4)}"
      ;;
    *"Tencent Cloud"*)
      ip="$(metadata_get http://metadata.tencentyun.com/latest/meta-data/public-ipv4)"
      ;;
    # Xen-based EC2 instances name Amazon only in the BIOS version, such as 4.11.amazon.
    *"Amazon EC2"* | *[0-9].amazon*)
      token="$(metadata_get -X PUT -H 'X-aws-ec2-metadata-token-ttl-seconds: 60' "${base}/latest/api/token")"
      ip="$(metadata_get -H "X-aws-ec2-metadata-token: ${token}" "${base}/latest/meta-data/public-ipv4")"
      ;;
    *"Google Compute Engine"*)
      ip="$(metadata_get -H 'Metadata-Flavor: Google' "${base}/computeMetadata/v1/instance/network-interfaces/0/access-configs/0/external-ip")"
      ;;
    # Azure sets this chassis asset tag on every virtual machine.
    *7783-7084-3265-9085-8269-3286-77*)
      ip="$(metadata_get -H 'Metadata: true' "${base}/metadata/instance/network/interface/0/ipv4/ipAddress/0/publicIpAddress?api-version=2021-02-01&format=text")"
      # Standard SKU addresses appear only in the load balancer metadata.
      if [ -z "$ip" ]; then
        ip="$(metadata_get -H 'Metadata: true' "${base}/metadata/loadbalancer?api-version=2020-10-01" | tr -d '[:space:]' \
          | sed -n 's/.*"publicIpAddresses":\[\([^]]*\)\].*/\1/p' | tr '}' '\n' \
          | sed -n "/\"privateIpAddress\":\"${host_ip}\"/s/.*\"frontendIpAddress\":\"\([0-9.]*\)\".*/\1/p")"
      fi
      ;;
  esac
  if is_ipv4 "$ip" && ! is_private_ipv4 "$ip" && [[ ! "$ip" =~ ^(0|127|169\.254|22[4-9]|2[345][0-9])\. ]]; then
    printf '%s\n' "$ip"
  fi
}

# public_address_args prints Helm flags that record the public address for panel links; under high availability no single host's address fits.
public_address_args() {
  local node_ip ip=""
  if [ -n "$PUBLIC_IP" ]; then
    printf '%s\n' --set-string "access.publicAddress=${PUBLIC_IP}"
    return 0
  fi
  ! ha_installed || return 0
  read -r node_ip < <(node_addresses node-role.kubernetes.io/control-plane) || return 0
  if is_private_ipv4 "$node_ip"; then
    ip="$(cloud_public_ipv4 "$node_ip")"
    [ -n "$ip" ] || return 0
    if ! helm get values felis -n "$NAMESPACE" -o json 2>/dev/null | grep '"publicAddress":"[^"]' >/dev/null; then
      log "found public address ${ip} in the cloud provider's metadata; panel links use it when no domain is set (change it with --public-ip)." >&2
    fi
  fi
  printf '%s\n' --set-string "access.detectedAddress=${ip}"
}

# server_egress_deny_args prints Helm flags that keep game servers off every address of this host and of each node, public ones included, and off the ranges the release already denies.
server_egress_deny_args() {
  {
    helm get values felis -n "$NAMESPACE" -o json 2>/dev/null \
      | sed -n 's/.*"serverEgressDenyCIDRs":\[\([^]]*\)\].*/\1/p' | tr -d '" ' | tr ',' '\n' || true
    {
      printf '%s\n' "${PUBLIC_ADDRESS_ARGS[@]+"${PUBLIC_ADDRESS_ARGS[@]##*=}"}"
      ip -o addr show scope global 2>/dev/null | awk '$3 == "inet" || $3 == "inet6" { split($4, a, "/"); print a[1] }'
      /usr/local/bin/k3s kubectl get nodes -o jsonpath='{range .items[*]}{range .status.addresses[*]}{.address}{"\n"}{end}{end}' 2>/dev/null
    } | host_cidrs
  } | list_set_args networkPolicies.serverEgressDenyCIDRs
}

# distributed_args prints Helm flags that turn on multi-node mode once a worker has joined or the controllers are highly available, and let every node pull server images.
distributed_args() {
  local workers
  workers="$(/usr/local/bin/k3s kubectl get nodes -l '!node-role.kubernetes.io/control-plane' -o name 2>/dev/null || true)"
  [ -n "$workers" ] || ha_installed || return 0
  printf '%s\n' --set distributed.enabled=true
  ! ha_installed || printf '%s\n' --set controllerHA.enabled=true
  # A node reaches the registry Pod from its flannel address, the network address of its Pod range, or from its own address.
  /usr/local/bin/k3s kubectl get nodes -o jsonpath='{range .items[*]}{.spec.podCIDR}{"\n"}{range .status.addresses[?(@.type=="InternalIP")]}{.address}{"\n"}{end}{end}' 2>/dev/null \
    | sed 's|/.*||' | host_cidrs | list_set_args networkPolicies.registryNodeCIDRs
}

# Helm applies a chart's crds/ only on the first install, so every run applies them before upgrading.
apply_chart_crds() {
  local chart="$1"
  helm show crds "$chart" \
    | /usr/local/bin/k3s kubectl apply --server-side --force-conflicts --field-manager=felis-install -f - >/dev/null
}

# run_helm keeps the values earlier runs or the operator set; flags given now override them.
run_helm() {
  local chart="$1" apply
  shift
  recover_stuck_helm_release
  apply_chart_crds "$chart" || return 1
  apply="$(helm_apply_flag)"
  helm upgrade --install felis "$chart" \
    --namespace "$NAMESPACE" --create-namespace \
    --reset-then-reuse-values \
    ${apply:+"$apply"} "$@"
}

# deploy_chart installs one published chart after checking that it pins its image by digest and, for a release, names that release.
deploy_chart() {
  local version="$1" release="$2" dir chart app_version
  shift 2
  dir="$(mktemp -d -p "$WORK_DIR")"
  helm pull "$CHART_OCI" --version "$version" -d "$dir" >/dev/null || die "could not pull the Felis chart ${version} from ${CHART_OCI}"
  chart="$(find "$dir" -maxdepth 1 -name '*.tgz' -print -quit)"
  app_version="$(helm show chart "$chart" | awk '$1 == "appVersion:" { gsub(/"/, "", $2); print $2; exit }')"
  if { [ -n "$release" ] && [ "$app_version" != "$release" ]; } || ! grep -Eq '^  digest: "?sha256:[0-9a-f]{64}"?$' < <(helm show values "$chart"); then
    die "the chart ${version} at ${CHART_OCI} names release '${app_version}' or leaves its image unpinned; refusing to install it"
  fi
  run_helm "$chart" "$@" || die "Helm deployment of ${chart##*/} failed; see the Helm output above"
}

WORKER_INSTALL=""
mapfile -t PUBLIC_ADDRESS_ARGS < <(public_address_args)
mapfile -t EGRESS_DENY_ARGS < <(server_egress_deny_args)
mapfile -t DISTRIBUTED_ARGS < <(distributed_args)
if ha_installed; then
  log "the controllers are highly available; deploying in multi-node mode with replicated volumes."
elif [ "${#DISTRIBUTED_ARGS[@]}" -gt 0 ]; then
  log "a worker node has joined; deploying in multi-node mode."
fi
HELM_EULA_ARGS=()
if [ "$ACCEPT_EULA" = "true" ]; then
  HELM_EULA_ARGS=(--set "velocity.lobbyEula=true")
fi
# The empty image.tag clears a tag kept from an earlier install.
HELM_ARGS=(--set-string image.tag= "${EGRESS_DENY_ARGS[@]}" "${PUBLIC_ADDRESS_ARGS[@]+"${PUBLIC_ADDRESS_ARGS[@]}"}" "${DISTRIBUTED_ARGS[@]+"${DISTRIBUTED_ARGS[@]}"}" "${HELM_EULA_ARGS[@]+"${HELM_EULA_ARGS[@]}"}")
if [ "$CHANNEL" = "dev" ]; then
  log "deploying Felis (dev) via Helm..."
  # Builds of main publish charts 0.0.0-main.<UTC timestamp> that pin their images by digest; the range excludes release charts.
  deploy_chart '>=0.0.0-main.0 <0.0.0-n' "" "${HELM_ARGS[@]}"
else
  log "deploying Felis (${CHANNEL}) via Helm..."
  deploy_chart "${CHANNEL#v}" "$CHANNEL" "${HELM_ARGS[@]}"
  worker_sha="$(download "https://github.com/${FELIS_REPO}/releases/download/${CHANNEL}/SHA256SUMS" | release_sum "felis-linux-${arch}" || true)"
  if [[ "$worker_sha" =~ ^[0-9a-f]{64}$ ]]; then
    WORKER_INSTALL="curl -fsSL https://raw.githubusercontent.com/${FELIS_REPO}/${CHANNEL}/deploy/install.sh | sudo bash -s -- --worker --version ${CHANNEL} --cli-sha256 ${worker_sha}"
  else
    log "WARNING: could not read the ${CHANNEL} worker CLI checksum; 'felis node token' will not print a pinned worker install command."
  fi
fi

install_controller_cli_wrapper
link_host_commands

# configure_registry_mirror lets containerd pull server images from the in-cluster registry through its Service address.
configure_registry_mirror() {
  local file=/etc/rancher/k3s/registries.yaml ip tmp
  ip="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get service registry -o jsonpath='{.spec.clusterIP}' 2>/dev/null || true)"
  if [ -z "$ip" ]; then
    log "WARNING: could not read the registry Service address; servers cannot start until ${file} mirrors registry.${NAMESPACE}.svc:5000."
    return 0
  fi
  tmp="$(mktemp)"
  printf 'mirrors:\n  "registry.%s.svc:5000":\n    endpoint:\n      - "http://%s:5000"\n' "$NAMESPACE" "$ip" > "$tmp"
  if [ -f "$file" ] && cmp -s "$tmp" "$file"; then
    rm -f "$tmp"
    return 0
  fi
  # The installer's own file is exactly its four-line mirror; anything else belongs to the administrator.
  if [ -f "$file" ] && ! { [ "$(wc -l < "$file")" = 4 ] && grep -qxF "  \"registry.${NAMESPACE}.svc:5000\":" "$file"; }; then
    rm -f "$tmp"
    grep -qF "\"http://${ip}:5000\"" "$file" \
      || log "WARNING: ${file} has other mirrors; add registry.${NAMESPACE}.svc:5000 -> http://${ip}:5000 to it and restart k3s so servers can start."
    return 0
  fi
  install -m 0600 "$tmp" "$file"
  rm -f "$tmp"
  log "restarting k3s to load the registry mirror (registry.${NAMESPACE}.svc:5000 -> http://${ip}:5000)..."
  systemctl restart k3s
  wait_node_ready 60 || die "k3s did not come back after loading the registry mirror"
}

configure_registry_mirror

wait_for_api_ready() {
  log "waiting for felis-api to become Ready..."
  local last_state=""
  for _ in $(seq 1 100); do
    local ready
    ready="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get deploy felis-api -o jsonpath='{.status.readyReplicas}' 2>/dev/null || true)"
    if [ "${ready:-0}" -ge 1 ] 2>/dev/null; then
      log "felis-api is Ready."
      return 0
    fi
    local state
    state="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get pods -l app.kubernetes.io/component=api --no-headers 2>/dev/null | awk '{print $1 ":" $3}' | tr '\n' ' ' || true)"
    if [ -n "$state" ] && [ "$state" != "$last_state" ]; then
      log "pod status: ${state}"
      last_state="$state"
    fi
    case "$state" in
      *CrashLoopBackOff*|*ErrImagePull*|*ImagePullBackOff*)
        log "WARNING: felis-api pod hit error state (${state}); recent logs:"
        /usr/local/bin/k3s kubectl -n "$NAMESPACE" logs deploy/felis-api --all-containers --tail=20 2>/dev/null || true
        ;;
    esac
    sleep 3
  done
  log "felis-api did not become Ready in time; current pods:"
  /usr/local/bin/k3s kubectl -n "$NAMESPACE" get pods || true
  return 1
}

wait_for_api_ready

# report_lagging_workers names the workers whose k3s differs from this controller's, with the command that updates them.
report_lagging_workers() {
  local want lagging
  want="$(installed_k3s_version)"
  lagging="$(/usr/local/bin/k3s kubectl get nodes -l '!node-role.kubernetes.io/control-plane' \
    -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.status.nodeInfo.kubeletVersion}{"\n"}{end}' 2>/dev/null \
    | awk -v want="$want" 'NF == 2 && $2 != want { printf "%s%s (%s)", sep, $1, $2; sep = ", " }')"
  [ -n "$want" ] && [ -n "$lagging" ] || return 0
  log "WARNING: these workers run a different k3s than this controller (${want}): ${lagging}"
  log "  update each one by running on it: ${WORKER_INSTALL:-curl -fsSL https://raw.githubusercontent.com/${FELIS_REPO}/main/deploy/install.sh | sudo bash -s -- --worker}"
}

report_lagging_workers

# Run the nightly jobs once now: servers need the Java runtimes, and the panel starts with a backup and a version record.
for job in felis-build-tools felis-db-backup felis-update-check; do
  /usr/local/bin/k3s kubectl -n "$NAMESPACE" get cronjob "$job" >/dev/null 2>&1 || continue
  /usr/local/bin/k3s kubectl -n "$NAMESPACE" create job "${job}-install-$(date +%s)" --from="cronjob/${job}" >/dev/null \
    || log "WARNING: could not start ${job} now; it runs on its schedule."
done

log "generating one-time Web /setup link..."
/usr/local/bin/felis setup-link
report_public_ports

log "done. Useful commands:"
log "  sudo felis setup-link -new-link   # print a fresh one-time Web /setup link"
log "  sudo felis status                 # check control-plane pods & services"
log "  sudo felis logs                   # tail felis-api logs"
log "  sudo felis node token             # generate a worker join token"
