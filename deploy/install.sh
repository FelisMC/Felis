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
To install through a proxy, write `sudo https_proxy=http://<proxy>:<port> bash` in any of these commands. k3s and the downloads of server
software, mods and Java runtimes use it too and keep it until a later run names another one; `sudo https_proxy= bash` removes it.
--docker-mirror <URL|none> downloads the images of Docker Hub from that mirror, such as https://mirror.example.com. It goes with every one of
these commands, one host at a time, and stays in use until a later run names another one.

Worker (installs k3s-agent binary + felis CLI only; bind later with `sudo felis node join`):
  curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --worker
  ... | sudo bash -s -- --worker --version vX.Y.Z --cli-sha256 <sha256>
  ... | sudo bash -s -- --worker --dev
The options have to fit the controller; `sudo felis node token` prints the command for it. --dev is for a controller installed with --dev.
--cli-sha256 checks the felis CLI against the checksum `sudo felis node token` prints on the controller; it needs that controller's --version.
Rerunning the worker command on a joined worker updates its k3s; it stays joined.
Rerunning the controller command after a worker joins turns on multi-node mode.

Controller high availability (fresh installs; three or more controllers):
  first controller:   ... | sudo bash -s -- --ha
  another controller: ... | sudo bash -s -- --join-controller --server https://<controller-ip>:6443 --token-file <file> [--peer <controller-ip>]...
  Add --dev to both commands as long as the latest release has no controller high availability; v0.1.0 has none.
  The token file holds /var/lib/rancher/k3s/server/token from a controller; --peer names each other controller when firewalld or ufw runs,
  and on a worker (with --worker) each controller.
EOF
}

# main holds the rest of the script without indentation, so a download that breaks off runs none of it.
main() {
case ":$PATH:" in
  *:/usr/local/bin:*) ;;
  *) export PATH="/usr/local/bin:$PATH" ;;
esac
# kubectl and helm act on this host's k3s, whatever cluster the caller's shell names.
export KUBECONFIG=/etc/rancher/k3s/k3s.yaml
# Helm prefers these settings to KUBECONFIG.
unset ${!HELM_KUBE@}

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
DOCKER_MIRROR="${FELIS_DOCKER_MIRROR:-}"
REGISTRIES=/etc/rancher/k3s/registries.yaml
NO_SWAP="${FELIS_NO_SWAP:-false}"
NO_SWAP_MARK=/var/lib/felis/no-swap
SWAP_DIR=/var/lib/felis/swap
SWAP_FILE="${SWAP_DIR}/swapfile"
SWAP_UNIT=var-lib-felis-swap-swapfile.swap
SWAPPINESS_FILE=/etc/sysctl.d/99-zz-felis-swappiness.conf
LOCK_FILE=/run/felis-install.lock
# PORTS_OPENED lists the ports Felis opened in firewalld, one "<zone> <port>/<protocol>" per line, which an uninstall closes.
PORTS_OPENED=/var/lib/felis/firewalld-ports
# PORTS_OPEN_BEFORE is the record of earlier installers: the ports that were open in the default zone before Felis.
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
    --docker-mirror) DOCKER_MIRROR="${2:?--docker-mirror requires an address such as https://mirror.example.com, or none}"; shift 2 ;;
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

# warn_both prints a warning in English ($1) and Chinese ($2).
warn_both() {
  log "警告：$2"
  log "WARNING: $1"
}

# die_both stops with a message in English ($1) and Chinese ($2).
die_both() {
  printf '[felis] 错误：%s\n' "$2" >&2
  die "$1"
}

# proxy_setting prints the proxy variable $1, spelled in small or in capital letters, and fails when this run has none.
proxy_setting() {
  local upper="${1^^}"
  if [ -n "${!1+set}" ]; then
    printf '%s\n' "${!1}"
  elif [ -n "${!upper+set}" ]; then
    printf '%s\n' "${!upper}"
  else
    return 1
  fi
}

# shown_proxy prints the proxy $1 without its user name and password.
shown_proxy() {
  local scheme="" rest="${1#*://}"
  [ "$rest" = "$1" ] || scheme="${1%%://*}://"
  printf '%s\n' "${scheme}${rest##*@}"
}

is_loopback_proxy() {
  local host='^([A-Za-z0-9]+://)?([^/]*@)?(localhost|127\.[0-9.]+|0\.0\.0\.0|\[::1?\])(:|/|$)'
  [[ "$1" =~ $host ]]
}

# saved_proxy prints the proxy an earlier run gave to the k3s service on this host.
saved_proxy() {
  { cat /etc/systemd/system/k3s.service.env /etc/systemd/system/k3s-agent.service.env 2>/dev/null || true; } \
    | sed -n "s/^\(containerd_\)\{0,1\}https_proxy=[\"']\{0,1\}\([^\"']*\).*/\2/Ip" | tail -n 1
}

# announce_proxy tells which proxy the installer, k3s and the Pods that download software use.
announce_proxy() {
  local proxy="$PROXY" users_zh="k3s " users_en="k3s"
  [ "$PROXY_GIVEN" = "true" ] || proxy="$(saved_proxy)"
  [ "$PROXY_GIVEN" = "true" ] || [ -n "$proxy" ] || return 0
  if [ "$MODE" = "controller" ] && ! is_loopback_proxy "$proxy"; then
    users_zh="k3s 以及服务端软件、模组与 Java 运行环境的下载"
    users_en="k3s and the downloads of server software, mods and Java runtimes"
  fi
  if [ "$PROXY_GIVEN" = "false" ]; then
    log "本次运行未指定代理，安装器直接下载；${users_zh}继续使用先前设置的代理 $(shown_proxy "$proxy")。"
    log "this run names no proxy, so the installer downloads directly; the proxy set earlier, $(shown_proxy "$proxy"), stays in use for ${users_en}."
  elif [ -z "$proxy" ]; then
    log "安装器直接下载；${users_zh}不再使用代理。"
    log "downloading without a proxy; ${users_en} stop using one as well."
  else
    log "安装器通过代理 $(shown_proxy "$proxy") 下载；${users_zh}也使用该代理，直至后续运行指定其他代理。"
    log "downloading through the proxy $(shown_proxy "$proxy"); it stays in use for ${users_en} until a later run names another one."
  fi
  if [ "$MODE" = "controller" ] && is_loopback_proxy "$proxy"; then
    warn_both "Pods cannot reach a proxy on a loopback address, so server software, mods and Java runtimes are downloaded without a proxy. To download them through one, let the proxy listen on this host's network address and name that address, such as https_proxy=http://192.168.1.10:7890" \
      "集群内的 Pod 无法访问回环地址上的代理，因此服务端软件、模组与 Java 运行环境不经代理下载。需要经代理下载时，请让代理监听本机的网络地址，并在 https_proxy 中填写该地址，例如 https_proxy=http://192.168.1.10:7890"
  fi
}

download() {
  curl -fsSL --connect-timeout 20 --speed-limit 1024 --speed-time 60 --retry 5 --retry-connrefused "$@"
}

# download_large shows a progress bar when the installer runs in a terminal.
download_large() {
  [ -t 2 ] || { download "$@"; return; }
  curl -fL --progress-bar --connect-timeout 20 --speed-limit 1024 --speed-time 60 --retry 5 --retry-connrefused "$@"
}

# finish removes the work directory and says how to go on after a failure.
finish() {
  local status=$?
  rm -rf "$WORK_DIR"
  [ "$status" -ne 0 ] || return 0
  {
    printf '\n[felis] 安装没有完成。按上面的提示处理后，重新运行同一条命令即可继续。\n'
    printf '[felis] 各项提示的处理方法：https://docs.felismc.com/operations/troubleshooting#installer-stops\n'
    printf '[felis] The installation did not finish. Solve the problem shown above, then run the same command again.\n'
    printf '[felis] What each message means: https://docs.felismc.com/en/operations/troubleshooting#installer-stops\n'
  } >&2
}

WORK_DIR="$(mktemp -d)"
trap finish EXIT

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

for name in https_proxy http_proxy; do
  value="$(proxy_setting "$name")" || continue
  value="${value#*://}"
  [[ "${value%/}" != *[\"\'\\/?#[:space:][:cntrl:]]* ]] \
    || die_both "${name} is not a proxy address such as http://<address>:<port>; write special characters of a user name or password in percent-encoding, such as %23 for #" \
      "${name} 的代理地址无效，应形如 http://<地址>:<端口>；用户名与密码中的特殊字符须使用百分号编码，例如 # 写作 %23"
done
[[ "$(proxy_setting no_proxy)" != *[\"\'\\[:cntrl:]]* ]] \
  || die_both "no_proxy holds a quotation mark, a backslash or a control character" "no_proxy 含有引号、反斜杠或控制字符"
# PROXY_GIVEN tells an https_proxy that is empty, which removes the proxy, from none at all.
PROXY=""
PROXY_GIVEN=false
if PROXY="$(proxy_setting https_proxy)"; then
  PROXY_GIVEN=true
fi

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
if [ -n "$DOCKER_MIRROR" ] && [ "$DOCKER_MIRROR" != "none" ]; then
  [[ "$DOCKER_MIRROR" == *://* ]] || DOCKER_MIRROR="https://${DOCKER_MIRROR}"
  DOCKER_MIRROR="${DOCKER_MIRROR%/}"
  [[ "$DOCKER_MIRROR" =~ ^https?://([A-Za-z0-9.-]+|\[[0-9A-Fa-f:]+\])(:[0-9]+)?$ ]] \
    || die_both "--docker-mirror ${DOCKER_MIRROR} is not an address such as https://mirror.example.com, without a path, or none" \
      "--docker-mirror 的地址 ${DOCKER_MIRROR} 无效，应形如 https://mirror.example.com，不含路径，或填写 none"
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
  url="$(download -m 30 --retry 1 -I -o /dev/null -w '%{url_effective}' "https://github.com/${FELIS_REPO}/releases/latest")" \
    || die "could not read the latest release of ${FELIS_REPO} from github.com; check that this host reaches github.com, then rerun"
  tag="${url##*/}"
  is_valid_semver_tag "$tag" || die "no stable Felis release found for ${FELIS_REPO}; pass --version vX.Y.Z or --dev"
  printf '%s\n' "$tag"
}

# ha_installed succeeds on a controller this installer put on embedded etcd; a k3s the user started that way stays as it is.
ha_installed() {
  [ -d "$K3S_ETCD_DIR" ] && [ -f "$HA_CONFIG" ]
}

PHASE=0
PHASES=5
if [ "$MODE" = "worker" ]; then
  PHASES=4
elif [ -n "$HA_MODE" ] || ha_installed; then
  PHASES=6
fi

# phase prints the heading of the next numbered step, named $1 in Chinese and $2 in English.
phase() {
  PHASE=$(( PHASE + 1 ))
  printf '\n[%d/%d] %s / %s\n' "$PHASE" "$PHASES" "$1" "$2"
}

printf '%s / %s\n' "网络较快时，单台主机的首次安装约需 3 分钟；网络较慢时需要更长时间。" \
  "With a fast connection, a first installation on a single host takes about 3 minutes; a slow connection takes longer."
phase "检查主机与所需工具" "Checking this host and the required tools"
announce_proxy

if [ -z "$CHANNEL" ]; then
  log "looking up the latest release of ${FELIS_REPO}..."
  CHANNEL="$(resolve_latest_release_tag)" || exit 1
  log "the stable channel is ${CHANNEL}"
fi

# Controllers of a highly available cluster reach each other on the k3s API, etcd, the kubelet and Flannel VXLAN.
CONTROLLER_PEER_PORTS=(6443/tcp 2379-2380/tcp 10250/tcp 8472/udp)
# Controllers reach a worker on Flannel VXLAN and the kubelet, from which metrics-server reads the use of CPU and memory.
WORKER_PEER_PORTS=(8472/udp 10250/tcp)

# firewall_add applies permanent firewalld --add-* options that are not in place yet.
firewall_add() {
  firewall-cmd --permanent "${@/--add-/--query-}" >/dev/null 2>&1 || firewall-cmd --permanent "$@" >/dev/null
}

# zone_towards prints the firewalld zone of the interface that leads to the address or CIDR $1, or to the internet without one.
zone_towards() {
  local target="${1:-1.1.1.1}" dev zone=""
  dev="$({ ip route get "${target%/*}" 2>/dev/null || true; } | awk 'NR == 1 { for (i = 1; i < NF; i++) if ($i == "dev") print $(i + 1) }')"
  [ -z "$dev" ] || zone="$(firewall-cmd --get-zone-of-interface="$dev" 2>/dev/null)" || zone=""
  printf '%s\n' "${zone:-$(firewall-cmd --get-default-zone)}"
}

# allow_from opens each port/protocol pair after the first argument to that address or CIDR.
allow_from() {
  local addr="$1" family=ipv4 zone spec
  if ! firewalld_active; then
    open_in_ufw "$(peer_rules "$@")"
    return 0
  fi
  shift
  [[ "$addr" != *:* ]] || family=ipv6
  zone="$(zone_towards "$addr")"
  for spec in "$@"; do
    firewall_add --zone="$zone" --add-rich-rule="rule family=\"${family}\" source address=\"${addr}\" port port=\"${spec%/*}\" protocol=\"${spec#*/}\" accept"
  done
}

firewalld_active() {
  command -v firewall-cmd >/dev/null 2>&1 && systemctl is-active --quiet firewalld 2>/dev/null
}

ufw_active() {
  command -v ufw >/dev/null 2>&1 && [[ "$(LC_ALL=C ufw status 2>/dev/null || true)" == "Status: active"* ]]
}

# ufw_has succeeds when ufw has the rule $1, whatever its comment says.
ufw_has() {
  ufw show added 2>/dev/null | grep -Ex "ufw $1( comment '.*')?" >/dev/null
}

# ufw_add adds the rule $1 with the comment by which an uninstall finds it.
ufw_add() {
  # shellcheck disable=SC2086 # ufw takes each word of a rule as an argument.
  ufw $1 comment Felis </dev/null >/dev/null
}

# peer_rules prints, in the words of ufw, what admits the address or CIDR $1 to each port/protocol pair after it.
peer_rules() {
  local addr="$1" spec port
  shift
  for spec in "$@"; do
    port="${spec%/*}"
    printf 'allow from %s to any port %s proto %s\n' "$addr" "${port/-/:}" "${spec#*/}"
  done
}

# nftables_filters succeeds when an input chain of nftables drops or rejects whatever its rules do not accept.
nftables_filters() {
  { nft list ruleset 2>/dev/null || true; } | awk '
    /hook input/ { input = 1 }
    /^[[:space:]]*}/ { input = 0 }
    input && (/policy drop/ || /^[[:space:]]*(counter (packets [0-9]+ bytes [0-9]+ )?)?(drop|reject)/) { found = 1 }
    END { exit !found }'
}

# host_firewall names the firewall that filters connections to this host.
host_firewall() {
  if firewalld_active; then
    printf 'firewalld\n'
  elif ufw_active && ! grep -q '^Default: allow (incoming)' <<< "$(LC_ALL=C ufw status verbose 2>/dev/null || true)"; then
    printf 'ufw\n'
  elif { iptables -S INPUT 2>/dev/null || true; } | grep -E '^(-P INPUT DROP|-A INPUT -j (DROP|REJECT))' >/dev/null || nftables_filters; then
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

# panel_port prints the node port the panel is served on, or the chart's default before Felis is installed.
panel_port() {
  local port
  port="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get service felis-api -o jsonpath='{.spec.ports[0].nodePort}' --request-timeout=10s 2>/dev/null || true)"
  printf '%s\n' "${port:-30443}"
}

# game_port prints the port players connect to, or the chart's default before Felis is installed; the proxy is a DaemonSet under high availability.
game_port() {
  local port
  port="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get deployments,daemonsets -l app.kubernetes.io/name=felis,app.kubernetes.io/component=velocity \
    -o jsonpath='{.items[*].spec.template.spec.containers[*].ports[*].hostPort}' --request-timeout=10s 2>/dev/null || true)"
  port="${port%% *}"
  printf '%s\n' "${port:-25565}"
}

# firewall_rules prints what the firewall of this host must admit, in the words of ufw; blocked Pod ranges keep felis-api from becoming Ready.
firewall_rules() {
  if [ "$MODE" = "controller" ]; then
    [ "$(panel_access)" != "direct" ] || printf 'allow %s/tcp\n' "$(panel_port)"
    printf 'allow %s/tcp\n' "$(game_port)"
  fi
  printf 'allow from 10.42.0.0/16\nallow from 10.43.0.0/16\n'
}

# ufw_missing prints the rules in $1 that ufw lacks; a wider rule, one for the Pod interface or the administrator's own rule for the port counts as well.
ufw_missing() {
  local status rule port settled
  status="$(LC_ALL=C ufw status verbose 2>/dev/null || true)"
  while read -r rule; do
    port="${rule#allow }"
    case "$rule" in
      "allow from "*" to "*) settled='^Anywhere +ALLOW( IN)? +Anywhere' ;;
      "allow from "*) settled="^Anywhere +ALLOW( IN)? +(${rule#allow from }|10\.0\.0\.0/8|Anywhere)|^Anywhere on cni0 +ALLOW" ;;
      *) settled="^${port%/tcp}(/tcp)? +(ALLOW|LIMIT|DENY|REJECT)( IN)? +Anywhere" ;;
    esac
    ufw_has "$rule" || grep -Eq "$settled" <<< "$status" || printf '%s\n' "$rule"
  done <<< "$1"
}

# open_in_ufw adds the rules in $1 that ufw lacks, and names each one.
open_in_ufw() {
  local rules rule
  rules="$(ufw_missing "$1")"
  [ -n "$rules" ] || return 0
  while read -r rule; do
    ufw_add "$rule" || die_both "ufw did not accept this rule; see its error above: ${rule}" "ufw 未接受以下规则，错误信息见上方：${rule}"
    log "已添加 ufw 规则 / added a rule to ufw: ${rule}"
  done <<< "$rules"
}

# warn_firewall names what a firewall the installer does not manage must still admit.
warn_firewall() {
  [ "$(host_firewall)" = "filtered" ] || return 0
  warn_both "the iptables or nftables rules of this host reject connections they do not name, and the installer does not change them; add rules that:" \
    "本机的 iptables 或 nftables 规则拒绝未列明的连接，安装器不修改这些规则。请添加以下放行规则："
  firewall_rules | sed 's/^/  /'
}

# explain_firewall tells which ports to open where the installer does not manage the firewall.
explain_firewall() {
  warn_firewall
  if [ "$MODE" = "worker" ]; then
    log "open 8472/udp and 10250/tcp on this worker to your controllers only and keep both closed to the internet."
    return 0
  fi
  log "For multi-node only: open 6443/tcp and 8472/udp to your workers only and keep both closed to the internet."
  [ -z "$HA_MODE" ] || log "WARNING: open 6443/tcp, 2379-2380/tcp, 10250/tcp and 8472/udp between the controllers only."
}

# report_public_ports names what a cloud security group or router in front of this host must admit.
report_public_ports() {
  local game panel
  game="$(game_port)"
  panel="$(panel_port)"
  case "$(panel_access)" in
    tunnel)
      log "请对公网开放：${game}/tcp（游戏）。面板通过 Cloudflare Tunnel 访问，无需开放端口。"
      log "open to the internet: ${game}/tcp (game); the panel is served through Cloudflare Tunnel and needs no open port."
      ;;
    proxy)
      log "请对公网开放：${game}/tcp（游戏），以及反向代理的 80/tcp 与 443/tcp；${panel}/tcp 只允许反向代理访问。"
      log "open to the internet: ${game}/tcp (game), and 80/tcp and 443/tcp on the reverse proxy; let only the proxy reach ${panel}/tcp."
      ;;
    *)
      log "请在云服务商的安全组以及主机外部的防火墙中，对公网开放：${game}/tcp（游戏）与 ${panel}/tcp（面板）。"
      log "open to the internet, in the cloud provider's security group and any firewall in front of this host: ${game}/tcp (game) and ${panel}/tcp (panel)."
      if ha_installed; then
        log "只有运行面板的主控响应 ${panel}/tcp；需要固定的面板地址时，请在所有主控前部署带健康检查的负载均衡。"
        log "only the controller that runs the panel answers on ${panel}/tcp; for a fixed panel address, put a load balancer with a health check in front of all controllers."
      fi
      ;;
  esac
  log "服务器使用额外端口时，还须开放面板显示的端口（30000-32767）。"
  log "servers with extra ports also need the ports the panel shows (30000-32767)."
}

# start_port_record creates PORTS_OPENED with the ports an earlier installer opened, which it did in the default zone.
start_port_record() {
  local zone port
  [ ! -e "$PORTS_OPENED" ] || return 0
  mkdir -p "${PORTS_OPENED%/*}"
  : > "${PORTS_OPENED}.new"
  if [ -e "$PORTS_OPEN_BEFORE" ] || [ -e /usr/local/bin/felis ]; then
    zone="$(firewall-cmd --get-default-zone)"
    for port in 30443/tcp 25565/tcp; do
      ! grep -qsxF "$port" "$PORTS_OPEN_BEFORE" || continue
      ! firewall-cmd --permanent --zone="$zone" --query-port="$port" >/dev/null 2>&1 || printf '%s %s\n' "$zone" "$port" >> "${PORTS_OPENED}.new"
    done
  fi
  mv "${PORTS_OPENED}.new" "$PORTS_OPENED"
}

# open_port opens port $2 in the firewalld zone $1 and records it, unless it is open there already.
open_port() {
  local zone="$1" port="$2"
  ! firewall-cmd --permanent --zone="$zone" --query-port="$port" >/dev/null 2>&1 || return 0
  grep -qxF "${zone} ${port}" "$PORTS_OPENED" || printf '%s %s\n' "$zone" "$port" >> "$PORTS_OPENED"
  firewall-cmd --permanent --zone="$zone" --add-port="$port" >/dev/null
}

# open_in_firewalld opens the panel, the game port and the networks k3s uses.
open_in_firewalld() {
  local zone
  log "configuring firewalld for k3s overlay..."
  if [ "$MODE" = "controller" ]; then
    start_port_record
    zone="$(zone_towards)"
    [ "$(panel_access)" != "direct" ] || open_port "$zone" "$(panel_port)/tcp"
    open_port "$zone" "$(game_port)/tcp"
  fi
  firewall_add --zone=trusted --add-source=10.42.0.0/16
  firewall_add --zone=trusted --add-source=10.43.0.0/16
}

# joined_controller prints the address of the controller that this host joins, if there is one.
joined_controller() {
  { cat /etc/rancher/k3s/config.yaml.d/*.yaml 2>/dev/null || true; } | sed -n 's|^server: *"https://\(.*\):[0-9]*"$|\1|p' | tr -d '[]'
}

# firewall_peers prints the address or CIDR of each controller to which this host opens the ports between nodes.
firewall_peers() {
  local name
  printf '%s\n' "${HA_PEERS[@]+"${HA_PEERS[@]}"}"
  [ "$MODE" = "worker" ] || return 0
  name="$(joined_controller)"
  [ -z "$name" ] || { getent ahosts "$name" || true; } | awk '{ print $1 }'
}

configure_host_firewall() {
  local firewall peer peer_ports=("${WORKER_PEER_PORTS[@]}")
  firewall="$(host_firewall)"
  case "$firewall" in
    firewalld) open_in_firewalld ;;
    ufw) open_in_ufw "$(firewall_rules)" ;;
    *)
      explain_firewall
      return 0
      ;;
  esac
  [ "$MODE" = "worker" ] || peer_ports=("${CONTROLLER_PEER_PORTS[@]}")
  while read -r peer; do
    allow_from "$peer" "${peer_ports[@]}"
  done < <(firewall_peers | awk 'NF && !seen[$0]++')
  [ "$firewall" = "ufw" ] || firewall-cmd --reload >/dev/null || die "firewalld could not load its new rules; see the firewall-cmd error above"
  if [ "$MODE" = "controller" ]; then
    log "k3s API (6443/tcp) and VXLAN (8472/udp) remain closed publicly; run 'sudo felis node allow-peer <worker-ip>' before joining a remote worker."
  else
    log "VXLAN (8472/udp) and the kubelet (10250/tcp) remain closed publicly; 'felis node join' opens them to the controller."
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
  if [ -d /sys/fs/cgroup/system.slice ] && [ ! -e /sys/fs/cgroup/system.slice/memory.reclaim ]; then
    log "WARNING: this kernel ($(uname -r)) cannot move a server's memory to swap, so idle servers stop instead of hibernating. Linux 5.19 or later can."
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

$(declare -f zone_towards firewalld_active ufw_active ufw_has ufw_add peer_rules)
EOF
  cat >> /usr/local/bin/felis <<'EOF'

KUBECTL="/usr/local/bin/k3s kubectl"
if [ -r /etc/rancher/k3s/k3s.yaml ]; then
  export KUBECONFIG=/etc/rancher/k3s/k3s.yaml
fi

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
  local nodes names="|" n
  nodes="$($KUBECTL get nodes -o jsonpath='{.items[*].metadata.name}')" || return 1
  for n in $nodes; do
    names="${names}${n}|"
  done
  printf '%s\n' "$names"
}

# start_token_reaper revokes join token $1 once as many workers outside the list $3 are Ready as join tokens are open, or at the time $2.
start_token_reaper() {
  local tok_id="$1" deadline="$2" existing="$3"
  local jp='{range .items[*]}{.metadata.name} {.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}'
  local script='
    tok_id="$1"; deadline="$2"; existing="$3"; jp="$4"; join_token="$5"
    while [ "$(date +%s)" -le "$deadline" ]; do
      sleep 2
      descriptions="$(/usr/local/bin/k3s kubectl -n kube-system get secrets --field-selector type=bootstrap.kubernetes.io/token -o "jsonpath={.items[*].data.description}" 2>/dev/null)" || continue
      open=0
      for description in $descriptions; do
        [ "$description" != "$join_token" ] || open=$((open + 1))
      done
      joined=0
      while IFS=" " read -r name ready; do
        [ "$ready" = "True" ] || continue
        case "$existing" in
          *"|${name}|"*) continue ;;
        esac
        joined=$((joined + 1))
      done < <(/usr/local/bin/k3s kubectl get nodes -l "!node-role.kubernetes.io/control-plane" -o "jsonpath=${jp}" 2>/dev/null || true)
      [ "$joined" -eq 0 ] || [ "$joined" -lt "$open" ] || break
    done
    /usr/local/bin/k3s token delete "$tok_id" >/dev/null 2>&1 || true
  '
  # systemd expands ${name} in the arguments of a transient service, and $$ stands for a plain dollar sign.
  script="${script//\$/\$\$}"
  systemd-run --quiet --no-block --unit="felis-token-reap-${tok_id}" /usr/bin/env bash -c "$script" _ "$tok_id" "$deadline" "$existing" "$jp" "$(printf 'felis-worker-join' | base64)" >/dev/null 2>&1 || true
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
      --ttl=*)
        ttl="${1#*=}"
        shift
        ;;
      --out=*)
        out_file="${1#*=}"
        shift
        ;;
      -h|-help|--help)
        printf 'Usage: felis node token [ttl] [--ttl dur] [--out file] | list | revoke <id>\n'
        exit 0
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
    printf 'felis node token: cannot create %s: it already exists (delete the file of an earlier token first), or its folder does not\n' "$out_file" >&2
    exit 1
  fi

  local existing_nodes tok tok_short tok_id deadline
  if ! existing_nodes="$(snapshot_node_names)" \
    || ! tok="$(/usr/local/bin/k3s token create --ttl "${ttl_secs}s" --description "felis-worker-join")"; then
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
    printf 'Join token written to %s (ID %s, expires in %ss).\n' "$out_file" "$tok_id" "$ttl_secs" >&2
  else
    printf '%s\n' "$tok"
    printf 'Join token created (ID %s, expires in %ss).\n' "$tok_id" "$ttl_secs" >&2
  fi
  printf 'It is for one worker: it is revoked once as many new workers are Ready as join tokens are open.\n' >&2
  if [ -n "$WORKER_INSTALL" ]; then
    printf 'On the worker, install the software with this command, so that its version fits this controller:\n  %s\n' "$WORKER_INSTALL" >&2
  fi
  printf 'On the worker, pass the token by file or stdin (avoid --token in argv):\n' >&2
  printf '  sudo felis node join --server https://<controller-ip>:6443 --token-file /path/to/token\n' >&2
  printf '  sudo felis node join --server https://<controller-ip>:6443 --token-file -\n' >&2
  local rerun="${WORKER_INSTALL/ --worker/}"
  rerun="${rerun%% --cli-sha256 *}"
  printf 'Once the worker has joined, run the install command again on this controller:\n  %s\n' \
    "${rerun:-the one it was installed with, including --dev or --version}" >&2
  printf 'Then approve the worker in the panel under Platform settings -> Distributed -> Cluster nodes.\n' >&2
  [ -z "$out_file" ] || printf 'Last, delete the token file on both machines.\n' >&2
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

# change_firewalld_peer allows or revokes, as $1 says, the port/protocol pairs after the address $4 of family $3 in the zone $2.
change_firewalld_peer() {
  local action="$1" zone="$2" family="$3" peer="$4" spec rule
  shift 4
  for spec in "$@"; do
    rule="rule family=\"${family}\" source address=\"${peer}\" port port=\"${spec%/*}\" protocol=\"${spec#*/}\" accept"
    if [[ "$action" == allow-* ]]; then
      firewall-cmd --permanent --zone="$zone" --query-rich-rule="$rule" >/dev/null 2>&1 || firewall-cmd --permanent --zone="$zone" --add-rich-rule="$rule" >/dev/null
    elif firewall-cmd --permanent --zone="$zone" --query-rich-rule="$rule" >/dev/null 2>&1; then
      firewall-cmd --permanent --zone="$zone" --remove-rich-rule="$rule" >/dev/null
    fi
  done
}

# change_ufw_peer allows or revokes, as $1 says, the port/protocol pairs after the address $2.
change_ufw_peer() {
  local action="$1" rule
  shift
  while read -r rule; do
    if [[ "$action" == allow-* ]]; then
      ufw_has "$rule" || ufw_add "$rule"
    elif ufw_has "$rule"; then
      # shellcheck disable=SC2086 # ufw takes each word of a rule as an argument.
      ufw delete $rule </dev/null >/dev/null
    fi
  done < <(peer_rules "$@")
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
  local specs=(6443/tcp 8472/udp) ports='k3s API (6443/tcp) and Flannel VXLAN (8472/udp)' place=ufw zones zone
  case "$action" in
    allow-controller|revoke-controller)
      specs+=(2379-2380/tcp 10250/tcp)
      ports='k3s API (6443/tcp), etcd (2379-2380/tcp), kubelet (10250/tcp) and Flannel VXLAN (8472/udp)'
      ;;
  esac
  if firewalld_active; then
    zones="$(zone_towards "$peer")"
    place="the firewalld zone ${zones}"
    [[ "$action" == allow-* ]] || zones="$(firewall-cmd --permanent --get-zones)"
    for zone in $zones; do
      change_firewalld_peer "$action" "$zone" "$family" "$peer" "${specs[@]}"
    done
    firewall-cmd --reload >/dev/null
  elif ufw_active; then
    change_ufw_peer "$action" "$peer" "${specs[@]}"
  else
    printf 'felis node %s: neither firewalld nor ufw is active; if another firewall filters this host, configure %s for %s in it\n' "$action" "$ports" "$peer" >&2
    exit 1
  fi
  if [[ "$action" == allow-* ]]; then
    printf 'Allowed %s from %s in %s\n' "$ports" "$peer" "$place"
  else
    printf 'Revoked %s access from %s\n' "$ports" "$peer"
  fi
}

# Evicted pods stay listed after their Deployment is scaled to zero.
UNFINISHED_PODS='status.phase!=Failed,status.phase!=Succeeded'

# run_db_job runs the database backup Job's pod with the changes $2 under the name $1, shows its log, and fails unless it succeeds within $3 seconds.
run_db_job() {
  local name="$1" pod="$2" deadline database manifest state=""
  deadline=$(( $(date +%s) + $3 ))
  database="$($KUBECTL -n "$NS" get pods -l 'app.kubernetes.io/name=felis,app.kubernetes.io/component=postgres' --field-selector="$UNFINISHED_PODS" \
    -o 'jsonpath={.items[*].spec.nodeName}')" || return 1
  # Under controller high availability the pod must share the database's node, and a stopped database has none.
  [ -n "$database" ] || pod="{\"affinity\":{\"podAffinity\":null},${pod#\{}"
  manifest="$($KUBECTL -n "$NS" create job "$name" --from=cronjob/felis-db-backup --dry-run=client -o json \
    | $KUBECTL patch --local -f - -o json -p "{\"spec\":{\"backoffLimit\":0,\"template\":{\"spec\":${pod}}}}")" || return 1
  $KUBECTL -n "$NS" create -f - <<< "$manifest" >/dev/null || return 1
  while [ -z "$state" ] && [ "$(date +%s)" -lt "$deadline" ]; do
    sleep 2
    state="$($KUBECTL -n "$NS" get job "$name" -o 'jsonpath={.status.conditions[?(@.status=="True")].type}' 2>/dev/null || true)"
  done
  $KUBECTL -n "$NS" logs "job/${name}" -c db-backup --tail=-1 || true
  case "$state" in
    *Complete*|*SuccessCriteriaMet*)
      return 0
      ;;
    "")
      printf 'felis db recover: the Job %s did not finish in time and is removed\n' "$name" >&2
      $KUBECTL -n "$NS" get pods -l "job-name=${name}" -o wide >&2 || true
      $KUBECTL -n "$NS" delete job "$name" --cascade=foreground --timeout=2m >/dev/null || true
      ;;
  esac
  return 1
}

# wait_stopped waits until every pod of felis-api, felis-operator and felis-postgres has ended.
wait_stopped() {
  local deadline left
  deadline=$(( $(date +%s) + 300 ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if left="$($KUBECTL -n "$NS" get pods -l 'app.kubernetes.io/name=felis,app.kubernetes.io/component in (api,operator,postgres)' \
      --field-selector="$UNFINISHED_PODS" -o name)" && [ -z "$left" ]; then
      return 0
    fi
    sleep 2
  done
  printf 'felis db recover: still running after 5 minutes: %s\n' "$left" >&2
  return 1
}

# start_deployment scales $1 to one replica and waits $2 seconds for it to be ready.
start_deployment() {
  local deadline
  $KUBECTL -n "$NS" scale deployment "$1" --replicas=1 >/dev/null || return 1
  deadline=$(( $(date +%s) + $2 ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if [ "$($KUBECTL -n "$NS" get deployment "$1" -o 'jsonpath={.status.readyReplicas}' 2>/dev/null || true)" = 1 ]; then
      return 0
    fi
    sleep 3
  done
  printf 'felis db recover: %s is not ready; see: sudo k3s kubectl -n %s describe pod -l app.kubernetes.io/component=%s\n' "$1" "$NS" "${1#felis-}" >&2
  return 1
}

explain_db_recover() {
  cat <<'STEPS'
felis db recover replaces a damaged platform database with a backup of this installation:
  1. it checks the backup, while everything goes on running
  2. it stops felis-api, felis-operator and felis-postgres; running game servers go on
  3. it keeps the damaged files on the database volume, as pgdata-damaged-<time>
  4. it restores the backup into a new database and starts the platform again
What the platform recorded after the backup is lost, such as accounts, settings and the
list of newer world backups. Worlds stay as they are.
STEPS
}

recovery_unfinished() {
  printf '\nfelis db recover: not finished, and the platform is stopped. Run the command again, with this backup or another one.\n' >&2
  if [ -n "$recovery_aside" ]; then
    printf 'Leave the platform stopped until the command succeeds; it has no usable database before that.\n' >&2
    printf 'The damaged files are in %s on the volume felis-postgres-data, or still in pgdata if moving them failed.\n' "$recovery_aside" >&2
    return 0
  fi
  printf 'Unless an earlier run already moved the damaged files away, the platform also starts on the database as it is now:\n  sudo k3s kubectl -n %s scale deployment felis-postgres felis-api felis-operator --replicas=1\n' "$NS" >&2
}

recover_database() {
  local bundle="" confirmed=0 stamp aside
  while [ $# -gt 0 ]; do
    case "$1" in
      -yes|--yes) confirmed=1 ;;
      -h|-help|--help)
        explain_db_recover
        return 0
        ;;
      *)
        if [ -n "$bundle" ] || [[ ! "$1" =~ ^felis-db-[0-9]{8}T[0-9]{6}Z-[a-z0-9-]+\.tar$ ]]; then
          printf 'felis db recover: %q is not the name of one database backup (usage: felis db recover [-yes] [<backup>])\n' "$1" >&2
          return 2
        fi
        bundle="$1"
        ;;
    esac
    shift
  done
  if ! $KUBECTL -n "$NS" get cronjob felis-db-backup -o name >/dev/null; then
    printf 'felis db recover: this needs the CronJob felis-db-backup, which holds the database backups\n' >&2
    return 1
  fi
  stamp="$(date -u +%Y%m%dt%H%M%Sz)"
  if [ -z "$bundle" ] || [ "$confirmed" = 0 ]; then
    explain_db_recover
    printf '\nDatabase backups of this installation, newest first:\n'
    run_db_job "felis-db-recover-list-${stamp}" '{"containers":[{"name":"db-backup","args":["db","list","-dir","/var/backups/felis"]}]}' 600 || return 1
    printf '\nTo go on: sudo felis db recover -yes %s\n' "${bundle:-<backup>}"
    return 0
  fi

  printf 'Checking %s\n' "$bundle"
  run_db_job "felis-db-recover-check-${stamp}" "{\"containers\":[{\"name\":\"db-backup\",\"args\":[\"db\",\"verify\",\"-dir\",\"/var/backups/felis\",\"-restorable\",\"${bundle}\"]}]}" 1800 || return 1

  recovery_aside=""
  trap recovery_unfinished EXIT
  printf 'Stopping felis-api, felis-operator and felis-postgres\n'
  $KUBECTL -n "$NS" scale deployment felis-api felis-operator felis-postgres --replicas=0 >/dev/null || return 1
  wait_stopped || return 1

  aside="pgdata-damaged-${stamp}"
  printf 'Keeping the damaged files\n'
  recovery_aside="$aside"
  run_db_job "felis-db-recover-aside-${stamp}" "{\"securityContext\":{\"runAsUser\":999,\"runAsGroup\":999,\"fsGroup\":999},\"containers\":[{\"name\":\"db-backup\",\"command\":[\"/bin/sh\",\"-c\"],\"args\":[\"cd /var/backups/felis || exit 1; [ -e pgdata ] || exit 0; mv pgdata ${aside} && echo The damaged files are in ${aside} on the volume felis-postgres-data\"]}],\"volumes\":[{\"name\":\"backups\",\"persistentVolumeClaim\":{\"claimName\":\"felis-postgres-data\"}}]}" 900 || return 1

  printf 'Creating a new database\n'
  start_deployment felis-postgres 900 || return 1
  printf 'Restoring %s\n' "$bundle"
  run_db_job "felis-db-recover-restore-${stamp}" "{\"containers\":[{\"name\":\"db-backup\",\"args\":[\"db\",\"restore\",\"-config\",\"/etc/felis/felis.toml\",\"-dir\",\"/var/backups/felis\",\"-recover\",\"-yes\",\"${bundle}\"]}]}" 5400 || return 1
  recovery_aside=""

  printf 'Starting the platform\n'
  $KUBECTL -n "$NS" scale deployment felis-operator --replicas=1 >/dev/null || return 1
  trap - EXIT
  start_deployment felis-api 900 || return 1
  printf 'The platform runs on %s again. Sign in and check the servers; all sessions were ended.\n' "$bundle"
}

# explain_cluster_error names the usual reason after kubectl failed to reach the cluster.
explain_cluster_error() {
  systemctl is-active --quiet k3s \
    || printf 'k3s is not running or still starting. See: sudo systemctl status k3s; start it with: sudo systemctl start k3s\n' >&2
}

# require_api_running stops when no felis-api container runs; one that is not Ready still takes commands.
require_api_running() {
  local running
  running="$($KUBECTL -n "$NS" get pods -l app.kubernetes.io/component=api \
    -o 'jsonpath={.items[*].status.containerStatuses[?(@.name=="api")].state.running.startedAt}')" || { explain_cluster_error; exit 1; }
  [ -z "$running" ] || return 0
  cat >&2 <<'NOTICE'
felis: the panel service (felis-api) is not running, so this command cannot run now.
See which component is down with: sudo felis status
Then read its log, such as: sudo felis logs api, or: sudo felis logs postgres
Steps: https://docs.felismc.com/en/operations/troubleshooting#services-down
NOTICE
  exit 1
}

node_usage() {
  cat <<'USAGE'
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
                                 Take an offline worker out of service; its user servers stay bound to it until Fail over in the panel
USAGE
}

case "${1:-}" in
  ""|-h|--help|help)
    cat <<'USAGE'
felis — Felis control-plane CLI

Run every command with sudo.

Usage:
  felis setup-link [-new-link]   Generate or regenerate one-time Web /setup link
  felis setup-link -proxy-settings
                                 Show the settings for a Velocity proxy on another host
  felis status                   Show control-plane pods, services, cronjobs and the state of each server
  felis doctor                   Run every health check and show where to look next
  felis logs [api|operator|postgres|velocity|artifacts|registry]
                                 Tail control-plane logs (default: api); a game server's log is on its Console tab in the panel
  felis update                   Check for a newer Felis version; changes nothing
  felis mirror-build-tools [-only tool,...]
                                 Copy the servers' Java runtimes into the platform registry now
USAGE
    node_usage
    cat <<'USAGE'
  felis converge [-user-rcon]    Repair the player entry and fill defaults older servers lack
  felis domain check             Check every surface that carries the domain
  felis domain set [-yes] [-default-server <name>] <root-domain>
                                 Move the installation to a new root domain
  felis access local [-yes]      Open the panel on its own port again when its reverse proxy or Cloudflare Tunnel no longer works
  felis server-migrate start|status|retry|abort -name <server> ...
                                 Move a stopped server to another worker
  felis db recover [-yes] [<backup>]
                                 Replace a damaged platform database with a backup; without -yes, list the backups
  felis db audit-export [-since date] [-until date]
                                 Print the audit log as JSON Lines; redirect it to a file on the host
  felis break-glass              Reset the Owner's sign-in when nobody can log in; also adds an Operator, halts or backs up a server
  felis version                  Show running Felis version
  felis <subcommand> [args...]   Run any felis subcommand inside deploy/felis-api
USAGE
    exit 0
    ;;
  node)
    case "${2:-}" in
      ""|-h|-help|--help|help)
        printf 'Usage:\n'
        node_usage
        exit 0
        ;;
    esac
    ;;
esac

if [ "$(id -u)" -ne 0 ] && [ ! -r /etc/rancher/k3s/k3s.yaml ] \
  && [ "${KUBECONFIG:-/etc/rancher/k3s/k3s.yaml}" = /etc/rancher/k3s/k3s.yaml ]; then
  printf 'felis: this command must run as root (try: sudo felis %s)\n' "$*" >&2
  exit 1
fi

case "${1:-}" in
  status)
    $KUBECTL get namespace "$NS" -o name >/dev/null || { explain_cluster_error; exit 1; }
    $KUBECTL -n "$NS" get pods,svc,cronjobs
    printf '\n'
    $KUBECTL get minecraftservers -A \
      -o custom-columns=SERVER:.metadata.name,WANTED:.spec.desiredState,STATE:.status.phase,PLAYERS:.status.players.online || true
    cat <<'NOTICE'

Every pod should be Running with all its containers ready, such as 1/1 or 3/3. Completed pods are finished one-off tasks and are normal.
To check everything and see where to look next: sudo felis doctor
NOTICE
    exit 0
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
  db)
    if [ "${2:-}" = recover ]; then
      shift 2
      recover_database "$@"
      exit 0
    fi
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
        if [[ "$target" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]]; then
          printf 'For the log of a game server, open its Console tab in the panel, or run: sudo k3s kubectl -n minecraft logs %s-0 --tail=200\n' "$target" >&2
        fi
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

require_api_running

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

# installed_cli_version prints the version stamp of the felis CLI on this worker, or nothing without a working one.
installed_cli_version() {
  { timeout 10 /usr/local/bin/felis version 2>/dev/null || true; } | awk 'NR == 1 && $1 == "felis" { print $2 }'
}

# download_snapshot_cli writes the felis CLI of the current build of main to $1; its image is the only place that publishes one.
download_snapshot_cli() {
  local out="$1" owner="${FELIS_REPO%%/*}" layer="${WORK_DIR}/felis-layer.tgz" repository registry token manifest digest
  local types="application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json"
  types="${types}, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"
  repository="${owner,,}/felis"
  registry="https://ghcr.io/v2/${repository}"
  token="$(download "https://ghcr.io/token?service=ghcr.io&scope=repository:${repository}:pull" | sed -n 's/.*"token": *"\([^"]*\)".*/\1/p')"
  [ -n "$token" ] || return 1
  manifest="$(download -H "Authorization: Bearer ${token}" -H "Accept: ${types}" "${registry}/manifests/dev")" || return 1
  if [[ "$manifest" == *'"manifests"'* ]]; then
    digest="$(grep -Eo '"(digest|architecture)": *"[^"]*"' <<< "$manifest" \
      | awk -F'"' -v arch="$arch" '$2 == "digest" { digest = $4 } $2 == "architecture" && $4 == arch && !found { print digest; found = 1 }')"
    [ -n "$digest" ] || return 1
    manifest="$(download -H "Authorization: Bearer ${token}" -H "Accept: ${types}" "${registry}/manifests/${digest}")" || return 1
  fi
  # The Dockerfile copies the CLI last, so the search starts at the last layer.
  while IFS= read -r digest; do
    download -H "Authorization: Bearer ${token}" "${registry}/blobs/${digest}" -o "$layer" || return 1
    [ "sha256:$(sha256_file "$layer")" = "$digest" ] || return 1
    ! tar -xzOf "$layer" usr/local/bin/felis > "$out" 2>/dev/null || return 0
  done < <(grep -Eo '"digest": *"sha256:[0-9a-f]{64}"' <<< "$manifest" | cut -d'"' -f4 | tac)
  return 1
}

install_felis_cli() {
  local have base_url asset="felis-linux-${arch}" url sums_url expected_sha="$CLI_SHA256" order=0
  have="$(installed_cli_version)"
  if [ "$CHANNEL" = "dev" ]; then
    log "downloading the felis CLI (${arch}) of the current build of main..."
    if download_snapshot_cli "${WORK_DIR}/felis"; then
      install -m 0755 "${WORK_DIR}/felis" /usr/local/bin/felis
      return 0
    fi
    if [ -n "$have" ]; then
      log "WARNING: could not read the felis CLI of the current build of main from ghcr.io; the installed one (${have}) stays."
      return 0
    fi
    log "WARNING: could not read the felis CLI of the current build of main from ghcr.io; installing the one of the latest release. If 'felis node join' fails with it, run sudo systemctl stop k3s-agent before the next try."
    base_url="https://github.com/${FELIS_REPO}/releases/latest/download"
  else
    base_url="https://github.com/${FELIS_REPO}/releases/download/${CHANNEL}"
  fi
  if [ -n "$have" ] && [ -z "$CLI_SHA256" ]; then
    newer_than_release "$have" "$CHANNEL" || order=$?
    if [ "$order" -ne 1 ]; then
      log "the installed felis CLI (${have}) stays: it is newer than ${CHANNEL}, or api.github.com did not tell which one is newer. Rerun with --dev for the current build of main."
      return 0
    fi
  fi
  url="${base_url}/${asset}"
  sums_url="${base_url}/SHA256SUMS"
  if [ -z "$expected_sha" ] && ! download "$sums_url" -o "${WORK_DIR}/SHA256SUMS"; then
    [ -n "$have" ] || die "failed to download ${sums_url}; ensure a GitHub Release with SHA256SUMS exists or place felis at /usr/local/bin/felis"
    log "WARNING: could not download ${sums_url}; the installed felis CLI (${have}) stays."
    return 0
  fi
  [ -n "$expected_sha" ] || expected_sha="$(release_sum "$asset" < "${WORK_DIR}/SHA256SUMS")"
  [[ "$expected_sha" =~ ^[0-9a-f]{64}$ ]] || die "missing or invalid checksum entry for ${asset} in ${sums_url}"
  if [ -n "$have" ] && [ "$(sha256_file /usr/local/bin/felis)" = "$expected_sha" ]; then
    log "felis CLI already installed"
    return 0
  fi
  log "downloading felis CLI (${arch}) and verifying SHA256..."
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

# k3s_fault prints the last fatal error the service $1 (k3s without one) logged in the past five minutes, or the last error when none was fatal.
k3s_fault() {
  { journalctl -u "${1:-k3s}" --since -5min --no-pager -o cat 2>/dev/null || true; } |
    awk '/level=fatal/ { fatal = $0 } /level=error/ { error = $0 } END { print (fatal ? fatal : error) }'
}

# die_k3s stops with $1 and the reason the service $2 (k3s without one) logged.
die_k3s() {
  local what="$1" service="${2:-k3s}" fault
  fault="$(k3s_fault "$service")"
  die "${what}${fault:+ (k3s: ${fault})}; see: systemctl status ${service} and journalctl -u ${service} -n 50"
}

# run_k3s_script runs the k3s installer $1 and shows its warnings and the start of the service, or everything it printed when it fails.
run_k3s_script() {
  local output="${WORK_DIR}/k3s-install.log"
  sh "$1" 2>&1 | tee "$output" | sed -un -e '/^\[WARN\]/p' -e 's/^\[INFO\] *systemd: Starting \(.*\)/[felis] starting \1.../p' && return 0
  cat "$output" >&2
  return 1
}

# direct_addresses lists what k3s reaches without the proxy: private networks, this host, the cluster's nodes, the --peer hosts and the controller this host joins.
direct_addresses() {
  {
    printf '%s\n' 127.0.0.0/8 10.0.0.0/8 100.64.0.0/10 172.16.0.0/12 192.168.0.0/16 "${HA_PEERS[@]+"${HA_PEERS[@]}"}"
    { ip -o addr show scope global 2>/dev/null || true; } | awk '{ split($4, a, "/"); print a[1] }'
    /usr/local/bin/k3s kubectl --request-timeout=10s get nodes \
      -o jsonpath='{range .items[*]}{range .status.addresses[?(@.type=="InternalIP")]}{.address}{"\n"}{end}{end}' 2>/dev/null || true
    joined_controller
  } | awk 'NF && !seen[$0]++' | paste -sd, -
}

# follow_proxy gives the installed service $1 the proxy variables of this run and restarts it if they changed; the others stay as they are.
follow_proxy() {
  local service="$1" file="/etc/systemd/system/${1}.service.env" next="${WORK_DIR}/service.env" name value
  if [ ! -f "$file" ]; then
    [ "$PROXY_GIVEN" = "false" ] \
      || warn_both "${file} does not exist, so the proxy settings of ${service} were not changed; set them where this service keeps its environment variables" \
        "${file} 不存在，因此没有更改 ${service} 的代理设置；请在该服务存放环境变量的位置设置代理"
    return 0
  fi
  cp "$file" "$next"
  for name in https_proxy http_proxy no_proxy; do
    value="$(proxy_setting "$name")" || continue
    # The k3s installer keeps the spelling it was given; a CONTAINERD_ prefix limits a variable to containerd.
    PROXY_VALUE="$value" awk -v name="$name" '
      { key = tolower($0); sub(/=.*/, "", key); sub(/^containerd_/, "", key) }
      key != name { print; next }
      { found = 1; sub(/=.*/, "") }
      ENVIRON["PROXY_VALUE"] != "" { print $0 "=\"" ENVIRON["PROXY_VALUE"] "\"" }
      END { if (!found && ENVIRON["PROXY_VALUE"] != "") print toupper(name) "=\"" ENVIRON["PROXY_VALUE"] "\"" }
    ' "$next" > "${next}.new"
    mv "${next}.new" "$next"
  done
  ! cmp -s <(tr -d "\"'" < "$file") <(tr -d "\"'" < "$next") || return 0
  if [ -n "$PROXY" ] && ! grep -Eiq '^(containerd_)?no_proxy=' "$next"; then
    printf 'NO_PROXY="%s"\n' "$(direct_addresses)" >> "$next"
  fi
  install -m 0600 "$next" "${file}.new"
  mv -f "${file}.new" "$file"
  systemctl is-active --quiet "$service" || return 0
  log "restarting ${service} to apply the proxy settings..."
  timeout 300 systemctl restart "$service" || die_k3s "${service} did not start again with the proxy settings" "$service"
}

run_verified_k3s_installer() {
  local role="$1" k3s_tag_url install_url script="${WORK_DIR}/k3s-install.sh" service=k3s
  [ "$role" != "worker" ] || service=k3s-agent
  # The k3s installer saves the proxy variables of its environment for the service.
  if [ -n "$PROXY" ] && ! proxy_setting no_proxy >/dev/null; then
    NO_PROXY="$(direct_addresses)"
    export NO_PROXY
  fi
  k3s_tag_url="${K3S_VERSION//+/%2B}"
  install_url="https://raw.githubusercontent.com/k3s-io/k3s/${k3s_tag_url}/install.sh"
  download "$install_url" -o "$script" || die "failed to download k3s installer from ${install_url}"
  verify_sha256 "$script" "$K3S_INSTALL_SHA256" "k3s install.sh (${K3S_VERSION})"
  # The k3s installer downloads without progress or a stall limit, and skips a binary that is already in place.
  [ "$(installed_k3s_version)" = "$K3S_VERSION" ] || install_k3s_binary "$service"
  if [ "$role" = "worker" ]; then
    INSTALL_K3S_VERSION="$K3S_VERSION" \
    INSTALL_K3S_SELINUX_WARN=true \
    INSTALL_K3S_SKIP_START=true \
    INSTALL_K3S_SKIP_ENABLE=true \
    INSTALL_K3S_EXEC="agent" \
    run_k3s_script "$script" || die "k3s ${K3S_VERSION} was not installed; see the k3s installer output above"
  else
    INSTALL_K3S_VERSION="$K3S_VERSION" \
    INSTALL_K3S_SELINUX_WARN=true \
    INSTALL_K3S_EXEC="server --disable traefik --disable servicelb" \
    run_k3s_script "$script" || die_k3s "k3s ${K3S_VERSION} was not installed or did not start"
  fi
}

# install_k3s_binary puts the K3S_VERSION binary in place and restarts the service $1 if it runs; the service keeps its own flags and environment.
install_k3s_binary() {
  local service="$1" asset=k3s base dir="${WORK_DIR}/k3s-binary"
  [ "$arch" = amd64 ] || asset="k3s-${arch}"
  base="${INSTALL_K3S_ARTIFACT_URL:-https://github.com/k3s-io/k3s/releases/download}/${K3S_VERSION//+/%2B}"
  mkdir -p "$dir"
  log "downloading k3s ${K3S_VERSION} from ${base%%/k3s-io/*}..."
  download "${base}/sha256sum-${arch}.txt" -o "${dir}/SHA256SUMS" || die "failed to download the k3s ${K3S_VERSION} checksums"
  download_large "${base}/${asset}" -o "${dir}/${asset}" || die "failed to download k3s ${K3S_VERSION}"
  verify_sha256 "${dir}/${asset}" "$(release_sum "$asset" < "${dir}/SHA256SUMS")" "k3s ${K3S_VERSION}"
  install -m 0755 "${dir}/${asset}" /usr/local/bin/k3s
  chcon -u system_u -r object_r -t container_runtime_exec_t /usr/local/bin/k3s >/dev/null 2>&1 || true
  if systemctl is-active --quiet "$service"; then
    systemctl restart "$service" || die_k3s "${service} did not start with k3s ${K3S_VERSION}" "$service"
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
    | sed -n '/"serverVersion"/,$ s/.*"gitVersion": *"\([^"]*\)".*/\1/p'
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
  log "downloading helm ${HELM_VERSION} (${arch}) from get.helm.sh..."
  local tgz="${WORK_DIR}/helm.tgz"
  download_large "https://get.helm.sh/helm-${HELM_VERSION}-linux-${arch}.tar.gz" -o "$tgz" || die "failed to download helm ${HELM_VERSION}"
  verify_sha256 "$tgz" "$expected_sha" "helm ${HELM_VERSION} (${arch})"
  tar -xzf "$tgz" -C "$WORK_DIR" || die "could not unpack helm ${HELM_VERSION}; see the tar error above"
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

# port_holder prints the program that listens on the TCP port $1, or nothing while the port is free.
port_holder() {
  local busy holder
  busy="$(ss -Hltnp "sport = :$1" 2>/dev/null || true)"
  [ -n "$busy" ] || return 0
  holder="$(sed -n 's/.*users:(("\([^"]*\)",pid=\([0-9]*\).*/\1 (pid \2)/p' <<< "$busy")"
  holder="${holder%%$'\n'*}"
  printf '%s\n' "${holder:-another program}"
}

# check_ports_free stops a first install while another program listens on the panel port, the game port or a port a new k3s needs.
check_ports_free() {
  local spec port holder
  ! release_installed || return 0
  command -v ss >/dev/null 2>&1 || return 0
  for spec in 30443:panel 25565:'game proxy'; do
    port="${spec%%:*}"
    holder="$(port_holder "$port")"
    [ -z "$holder" ] \
      || die "${holder} listens on port ${port}/tcp, where Felis serves its ${spec#*:} and would take over that program's connections; stop it or move it to another port, then rerun"
  done
  ! systemctl cat k3s >/dev/null 2>&1 || return 0
  for port in 6443 10250; do
    holder="$(port_holder "$port")"
    [ -z "$holder" ] || die "${holder} listens on port ${port}/tcp, which k3s needs; stop it or move it to another port, then rerun. Nothing was changed"
  done
}

# require_k3s_kubeconfig stops while k3s runs here without the kubeconfig this installer reads, since every look at the cluster would find it empty.
require_k3s_kubeconfig() {
  [ ! -f "$KUBECONFIG" ] && systemctl is-active --quiet k3s || return 0
  die "k3s runs on this host without ${KUBECONFIG}, which this installer needs. If k3s writes its kubeconfig to another path (--write-kubeconfig or K3S_KUBECONFIG_OUTPUT), link ${KUBECONFIG} to that file; otherwise restart k3s so it writes the file. Then rerun. Felis was not changed"
}

# require_cgroup_v2 stops on a host whose cgroups keep k3s from starting; a k3s that already runs shows that they do not.
require_cgroup_v2() {
  local root=/sys/fs/cgroup kind system options="cgroup_memory=1 cgroup_enable=memory" file=/boot/firmware/cmdline.txt
  ! systemctl is-active --quiet k3s k3s-agent || return 0
  kind="$(stat -f -c %T "$root" 2>/dev/null || true)"
  if [ -n "$kind" ] && [ "$kind" != "cgroup2fs" ]; then
    system="$(sed -n 's/^PRETTY_NAME=//p' /etc/os-release 2>/dev/null | tr -d \'\" || true)"
    die_both "this host (${system:-unknown system}) uses cgroup v1, on which k3s cannot start; use Rocky Linux 9, Debian 12, Ubuntu 22.04 or a later version. Nothing was changed" \
      "本机（${system:-未知系统}）使用 cgroup v1，k3s 无法启动。请改用 Rocky Linux 9、Debian 12、Ubuntu 22.04 或更高版本。主机未作更改"
  fi
  [ -r "${root}/cgroup.controllers" ] && ! grep -qw memory "${root}/cgroup.controllers" || return 0
  die_both "the memory cgroup controller is off, and k3s needs it. Nothing was changed. On a Raspberry Pi, add ${options} to the end of the line in ${file}, then reboot" \
    "内存 cgroup 控制器未启用，k3s 无法启动。主机未作更改。使用 Raspberry Pi 时，请在 ${file} 的行末添加 ${options}，然后重启"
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

WINDOW_CHECKED=0

# check_update_window stops a rerun before the maintenance window set in the panel opens, ending its message with $1; an API that is down or lacks the check stops nothing.
check_update_window() {
  local unchanged="$1" out
  [ "${FELIS_IGNORE_MAINTENANCE_WINDOW:-0}" != 1 ] && [ "$WINDOW_CHECKED" = 0 ] || return 0
  if out="$(timeout 30 /usr/local/bin/k3s kubectl -n "$NAMESPACE" exec --pod-running-timeout=10s deploy/felis-api -c api -- \
    /usr/local/bin/felis update --window-check 2>&1)"; then
    WINDOW_CHECKED=1
    [ -z "$out" ] || log "$out"
    return 0
  fi
  # kubectl also exits 1 when it cannot run the command, so its last line tells the two apart.
  [[ "$out" == *"command terminated with exit code 1" ]] || return 0
  die "${out%$'\n'*}
  To update this host now, rerun with FELIS_IGNORE_MAINTENANCE_WINDOW=1 set after sudo. ${unchanged}"
}

# recheck_update_window repeats the check for up to a minute after this run started k3s, because felis-api answers later than the cluster does.
recheck_update_window() {
  local deadline=$((SECONDS + 60)) replicas
  check_update_window "$1"
  [ "$K3S_STARTED" = 1 ] && [ "${FELIS_IGNORE_MAINTENANCE_WINDOW:-0}" != 1 ] || return 0
  replicas="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get deployment felis-api --ignore-not-found -o jsonpath='{.spec.replicas}' 2>/dev/null || true)"
  [ "${replicas:-0}" -gt 0 ] || return 0
  while [ "$WINDOW_CHECKED" = 0 ] && [ "$SECONDS" -lt "$deadline" ]; do
    sleep 2
    check_update_window "$1"
  done
  [ "$WINDOW_CHECKED" = 1 ] || log "WARNING: felis-api did not answer, so this run continues without a check of the maintenance window."
}

# installed_version prints the version stamp of the Felis this cluster runs: a release tag, or dev-<commit> for a build of main.
installed_version() {
  command -v helm >/dev/null 2>&1 || return 0
  { timeout 30 helm history felis -n "$NAMESPACE" -o json 2>/dev/null || true; } \
    | tr '}' '\n' | sed -n 's/.*"status":"deployed".*"app_version":"\([^"]*\)".*/\1/p' | tail -n1
}

# newer_than_release succeeds when the version stamp $1 is newer than the release $2, and returns 2 when GitHub, asked about a build of main, gives no answer.
newer_than_release() {
  local have="$1" release="$2" tilde='~' order
  if is_valid_semver_tag "$have"; then
    # A version sort puts 1.0~rc before 1.0, and 1.0-rc after it.
    k3s_older "${release/-/$tilde}" "${have/-/$tilde}"
    return
  fi
  [[ "$have" =~ ^dev-([0-9a-f]{7,40})$ ]] || return 1
  order="$(download -m 30 --retry 1 "https://api.github.com/repos/${FELIS_REPO}/compare/${release}...${BASH_REMATCH[1]}?per_page=1" 2>/dev/null \
    | grep -Eo '"status": *"(ahead|behind|identical|diverged)"' || true)"
  [ -n "$order" ] || return 2
  [[ "${order%%$'\n'*}" == *'"ahead"' ]]
}

# refuse_downgrade stops a run that would put an older release over the installed Felis, or one of unknown age unless FELIS_SKIP_VERSION_CHECK=1 is set.
refuse_downgrade() {
  local have advice order=0
  [ "$CHANNEL" != "dev" ] || return 0
  have="$(installed_version)"
  [ -n "$have" ] || return 0
  newer_than_release "$have" "$CHANNEL" || order=$?
  [ "$order" -ne 1 ] || return 0
  if [ "$order" -eq 2 ]; then
    [ "${FELIS_SKIP_VERSION_CHECK:-0}" != 1 ] || return 0
    die "this installation runs the development snapshot ${have}, and api.github.com did not tell whether ${CHANNEL} is newer; an older version cannot use the database of a newer one. Rerun once this host reaches api.github.com, or with --dev to update to the newest development snapshot. If you know that ${CHANNEL} is newer, rerun with FELIS_SKIP_VERSION_CHECK=1 set after sudo. Felis was not changed"
  fi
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

# warn_small_host names a shortage of memory or disk on a host that runs the platform and the game servers by itself.
warn_small_host() {
  local dir=/var/lib/rancher/k3s memory size avail mount workers
  [ -z "$HA_MODE" ] && ! ha_installed || return 0
  workers="$(/usr/local/bin/k3s kubectl get nodes -l '!node-role.kubernetes.io/control-plane' -o name --request-timeout=10s 2>/dev/null || true)"
  [ -z "$workers" ] || return 0
  memory=$(( $(awk '/^MemTotal:/ { print $2 }' /proc/meminfo) / 1024 ))
  # The panel refuses to create a server below 3584 MiB, which is what a 4 GB host reports.
  if [ "$memory" -lt 3584 ]; then
    warn_both "this host has ${memory} MiB of memory; the panel runs, but creating a game server takes a host with at least 4 GB, or a worker node." \
      "本机内存为 ${memory} MiB。面板可以运行，但创建游戏服务器需要内存不少于 4 GB 的主机，或接入工作节点。"
  fi
  read -r size avail mount < <(disk_figures "$dir") || return 0
  # A 40 GB disk keeps about 36 GiB after its boot partitions.
  [ "$size" -lt 34816 ] || return 0
  size=$(( size / 1024 ))
  avail=$(( avail / 1024 ))
  warn_both "worlds, backups and images are stored in ${dir}; its disk, mounted at ${mount}, has ${size} GiB with ${avail} GiB free, and Felis needs at least 40 GB." \
    "世界、备份与镜像存放在 ${dir}，所在磁盘（挂载于 ${mount}）总容量 ${size} GiB，可用 ${avail} GiB，低于 40 GB 的最低要求。"
}

# warn_unsynced_clock names a clock that is not synchronized, because authenticator codes depend on it.
warn_unsynced_clock() {
  local now
  [ "$(timedatectl show -p NTPSynchronized --value 2>/dev/null || true)" = "no" ] || return 0
  now="$(date '+%Y-%m-%d %H:%M:%S %Z')"
  warn_both "the clock of this host is not synchronized and reads ${now}; codes from an authenticator app are refused when it is wrong. Run: sudo timedatectl set-ntp true" \
    "本机时间未同步，当前为 ${now}。时间不准时，认证器应用的验证码无法通过验证。请执行：sudo timedatectl set-ntp true"
}

# probe_registry prints the HTTP status with which the registry at $1 answers, and fails when it cannot be reached.
probe_registry() {
  curl -sS -o /dev/null -w '%{http_code}' --connect-timeout 10 --max-time 15 --retry 2 --retry-connrefused "$1/v2/"
}

# require_registry_access stops when this host cannot reach a registry that serves container images and has no mirror for it; any HTTP answer will do.
require_registry_access() {
  local registry host docs=https://docs.felismc.com
  log "checking access to registry-1.docker.io and ghcr.io..."
  for registry in docker.io ghcr.io; do
    ! grep -Eqs "^[[:space:]]*[\"']?(${registry}|\*)[\"']?:" "$REGISTRIES" || continue
    [ "$registry" != docker.io ] || [ -z "$DOCKER_MIRROR" ] || [ "$DOCKER_MIRROR" = none ] || continue
    host="${registry/#docker.io/registry-1.docker.io}"
    probe_registry "https://${host}" >/dev/null \
      || die_both "this host cannot reach ${host}, which serves images of k3s and Felis. Nothing was changed. To install through a proxy or with a mirror of Docker Hub, see ${docs}/en/guide/deployment#proxy" \
        "本机无法访问 ${host}，k3s 与 Felis 的镜像由该地址提供。主机未作更改。通过代理安装或使用 Docker Hub 加速地址的方法：${docs}/guide/deployment#proxy"
  done
}

# own_mirrors succeeds when registries.yaml holds nothing but mirrors as the installer writes them; anything else belongs to the administrator.
own_mirrors() {
  [ -f "$REGISTRIES" ] || return 0
  ! grep -Evq '^([[:space:]]*|mirrors:|  "?(docker\.io|registry\.[a-z0-9-]+\.svc:5000)"?:|    endpoint:|      - "?https?://[^"[:space:]]+"?)$' "$REGISTRIES"
}

# require_docker_mirror stops when the Docker Hub mirror of this run does not answer like a registry or cannot be set in registries.yaml.
require_docker_mirror() {
  local code docs=https://docs.felismc.com
  [ -n "$DOCKER_MIRROR" ] || return 0
  own_mirrors \
    || die_both "${REGISTRIES} holds other settings, so --docker-mirror does not change it. Nothing was changed. Set the mirror in that file and leave out --docker-mirror; see ${docs}/en/guide/deployment#registry-mirrors" \
      "${REGISTRIES} 含有其他设置，--docker-mirror 无法修改该文件。主机未作更改。请在该文件中设置加速地址，并去掉 --docker-mirror：${docs}/guide/deployment#registry-mirrors"
  [ "$DOCKER_MIRROR" != none ] || return 0
  log "checking access to the Docker Hub mirror ${DOCKER_MIRROR}..."
  code="$(probe_registry "$DOCKER_MIRROR")" \
    || die_both "this host cannot reach the Docker Hub mirror ${DOCKER_MIRROR}. Nothing was changed" "本机无法访问 Docker Hub 加速地址 ${DOCKER_MIRROR}。主机未作更改"
  [ "$code" = 200 ] || [ "$code" = 401 ] \
    || die_both "${DOCKER_MIRROR} answers with HTTP status ${code}, so it is no mirror of Docker Hub. Nothing was changed" "${DOCKER_MIRROR} 返回 HTTP 状态码 ${code}，不是可用的 Docker Hub 加速地址。主机未作更改"
}

# refuse_release_without_ha stops --ha and --join-controller before k3s is installed when the chart of the chosen release has no high availability.
refuse_release_without_ha() {
  local values
  [ -n "$HA_MODE" ] && [ "$CHANNEL" != "dev" ] || return 0
  values="$(helm show values "$CHART_OCI" --version "${CHANNEL#v}")" || die "could not read the Felis chart ${CHANNEL#v} from ${CHART_OCI}; rerun this installer"
  grep -q '^controllerHA:' <<< "$values" \
    || die "Felis ${CHANNEL} has no high availability for controllers; rerun with --dev added, or with the --version of a release that has it. k3s and Felis were not changed"
}

# drop_unused_ha_settings removes what a failed --ha or --join-controller run left in the k3s settings, which would make this plain installation a highly available one.
drop_unused_ha_settings() {
  [ -z "$HA_MODE" ] && [ -f "$HA_CONFIG" ] && [ ! -d "$K3S_ETCD_DIR" ] && ! systemctl is-active --quiet k3s || return 0
  log "removing the k3s settings an unfinished --ha or --join-controller run left; this run installs a single controller."
  systemctl stop k3s >/dev/null 2>&1 || true
  rm -f "$HA_CONFIG" /etc/rancher/k3s/felis-server-token
}

require_cgroup_v2
require_kernel_modules
require_docker_mirror
if [ "$MODE" = "controller" ]; then
  ! systemctl cat k3s-agent >/dev/null 2>&1 \
    || die "this host is a k3s worker (k3s-agent.service), which a controller cannot share; remove it first with: sudo /usr/local/bin/k3s-agent-uninstall.sh"
  require_k3s_kubeconfig
  check_ports_free
  refuse_foreign_namespaces
  refuse_downgrade
  require_longhorn_space
  check_update_window "Nothing was changed"
  if ! systemctl cat k3s >/dev/null 2>&1; then
    require_registry_access
    warn_small_host
  fi
  install_helm
  refuse_release_without_ha
  drop_unused_ha_settings
elif systemctl cat k3s >/dev/null 2>&1; then
  die "this host runs a k3s server (k3s.service), which a worker cannot share; install the worker on another host, or uninstall that k3s first"
fi

phase "准备防火墙与交换空间" "Preparing the firewall and swap space"
configure_host_firewall
ensure_swap

# mirror_of prints the entry of registries.yaml whose registry matches $1.
mirror_of() {
  [ -f "$REGISTRIES" ] || return 0
  awk -v registry="$1" '/^  [^ ]/ { name = $1; gsub(/^"|"?:$/, "", name); found = name ~ registry } found && NF' "$REGISTRIES"
}

# save_mirrors makes registries.yaml hold the entries $2 and $3 and restarts the service $1 if it runs with others.
save_mirrors() {
  local service="$1" next="${WORK_DIR}/registries.yaml"
  printf '%s\n' mirrors: "$2" "$3" | grep . > "$next"
  [ -n "$2$3" ] || : > "$next"
  ! cmp -s "$next" <(cat "$REGISTRIES" 2>/dev/null) || return 0
  if [ -s "$next" ]; then
    install -D -m 0600 "$next" "$REGISTRIES"
  else
    rm -f "$REGISTRIES"
  fi
  systemctl is-active --quiet "$service" || return 0
  log "restarting ${service} to load the registry mirrors..."
  systemctl restart "$service" || die_k3s "${service} did not start again with the registry mirrors" "$service"
}

# configure_docker_mirror gives the service $1 the Docker Hub mirror of this run, or takes it away for none.
configure_docker_mirror() {
  local entry=""
  [ -n "$DOCKER_MIRROR" ] || return 0
  if [ "$DOCKER_MIRROR" = none ]; then
    log "Docker Hub 的镜像不再经加速地址下载。"
    log "the images of Docker Hub are no longer downloaded from a mirror."
  else
    entry="$(printf '  docker.io:\n    endpoint:\n      - "%s"' "$DOCKER_MIRROR")"
    log "Docker Hub 的镜像经 ${DOCKER_MIRROR} 下载，直至后续运行指定其他地址。"
    log "the images of Docker Hub are downloaded from ${DOCKER_MIRROR} until a later run names another mirror."
  fi
  if [ "$MODE" = "controller" ] && is_loopback_proxy "$DOCKER_MIRROR"; then
    warn_both "Pods cannot reach a mirror on a loopback address, so the Java runtimes are downloaded from Docker Hub itself. To download them from the mirror, let it listen on this host's network address and name that address" \
      "集群内的 Pod 无法访问回环地址上的加速地址，因此 Java 运行环境仍从 Docker Hub 下载。需要经加速地址下载时，请使其监听本机的网络地址，并填写该地址"
  fi
  save_mirrors "$1" "$entry" "$(mirror_of '^registry[.]')"
}

# configure_registry_mirror lets the containerd of the service $1 pull server images from the registry in namespace $2 through its Service address $3.
configure_registry_mirror() {
  local service="${1:-k3s}" ns="${2:-$NAMESPACE}" ip="${3:-}" entry
  [ -n "$ip" ] || ip="$(/usr/local/bin/k3s kubectl -n "$ns" get service registry -o jsonpath='{.spec.clusterIP}' 2>/dev/null || true)"
  if [ -z "$ip" ]; then
    log "WARNING: could not read the registry Service address; servers cannot start until ${REGISTRIES} mirrors registry.${ns}.svc:5000."
    return 0
  fi
  [[ "$ip" != *:* ]] || ip="[${ip}]"
  entry="$(printf '  "registry.%s.svc:5000":\n    endpoint:\n      - "http://%s:5000"' "$ns" "$ip")"
  if own_mirrors; then
    save_mirrors "$service" "$(mirror_of '^docker[.]io$')" "$entry"
    [ "$service" != k3s ] || wait_node_ready 60 || die_k3s "k3s did not come back after loading the registry mirrors"
  elif ! grep -qF "http://${ip}:5000" "$REGISTRIES"; then
    log "WARNING: ${REGISTRIES} has other settings; add registry.${ns}.svc:5000 -> http://${ip}:5000 to it and restart ${service} so servers can start."
    MISSING_MIRROR="$entry"
  fi
}

# MISSING_MIRROR holds the entry that a registries.yaml with other settings lacks.
MISSING_MIRROR=""

# report_missing_mirror prints that entry at the end of the run, with the service $1 to restart after adding it.
report_missing_mirror() {
  [ -n "$MISSING_MIRROR" ] || return 0
  warn_both "servers cannot start on this host yet: /etc/rancher/k3s/registries.yaml has other settings, so the installer left it unchanged. Put the lines below under its mirrors: key, in place of an older entry of the same name, then run: sudo systemctl restart $1" \
    "服务器暂时无法在本机启动：/etc/rancher/k3s/registries.yaml 含有其他设置，安装器未作修改。请将下面的内容加入该文件的 mirrors: 之下，已有同名条目时替换原条目，再执行：sudo systemctl restart $1"
  printf '%s\n' "$MISSING_MIRROR"
}

# refresh_worker_mirror gives this joined worker the address of the registry, which changes when Felis is installed again.
refresh_worker_mirror() {
  local found=""
  for _ in $(seq 1 10); do
    found="$(/usr/local/bin/k3s kubectl --kubeconfig /var/lib/rancher/k3s/agent/kubelet.kubeconfig --request-timeout=10s get services -A \
      -l app.kubernetes.io/name=felis,app.kubernetes.io/component=registry \
      -o jsonpath='{range .items[*]}{.metadata.namespace} {.spec.clusterIP}{"\n"}{end}' 2>/dev/null)" && break
    sleep 2
  done
  if [[ "$found" =~ ^([a-z0-9-]+)\ ([0-9A-Fa-f.:]+)$ ]]; then
    configure_registry_mirror k3s-agent "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}"
    return 0
  fi
  log "WARNING: could not read the address of the Felis registry; if servers on this worker stay in ImagePullBackOff, rerun this command once Felis runs on the controller."
}

NODE_NAME_FILE=/etc/rancher/k3s/config.yaml.d/05-node-name.yaml

# pin_node_name writes $1 as the k3s node name unless the settings already hold one, so renaming the host does not register a second node.
pin_node_name() {
  local tmp units=/etc/systemd/system
  [ ! -f "$NODE_NAME_FILE" ] || return 0
  if grep -qsE '^(node-name|with-node-id):' /etc/rancher/k3s/config.yaml /etc/rancher/k3s/config.yaml.d/*.yaml \
    || grep -qsE -- '--node-name|--with-node-id|K3S_NODE_NAME' "$units"/k3s.service "$units"/k3s.service.env "$units"/k3s-agent.service "$units"/k3s-agent.service.env; then
    return 0
  fi
  mkdir -p "$(dirname "$NODE_NAME_FILE")"
  tmp="$(mktemp)"
  printf 'node-name: "%s"\n' "$1" > "$tmp"
  install -m 0600 "$tmp" "$NODE_NAME_FILE"
  rm -f "$tmp"
}

# running_node_name prints the name k3s runs this host as, or nothing while the cluster does not answer.
running_node_name() {
  { /usr/local/bin/k3s kubectl --kubeconfig /var/lib/rancher/k3s/agent/kubelet.kubeconfig --request-timeout=10s auth whoami \
    -o jsonpath='{.status.userInfo.username}' 2>/dev/null || true; } | sed -n 's/^system:node://p'
}

phase "准备 Kubernetes (k3s)" "Setting up Kubernetes (k3s)"
if [ "$MODE" = "worker" ]; then
  have="$(installed_k3s_version)"
  controller="$(controller_k3s_version)"
  joined=false
  if [ -f /var/lib/rancher/k3s/agent/kubelet.kubeconfig ] && systemctl cat k3s-agent >/dev/null 2>&1; then
    joined=true
    log "this worker has already joined a controller; updating its software."
    node_name="$(running_node_name)"
    [ -z "$node_name" ] || pin_node_name "$node_name"
  fi
  if ! systemctl cat k3s-agent >/dev/null 2>&1; then
    log "installing k3s agent binary ${K3S_VERSION} (not started yet)..."
    run_verified_k3s_installer worker
  elif [ -z "$have" ]; then
    log "the k3s binary is missing or damaged; installing k3s ${K3S_VERSION} again..."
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
  follow_proxy k3s-agent
  configure_docker_mirror k3s-agent
  if [ "$joined" = "true" ]; then
    systemctl enable --now --no-block k3s-agent >/dev/null 2>&1 || die_k3s "could not start k3s-agent" k3s-agent
  fi
  phase "安装 felis 命令" "Installing the felis command"
  install_shell_profile
  install_felis_cli
  link_host_commands
  if [ "$joined" = "true" ]; then
    refresh_worker_mirror
    log "worker software updated; this worker stays joined and needs no new token or approval."
  else
    log "worker software installed."
    log "next step — bind this worker to your controller:"
    log "  sudo felis node join"
    log "  (or: sudo felis node join --server https://<controller-ip>:6443 --token-file /path/to/token)"
  fi
  log "if a server on this worker uses extra ports, open the ports the panel shows (30000-32767) on this worker as well."
  report_missing_mirror k3s-agent
  exit 0
fi

controller_node_name() {
  local name
  name="$(awk -F'"' '/^node-name:/ { print $2; exit }' "$NODE_NAME_FILE" 2>/dev/null || true)"
  printf '%s\n' "${name:-$(uname -n | tr '[:upper:]' '[:lower:]')}"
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
  running="$(running_node_name)"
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
  systemctl restart k3s || die_k3s "k3s did not start again"
  wait_node_ready 90 "$pinned" || die_k3s "the k3s node ${pinned} did not become Ready after the restart"
  /usr/local/bin/k3s kubectl delete node "$running" --wait=false >/dev/null 2>&1 || true
}

# foreign_node_address prints an address the node $1 registered that this host does not hold.
foreign_node_address() {
  local registered held a
  registered="$(/usr/local/bin/k3s kubectl get node "$1" -o jsonpath='{.status.addresses[?(@.type=="InternalIP")].address}' 2>/dev/null || true)"
  held="$({ ip -o addr show 2>/dev/null || true; } | awk '{ split($4, a, "/"); print a[1] }')"
  [ -n "$held" ] || return 0
  for a in $registered; do
    grep -qxF "$a" <<< "$held" || { printf '%s\n' "$a"; return 0; }
  done
}

# follow_host_address restarts k3s when this node still carries an address the host no longer holds, so it registers the current one.
follow_host_address() {
  local gone
  gone="$(foreign_node_address "$(controller_node_name)")"
  [ -n "$gone" ] || return 0
  log "this host no longer holds ${gone}, the address its k3s node registered; restarting k3s so the node takes the current address..."
  systemctl restart k3s || die_k3s "k3s did not start again"
}

# refuse_taken_node_name stops a controller whose name belongs to another machine of the cluster, because k3s would never register this host.
refuse_taken_node_name() {
  local name
  [ "$HA_MODE" = "join" ] || ha_installed || return 0
  name="$(controller_node_name)"
  for _ in $(seq 1 30); do
    [ -n "$(foreign_node_address "$name")" ] && [ -z "$(running_node_name)" ] || return 0
    sleep 2
  done
  rm -f "$NODE_NAME_FILE"
  die "the cluster already has a node named ${name} on another host, so k3s does not register this one. Give this host a name of its own (sudo hostnamectl set-hostname <name>), then rerun this installer with the same options. Felis was not changed"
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

# runs_without_ha succeeds when this host already has a k3s that --ha and --join-controller must leave alone: one that has run without them, or one this installer did not set up.
runs_without_ha() {
  ! ha_installed || return 1
  [ -f "$KUBECONFIG" ] || { systemctl cat k3s >/dev/null 2>&1 && [ ! -f "$HA_CONFIG" ] && [ ! -f "$NODE_NAME_FILE" ]; }
}

if [ -n "$HA_MODE" ] && runs_without_ha; then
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
  systemctl enable --now --no-block k3s >/dev/null 2>&1 || die_k3s "could not start k3s"
  K3S_STARTED=1
}

K3S_STARTED=0
NAME_CHANGED=0
if systemctl cat k3s >/dev/null 2>&1; then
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
  follow_proxy k3s
  configure_docker_mirror k3s
  start_k3s
  if { [ "$HA_MODE" = "join" ] || ha_installed; } && [ ! -f "$NODE_NAME_FILE" ]; then
    # An earlier run dropped a name another machine uses, and this host registers with its current one.
    pin_node_name "$(uname -n | tr '[:upper:]' '[:lower:]')"
    [ ! -f "$NODE_NAME_FILE" ] || NAME_CHANGED=1
  fi
  if [ "$NAME_CHANGED" = 1 ]; then
    systemctl restart --no-block k3s || die_k3s "could not restart k3s"
  else
    follow_host_address
  fi
else
  pin_node_name "$(uname -n | tr '[:upper:]' '[:lower:]')"
  configure_docker_mirror k3s
  log "installing k3s controller ${K3S_VERSION}..."
  run_verified_k3s_installer controller
  K3S_STARTED=1
fi

install_shell_profile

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

# wait_node_ready polls $1 times, two seconds apart, until one of the nodes named after it (or any node) is Ready, cordoned or not.
wait_node_ready() {
  local tries="$1"
  shift
  for _ in $(seq 1 "$tries"); do
    /usr/local/bin/k3s kubectl get nodes "$@" 2>/dev/null | awk '$2 ~ /^Ready(,|$)/ { ready = 1 } END { exit !ready }' && return 0
    sleep 2
  done
  return 1
}

controller_count() {
  { /usr/local/bin/k3s kubectl get nodes -l node-role.kubernetes.io/control-plane -o name 2>/dev/null || true; } | wc -l
}

# report_cordon stops on the only controller while it is closed to new Pods, where nothing this run installs could start; another controller can run the platform.
report_cordon() {
  local node
  node="$(controller_node_name)"
  [ "$(/usr/local/bin/k3s kubectl get node "$node" -o jsonpath='{.spec.unschedulable}' 2>/dev/null || true)" = "true" ] || return 0
  if [ "$(controller_count)" -gt 1 ]; then
    log "WARNING: this controller is cordoned and starts no Pods; open it again with: sudo k3s kubectl uncordon ${node}"
    return 0
  fi
  die "this controller is cordoned, so the platform could not start on it again; run: sudo k3s kubectl uncordon ${node}, then rerun. Felis was not changed"
}

# refuse_join_without_ha stops a controller that joined a cluster whose Felis runs without high availability.
refuse_join_without_ha() {
  local values
  [ "$HA_MODE" = "join" ] && release_installed || return 0
  values="$(helm get values felis -n "$NAMESPACE" -o json)" || die "could not read the values of the Helm release felis; rerun this installer"
  ! grep -Eq '"controllerHA":\{([^}]*,)?"enabled":true' <<< "$values" || return 0
  die "Felis on this cluster was installed without --ha and takes no further controller. Take this host out again in this order: sudo /usr/local/bin/k3s kubectl --server ${JOIN_SERVER} delete node $(controller_node_name) && sudo /usr/local/bin/k3s-uninstall.sh. Several controllers need an installation started with --ha (https://docs.felismc.com/en/guide/distributed#controller-ha)"
}

# A controller that registers under a new name waits for its own node; the others are Ready already.
READY_NODE=()
if [ "$HA_MODE" = "join" ] || [ "$NAME_CHANGED" = 1 ]; then
  READY_NODE=("$(controller_node_name)")
fi
log "waiting for k3s node to become Ready..."
if ! wait_node_ready 90 "${READY_NODE[@]+"${READY_NODE[@]}"}"; then
  require_k3s_kubeconfig
  die_k3s "k3s node did not become Ready in time"
fi
# The first checks found nothing on a k3s that was stopped or not installed yet.
refuse_foreign_namespaces
refuse_downgrade
refuse_taken_node_name
refuse_join_without_ha
recheck_update_window "k3s runs on this host, and Felis was not changed"
reclaim_renamed_node
report_cordon
label_controller_nodes

# allow_cluster_peers opens this controller to every other controller and worker, which a highly available cluster reaches it from.
allow_cluster_peers() {
  local firewall addr
  firewall="$(host_firewall)"
  [[ "$firewall" =~ ^(firewalld|ufw)$ ]] || return 0
  while read -r addr; do
    allow_from "$addr" "${CONTROLLER_PEER_PORTS[@]}"
  done < <(node_addresses node-role.kubernetes.io/control-plane)
  while read -r addr; do
    allow_from "$addr" 6443/tcp 8472/udp
  done < <(node_addresses '!node-role.kubernetes.io/control-plane')
  [ "$firewall" = "ufw" ] || firewall-cmd --reload >/dev/null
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

# helm_record prints the status of the newest revision of the Helm release $1 in the namespace $2 and the Unix time of its last change.
helm_record() {
  { /usr/local/bin/k3s kubectl -n "$2" get secret -l "owner=helm,name=$1" \
    -o jsonpath='{range .items[*]}{.metadata.labels.version} {.metadata.labels.status} {.metadata.labels.createdAt} {.metadata.labels.modifiedAt}{"\n"}{end}' 2>/dev/null || true; } \
    | sort -n | awk 'END { print $2, ($4 > $3 ? $4 : $3) }'
}

# remove_felis_programs deletes the control plane's workloads, into which Helm would only merge the chart, and gives the database time to close its files.
remove_felis_programs() {
  /usr/local/bin/k3s kubectl -n "$NAMESPACE" delete deployments,daemonsets,cronjobs -l app.kubernetes.io/name=felis || return 1
  /usr/local/bin/k3s kubectl -n "$NAMESPACE" wait --for=delete pod -l app.kubernetes.io/name=felis,app.kubernetes.io/component=postgres --timeout=2m >/dev/null 2>&1 || true
}

# recover_stuck_helm_release clears what an interrupted install, upgrade or uninstall left of the Helm release $1 in the namespace $2.
recover_stuck_helm_release() {
  local release="$1" ns="$2" status changed controllers started="$SECONDS" limit=1200 waiting=""
  controllers="$(controller_count)"
  while read -r status changed < <(helm_record "$release" "$ns") && [[ "$status" =~ ^(pending-|uninstalling$) ]]; do
    [ "$controllers" -gt 1 ] && [ $(( $(date +%s) - ${changed:-0} )) -lt "$limit" ] && [ $(( SECONDS - started )) -lt "$limit" ] || break
    [ -n "$waiting" ] || log "the Helm release ${release} is ${status}, so another controller may still be working on it; waiting for up to $(( limit / 60 )) minutes..."
    waiting=1
    sleep 5
  done
  case "$status" in
    pending-install|uninstalling)
      log "an install or uninstall of ${release} was interrupted (${status}); installing over what it left..."
      [ "$release" != felis ] || remove_felis_programs || return 1
      # Without its records Helm installs the release anew and takes over the objects that are still there.
      /usr/local/bin/k3s kubectl -n "$ns" delete secret -l "owner=helm,name=${release}"
      ;;
    pending-upgrade|pending-rollback)
      # Deleting the unfinished revision's record lets this run upgrade from the last revision without re-applying an older manifest.
      log "an upgrade of ${release} was interrupted (${status}); discarding its unfinished Helm revision..."
      /usr/local/bin/k3s kubectl -n "$ns" delete secret -l "owner=helm,name=${release},status=${status}"
      ;;
  esac
}

# install_longhorn keeps the controllers' volumes as Longhorn replicas; worker volumes stay on the default local-path class.
install_longhorn() {
  local chart="${WORK_DIR}/longhorn-${LONGHORN_VERSION}.tgz" controller=felis.node-restriction.kubernetes.io/role=controller apply
  apply="$(helm_apply_flag)"
  download "https://github.com/longhorn/charts/releases/download/longhorn-${LONGHORN_VERSION}/longhorn-${LONGHORN_VERSION}.tgz" -o "$chart" \
    || die "failed to download the Longhorn ${LONGHORN_VERSION} chart"
  verify_sha256 "$chart" "$LONGHORN_CHART_SHA256" "Longhorn chart ${LONGHORN_VERSION}"
  recover_stuck_helm_release longhorn longhorn-system || die "could not clear the interrupted Helm release longhorn; rerun this installer once k3s answers"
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
  phase "准备多副本存储 (Longhorn)" "Setting up replicated storage (Longhorn)"
  install_iscsi
  install_longhorn
fi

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
  local release stored="" nodes
  release="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get secret -l owner=helm,name=felis -o name --request-timeout=30s)" \
    || die "could not read the Helm release felis; rerun this installer"
  [ -z "$release" ] || stored="$(helm get values felis -n "$NAMESPACE" -o json)" \
    || die "could not read the values of the Helm release felis; rerun this installer"
  nodes="$(/usr/local/bin/k3s kubectl get nodes -o jsonpath='{range .items[*]}{range .status.addresses[*]}{.address}{"\n"}{end}{end}')" \
    || die "could not read the addresses of the k3s nodes; rerun this installer"
  {
    sed -n 's/.*"serverEgressDenyCIDRs":\[\([^]]*\)\].*/\1/p' <<< "$stored" | tr -d '" ' | tr ',' '\n'
    {
      printf '%s\n' "${PUBLIC_ADDRESS_ARGS[@]+"${PUBLIC_ADDRESS_ARGS[@]##*=}"}"
      ip -o addr show scope global 2>/dev/null | awk '$3 == "inet" || $3 == "inet6" { split($4, a, "/"); print a[1] }'
      printf '%s\n' "$nodes"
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

# download_proxy_args prints Helm flags that give the downloads of Pods the proxy of this run, or the one k3s uses while the release has no such setting.
download_proxy_args() {
  local proxy="$PROXY" file="${WORK_DIR}/https-proxy" values=""
  if [ "$PROXY_GIVEN" = "false" ]; then
    proxy="$(saved_proxy)"
    [ -n "$proxy" ] || return 0
    ! release_installed || values="$(helm get values felis -n "$NAMESPACE" -o json 2>/dev/null)" || return 0
    [[ ! "$values" =~ \"downloads\":\{[^}]*\"httpsProxy\":\"[^\"] ]] || return 0
  fi
  ! is_loopback_proxy "$proxy" || proxy=""
  # A file keeps the password out of the process list and needs no escaping.
  printf '%s' "$proxy" > "$file"
  printf '%s\n' --set-file "downloads.httpsProxy=${file}"
}

# docker_mirror_args prints Helm flags that give the copy of the Java runtimes the Docker Hub mirror k3s uses on this host.
docker_mirror_args() {
  local mirror="$DOCKER_MIRROR"
  [ -n "$mirror" ] || mirror="$(mirror_of '^docker[.]io$' | sed -nE '0,/http/s|^ *- *"?(https?://[A-Za-z0-9.-]+(:[0-9]+)?)/?"?$|\1|p')"
  [ -n "$mirror" ] || return 0
  [ "$mirror" != none ] && ! is_loopback_proxy "$mirror" || mirror=""
  printf '%s\n' --set-string "downloads.dockerMirror=${mirror}"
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
  recover_stuck_helm_release felis "$NAMESPACE" || return 1
  apply_chart_crds "$chart" || return 1
  apply="$(helm_apply_flag)"
  # The chart's notes are for users of Helm, so only their warnings are shown; Helm's own errors go to stderr.
  helm upgrade --install felis "$chart" \
    --namespace "$NAMESPACE" --create-namespace \
    --reset-then-reuse-values \
    ${apply:+"$apply"} "$@" | sed -n 's/^WARNING: /[felis] &/p'
}

# restore_reclaim_policies gives the volumes that an uninstall set to Retain the reclaim policy it noted on them.
restore_reclaim_policies() {
  local volumes pv policy
  volumes="$(/usr/local/bin/k3s kubectl get pv \
    -o jsonpath='{range .items[?(@.status.phase=="Bound")]}{.metadata.name} {.metadata.annotations.felis\.lolicon\.best/reclaim-policy}{"\n"}{end}')" \
    || { log "WARNING: could not list the volumes, so those an uninstall set to Retain keep their directories when their servers are deleted; run this install command again."; return 0; }
  while read -r pv policy; do
    [ -n "$policy" ] || continue
    /usr/local/bin/k3s kubectl patch pv "$pv" \
      -p "{\"metadata\":{\"annotations\":{\"felis.lolicon.best/reclaim-policy\":null}},\"spec\":{\"persistentVolumeReclaimPolicy\":\"${policy}\"}}" >/dev/null \
      || log "WARNING: could not set the volume ${pv} back to ${policy}; run this install command again."
  done <<< "$volumes"
}

# announce_mode names the mode this run deploys, as far as the chart values $1 of $2 have it; Helm would ignore a mode the chart does not know.
announce_mode() {
  local values="$1" version="$2"
  if ha_installed; then
    grep -q '^controllerHA:' <<< "$values" \
      || die "the controllers of this cluster are highly available, and Felis ${version} has no such mode; rerun with --dev, or with the --version of a release that has it. Felis was not changed"
    log "the controllers are highly available; deploying in multi-node mode with replicated volumes."
  elif [ "${#DISTRIBUTED_ARGS[@]}" -gt 0 ] && grep -q '^distributed:' <<< "$values"; then
    log "a worker node has joined; deploying in multi-node mode."
  elif [ "${#DISTRIBUTED_ARGS[@]}" -gt 0 ]; then
    log "WARNING: a worker node has joined, but Felis ${version} has no multi-node mode, so all servers stay on this controller."
  fi
}

# warn_pull_failures prints the last three image downloads that failed in the past ten minutes, and fails when there are none.
warn_pull_failures() {
  local since failures
  since="$(date -u -d '-10 min' +%Y-%m-%dT%H:%M:%SZ)"
  failures="$({ /usr/local/bin/k3s kubectl -n "$NAMESPACE" get events --field-selector type=Warning --request-timeout=10s \
    -o jsonpath='{range .items[*]}{.lastTimestamp} {.message}{"\n"}{end}' 2>/dev/null || true; } \
    | sort | awk -v since="$since" '$1 >= since && /pull|sandbox image/ { sub(/^[^ ]+ /, ""); if (!seen[$0]++) print }' | tail -n 3)"
  [ -n "$failures" ] || return 1
  warn_both "some images could not be downloaded:" "部分镜像下载失败："
  printf '%s\n' "$failures"
}

# die_on_pull_failures stops with failed image downloads as the reason for what $1 (in Chinese $2) says, and returns when there are none.
die_on_pull_failures() {
  local docs=https://docs.felismc.com
  warn_pull_failures || return 0
  die_both "$1: this host could not download the images above. Check that it reaches registry-1.docker.io and ghcr.io, or use a proxy or a mirror of Docker Hub: ${docs}/en/guide/deployment#proxy" \
    "$2：本机无法下载上面列出的镜像。请检查能否访问 registry-1.docker.io 与 ghcr.io，或使用代理与 Docker Hub 加速地址：${docs}/guide/deployment#proxy"
}

# deploy_chart installs one published chart after checking that it pins its image by digest and, for a release, names that release.
deploy_chart() {
  local version="$1" release="$2" dir chart app_version values
  shift 2
  dir="$(mktemp -d -p "$WORK_DIR")"
  helm pull "$CHART_OCI" --version "$version" -d "$dir" >/dev/null || die "could not pull the Felis chart ${version} from ${CHART_OCI}"
  chart="$(find "$dir" -maxdepth 1 -name '*.tgz' -print -quit)"
  app_version="$(helm show chart "$chart" | awk '$1 == "appVersion:" { gsub(/"/, "", $2); print $2; exit }')"
  values="$(helm show values "$chart")"
  if { [ -n "$release" ] && [ "$app_version" != "$release" ]; } || ! grep -Eq '^  digest: "?sha256:[0-9a-f]{64}"?$' <<< "$values"; then
    die "the chart ${version} at ${CHART_OCI} names release '${app_version}' or leaves its image unpinned; refusing to install it"
  fi
  announce_mode "$values" "$app_version"
  if [ -s "${WORK_DIR}/https-proxy" ] && ! grep -q '^downloads:' <<< "$values"; then
    warn_both "Felis ${app_version} downloads server software, mods and Java runtimes without a proxy; a later release or --dev is needed to download them through one" \
      "Felis ${app_version} 下载服务端软件、模组与 Java 运行环境时不使用代理；需要经代理下载时，请安装更新的版本或使用 --dev"
  fi
  if [ -n "$DOCKER_MIRROR" ] && [ "$DOCKER_MIRROR" != none ] && ! grep -q '^  dockerMirror:' <<< "$values"; then
    warn_both "Felis ${app_version} downloads the Java runtimes from Docker Hub itself; a later release or --dev is needed to download them from the mirror" \
      "Felis ${app_version} 直接从 Docker Hub 下载 Java 运行环境；需要经加速地址下载时，请安装更新的版本或使用 --dev"
  fi
  if ! run_helm "$chart" "$@"; then
    die_on_pull_failures "Helm deployment of ${chart##*/} failed" "Helm 部署 ${chart##*/} 失败"
    die "Helm deployment of ${chart##*/} failed; see the Helm output above"
  fi
  restore_reclaim_policies
}

phase "部署 Felis" "Deploying Felis"
WORKER_INSTALL=""
mapfile -t PUBLIC_ADDRESS_ARGS < <(public_address_args)
egress_deny="$(server_egress_deny_args)" || exit 1
mapfile -t EGRESS_DENY_ARGS < <(printf '%s' "$egress_deny")
mapfile -t DISTRIBUTED_ARGS < <(distributed_args)
HELM_EULA_ARGS=()
if [ "$ACCEPT_EULA" = "true" ]; then
  HELM_EULA_ARGS=(--set "velocity.lobbyEula=true")
fi
mapfile -t DOWNLOAD_ARGS < <(download_proxy_args; docker_mirror_args)
# The empty image.tag clears a tag kept from an earlier install.
HELM_ARGS=(--set-string image.tag= "${EGRESS_DENY_ARGS[@]}" "${PUBLIC_ADDRESS_ARGS[@]+"${PUBLIC_ADDRESS_ARGS[@]}"}" "${DISTRIBUTED_ARGS[@]+"${DISTRIBUTED_ARGS[@]}"}" "${HELM_EULA_ARGS[@]+"${HELM_EULA_ARGS[@]}"}")
HELM_ARGS+=("${DOWNLOAD_ARGS[@]+"${DOWNLOAD_ARGS[@]}"}")
if [ "$CHANNEL" = "dev" ]; then
  log "deploying Felis (dev) via Helm..."
  # Builds of main publish charts 0.0.0-main.<UTC timestamp> that pin their images by digest; the range excludes release charts.
  deploy_chart '>=0.0.0-main.0 <0.0.0-n' "" "${HELM_ARGS[@]}"
  WORKER_INSTALL="curl -fsSL https://raw.githubusercontent.com/${FELIS_REPO}/main/deploy/install.sh | sudo bash -s -- --worker --dev"
else
  log "deploying Felis (${CHANNEL}) via Helm..."
  deploy_chart "${CHANNEL#v}" "$CHANNEL" "${HELM_ARGS[@]}"
  worker_sha="$(download -m 30 --retry 1 "https://github.com/${FELIS_REPO}/releases/download/${CHANNEL}/SHA256SUMS" | release_sum "felis-linux-${arch}" || true)"
  if [[ "$worker_sha" =~ ^[0-9a-f]{64}$ ]]; then
    WORKER_INSTALL="curl -fsSL https://raw.githubusercontent.com/${FELIS_REPO}/${CHANNEL}/deploy/install.sh | sudo bash -s -- --worker --version ${CHANNEL} --cli-sha256 ${worker_sha}"
  else
    log "WARNING: could not read the ${CHANNEL} worker CLI checksum; 'felis node token' will not print a pinned worker install command."
  fi
fi

WORKER_COMMAND="${WORKER_INSTALL:-curl -fsSL https://raw.githubusercontent.com/${FELIS_REPO}/main/deploy/install.sh | sudo bash -s -- --worker}"

install_controller_cli_wrapper
link_host_commands

# report_old_mirrors names the nodes that still pull from the registry address in the mirror $1 when this run replaced it.
report_old_mirrors() {
  local workers
  [ "$HA_MODE" != "join" ] && [ "$1" != "$(mirror_of '^registry[.]')" ] || return 0
  workers="$(/usr/local/bin/k3s kubectl get nodes -l '!node-role.kubernetes.io/control-plane' -o jsonpath='{.items[*].metadata.name}' 2>/dev/null || true)"
  if [ -n "$workers" ]; then
    log "WARNING: the platform's registry has a new address, which these workers need before servers can start on them: ${workers// /, }"
    log "  give it to each one by running on it: ${WORKER_COMMAND}"
  fi
  [ "$(controller_count)" -le 1 ] || log "WARNING: the other controllers need the new address of the platform's registry too; run this install command on each of them."
}

mirror_before="$(mirror_of '^registry[.]')"
configure_registry_mirror
report_old_mirrors "$mirror_before"

# api_updated succeeds when at least one Ready Pod of felis-api belongs to the version just deployed.
api_updated() {
  local generation observed replicas updated ready
  IFS='|' read -r generation observed replicas updated ready < <(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get deploy felis-api \
    -o jsonpath='{.metadata.generation}|{.status.observedGeneration}|{.status.replicas}|{.status.updatedReplicas}|{.status.readyReplicas}{"\n"}' 2>/dev/null) || return 1
  [ "$generation" = "$observed" ] && [ "${updated:-0}" -ge 1 ] && [ "${ready:-0}" -gt "$(( ${replicas:-0} - ${updated:-0} ))" ]
}

# report_postgres prints the log of a database that is not Ready, because felis-api starts only after it.
report_postgres() {
  local state logs
  state="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get deploy felis-postgres -o jsonpath='ready={.status.readyReplicas}' 2>/dev/null || true)"
  [ "$state" = "ready=" ] || return 0
  logs="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" logs deploy/felis-postgres --all-containers --tail=20 2>/dev/null || true)"
  log "felis-api waits for PostgreSQL, which is not Ready${logs:+; its recent logs:}"
  [ -z "$logs" ] || printf '%s\n' "$logs"
}

wait_for_api_ready() {
  local state last_state="" logged_state="" pulls_named=0 next=$(( SECONDS + 60 )) deadline=$(( SECONDS + 1200 ))
  log "waiting for felis-api to become Ready..."
  while [ "$SECONDS" -lt "$deadline" ]; do
    if api_updated; then
      log "felis-api is Ready."
      return 0
    fi
    state="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get pods -l app.kubernetes.io/component=api --no-headers 2>/dev/null | awk '{print $1 ":" $3}' | tr '\n' ' ' || true)"
    if [ -n "$state" ] && [ "$state" != "$last_state" ]; then
      log "pod status: ${state}"
      last_state="$state"
    fi
    if [[ "$state" == *CrashLoopBackOff* ]] && [ "$state" != "$logged_state" ]; then
      logged_state="$state"
      log "WARNING: felis-api pod hit error state (${state}); recent logs:"
      /usr/local/bin/k3s kubectl -n "$NAMESPACE" logs deploy/felis-api --all-containers --tail=20 2>/dev/null || true
      report_postgres
    fi
    if [ "$SECONDS" -ge "$next" ]; then
      next=$(( SECONDS + 60 ))
      if [ "$pulls_named" = 0 ] && warn_pull_failures; then
        pulls_named=1
      fi
      log "仍在下载镜像或启动，网络较慢时需要更长时间 / still downloading images or starting; this takes longer on a slow network"
    fi
    sleep 3
  done
  log "current pods:"
  /usr/local/bin/k3s kubectl -n "$NAMESPACE" get pods || true
  warn_firewall
  die_on_pull_failures "felis-api did not become Ready in time" "felis-api 未能及时就绪"
  report_postgres
  die_both "felis-api did not become Ready in time. Solve any problem named above; if there is none, images may still be downloading, so run this command again in a few minutes" \
    "felis-api 未能及时就绪。上面列出问题时，请先处理；没有列出时，镜像可能仍在下载，请在几分钟后重新运行安装命令"
}

phase "等待面板启动" "Waiting for the panel to start"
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
  log "  update each one by running on it: ${WORKER_COMMAND}"
}

report_lagging_workers

# report_worker_firewalls names what the workers of the cluster have to open for a controller that has just joined.
report_worker_firewalls() {
  local workers address
  [ "$HA_MODE" = "join" ] || return 0
  workers="$(/usr/local/bin/k3s kubectl get nodes -l '!node-role.kubernetes.io/control-plane' -o jsonpath='{.items[*].metadata.name}' 2>/dev/null || true)"
  address="$(/usr/local/bin/k3s kubectl get node "$(controller_node_name)" -o jsonpath='{.status.addresses[?(@.type=="InternalIP")].address}' 2>/dev/null || true)"
  address="${address%% *}"
  [ -n "$workers" ] && [ -n "$address" ] || return 0
  log "WARNING: the firewall of each worker must admit 8472/udp and 10250/tcp from this controller (${address}), or players who enter here cannot reach its servers: ${workers// /, }"
  log "  on a worker with firewalld or ufw, run: ${WORKER_COMMAND} --peer ${address}"
}

report_worker_firewalls

# daily_backup_recent succeeds when a daily database backup finished within the last day; one more would push out the oldest of those kept.
daily_backup_recent() {
  local since now
  since="$(date -u -d '-1 day' +%Y-%m-%dT%H:%M:%SZ)"
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  {
    /usr/local/bin/k3s kubectl -n "$NAMESPACE" get cronjob felis-db-backup -o jsonpath='{.status.lastSuccessfulTime}{" scheduled\n"}'
    /usr/local/bin/k3s kubectl -n "$NAMESPACE" get jobs -o jsonpath='{range .items[*]}{.status.completionTime}{" "}{.spec.template.spec.containers[0].args}{"\n"}{end}'
  } 2>/dev/null | awk -v since="$since" -v now="$now" '/^[0-9]/ && ($2 == "scheduled" || /"-label","daily"/) && $1 >= since && $1 <= now { recent = 1 } END { exit !recent }'
}

# wait_for_runtimes follows the first copy of the Java runtimes, the Job $1, for up to ten minutes; a cluster that has them does not wait.
wait_for_runtimes() {
  local run="$1" state deadline=$(( SECONDS + 600 ))
  state="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get cronjob felis-build-tools -o jsonpath='{.status.lastSuccessfulTime}' --request-timeout=10s 2>/dev/null || true)"
  [ -z "$state" ] || return 0
  log "正在下载服务器所需的 Java 运行环境，最多等待 10 分钟……"
  log "downloading the Java runtimes that servers need; this step waits for up to 10 minutes..."
  while [ "$SECONDS" -lt "$deadline" ]; do
    state="$(/usr/local/bin/k3s kubectl -n "$NAMESPACE" get job "$run" -o jsonpath='{.status.conditions[?(@.status=="True")].type}' --request-timeout=10s 2>/dev/null || true)"
    case "$state" in
      *Complete*) log "the Java runtimes are in place."; return 0 ;;
      *Fail*) break ;;
    esac
    sleep 5
  done
  RUNTIMES_MISSING=true
}

# report_missing_runtimes says how to go on without the Java runtimes, which no server can be created without.
report_missing_runtimes() {
  local logs="sudo k3s kubectl -n ${NAMESPACE} logs -l app.kubernetes.io/component=build-tools --tail=50"
  [ "$RUNTIMES_MISSING" = "true" ] || return 0
  warn_both "the Java runtimes have not been downloaded completely, and a server can be created only once its runtime is in place. See the progress and the errors with: ${logs}" \
    "Java 运行环境尚未全部下载完成，服务器须在所需的运行环境就绪后才能创建。查看进度与错误：${logs}"
  log "  主机可以访问 registry-1.docker.io 后，执行 sudo felis mirror-build-tools 重试；使用代理与 Docker Hub 加速地址的方法：https://docs.felismc.com/guide/deployment#proxy"
  log "  once this host reaches registry-1.docker.io, try again with: sudo felis mirror-build-tools; to use a proxy or a mirror of Docker Hub, see https://docs.felismc.com/en/guide/deployment#proxy"
}

# Run the nightly jobs once now: servers need the Java runtimes, and the panel starts with a backup and a version record.
RUNTIMES_RUN=""
RUNTIMES_MISSING=false
for job in felis-build-tools felis-db-backup felis-update-check; do
  /usr/local/bin/k3s kubectl -n "$NAMESPACE" get cronjob "$job" >/dev/null 2>&1 || continue
  if [ "$job" = "felis-db-backup" ] && daily_backup_recent; then
    log "the daily database backup of the last 24 hours stays the newest one; no further one is made now."
    continue
  fi
  run="${job}-install-$(date +%s)"
  if ! /usr/local/bin/k3s kubectl -n "$NAMESPACE" create job "$run" --from="cronjob/${job}" >/dev/null; then
    log "WARNING: could not start ${job} now; it runs on its schedule."
  elif [ "$job" = "felis-build-tools" ]; then
    RUNTIMES_RUN="$run"
  fi
done
[ -z "$RUNTIMES_RUN" ] || wait_for_runtimes "$RUNTIMES_RUN"

warn_small_host
warn_unsynced_clock

printf '\n'
report_public_ports

printf '\n'
running="$(installed_version)"
log "Felis${running:+ ${running}} 正在运行，常用命令："
log "Felis${running:+ ${running}} is running. Useful commands:"
log "  sudo felis status                 # 查看运行状态 / check the status of the platform"
log "  sudo felis doctor                 # 执行健康检查 / run every health check"
log "  sudo felis logs                   # 查看面板日志 / follow the log of the panel"
log "  sudo felis node token             # 生成工作节点的接入令牌 / create a token for a worker node"
log "  sudo felis setup-link -new-link   # 所有者尚未设置登录方式时，重新生成设置链接 / create a new setup link while the owner has no sign-in method"
log "使用文档 / Documentation: https://docs.felismc.com (English: https://docs.felismc.com/en/)"

# report_saved_address names the public address an earlier --public-ip saved, which links keep after the address of this host changes.
report_saved_address() {
  local saved detected="${PUBLIC_ADDRESS_ARGS[1]:-}"
  detected="${detected#access.detectedAddress=}"
  [ -z "$PUBLIC_IP" ] || return 0
  saved="$({ helm get values felis -n "$NAMESPACE" -o json 2>/dev/null || true; } | sed -n 's/.*"publicAddress":"\([^"]*\)".*/\1/p')"
  [ -n "$saved" ] && [ "$saved" != "none" ] && [ "$saved" != "$detected" ] || return 0
  log "未设置域名时的链接以及额外端口使用公网地址 ${saved}，该地址由先前的 --public-ip 保存。"
  log "links without a domain and extra ports use the public address ${saved}, saved from an earlier --public-ip."
  if [ -n "$detected" ]; then
    log "警告：云服务商提供的公网地址为 ${detected}。需要更换时，请附加 --public-ip ${detected} 重新运行安装命令。"
    log "WARNING: the cloud provider reports ${detected}. To change the saved address, rerun this installer with --public-ip ${detected}."
    return 0
  fi
  log "公网 IP 已变化时，请附加 --public-ip <新公网 IP> 重新运行安装命令。"
  log "if the public IP has changed, rerun this installer with --public-ip <new public IP>."
}

report_saved_address
report_missing_runtimes
report_missing_mirror k3s
/usr/local/bin/felis setup-link \
  || die_both "Felis is running, but the setup link could not be created. Solve the problem shown above, then run: sudo felis setup-link" \
    "Felis 已在运行，但未能生成设置链接。请处理上面显示的问题，然后执行：sudo felis setup-link"
}

main "$@"
