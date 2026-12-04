#!/usr/bin/env bash
# Pure installer for Felis (installs software only; zero cluster/domain/token configuration).
#
# Controller:
#   curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash
#   curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --dev
#
# Worker (installs k3s-agent binary + felis CLI only; bind later with `sudo felis node join`):
#   curl -fsSL https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/install.sh | sudo bash -s -- --worker
set -euo pipefail

MODE="controller"
CHANNEL="${FELIS_CHANNEL:-}"
NAMESPACE="${FELIS_NAMESPACE:-felis}"
CHART_OCI="${FELIS_CHART_OCI:-oci://ghcr.io/felismc/charts/felis}"
HELM_VERSION="${HELM_VERSION:-v3.17.3}"
FELIS_REPO="${FELIS_REPO:-FelisMC/Felis}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --dev) CHANNEL="dev"; shift ;;
    --version) CHANNEL="${2:?--version requires a tag like v0.3.0}"; shift 2 ;;
    --worker) MODE="worker"; shift ;;
    -h|--help) sed -n '2,9p' "$0"; exit 0 ;;
    *) printf '[felis] unknown option: %s\n' "$1" >&2; exit 2 ;;
  esac
done

log() { printf '[felis] %s\n' "$*"; }
die() { printf '[felis] ERROR: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" -eq 0 ] || die "please run as root (e.g. via sudo)"
[ "$(uname -s)" = "Linux" ] || die "Linux host required"

arch="$(uname -m)"
case "$arch" in
  x86_64|amd64)  arch="amd64" ;;
  aarch64|arm64) arch="arm64" ;;
  *) die "unsupported architecture: $arch" ;;
esac

configure_firewalld_for_k3s() {
  if command -v firewall-cmd >/dev/null 2>&1 && systemctl is-active --quiet firewalld 2>/dev/null; then
    log "configuring firewalld for k3s and Felis ports..."
    firewall-cmd --permanent --add-port=6443/tcp --add-port=8472/udp --add-port=30443/tcp --add-port=25565/tcp >/dev/null
    firewall-cmd --permanent --zone=trusted --add-source=10.42.0.0/16 --add-source=10.43.0.0/16 >/dev/null
    firewall-cmd --reload >/dev/null
  fi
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
EOF
  cat >> /usr/local/bin/felis <<'EOF'
KUBECTL="/usr/local/bin/k3s kubectl"

parse_ttl_seconds() {
  local raw="$1" rest="$1" total=0 max_secs=3600
  [ -n "$raw" ] || return 1
  while [ -n "$rest" ]; do
    if [[ "$rest" =~ ^([0-9]{1,5})([hms])(.*)$ ]]; then
      local num=$((10#${BASH_REMATCH[1]}))
      local unit="${BASH_REMATCH[2]}"
      rest="${BASH_REMATCH[3]}"
      local mult=1
      case "$unit" in
        h) mult=3600 ;;
        m) mult=60 ;;
        s) mult=1 ;;
      esac
      total=$(( total + num * mult ))
      if [ "$total" -gt "$max_secs" ]; then
        return 1
      fi
    else
      return 1
    fi
  done
  [ "$total" -gt 0 ] && [ "$total" -le "$max_secs" ] || return 1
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
  if command -v systemd-run >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
    systemd-run --quiet --no-block --unit="felis-token-reap-${tok_id}" /usr/bin/env bash -c "$script" _ "$tok_id" "$deadline" "$existing" "$jp" >/dev/null 2>&1 || true
    return 0
  fi
  nohup bash -c "$script" _ "$tok_id" "$deadline" "$existing" "$jp" </dev/null >/dev/null 2>&1 &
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
        ttl="${2:?--ttl requires a duration <= 1h}"
        shift 2
        ;;
      --out)
        out_file="${2:?--out requires a file path}"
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

  local existing_nodes tok tok_short tok_id deadline
  existing_nodes="$(snapshot_node_names)"
  tok="$(/usr/local/bin/k3s token create --ttl "${ttl_secs}s" --description "felis-worker-join")"
  tok_short="${tok##*::}"
  tok_id="${tok_short%%.*}"
  deadline=$(( $(date +%s) + ttl_secs ))
  if [[ "$tok_id" =~ ^[a-z0-9]{6}$ ]]; then
    start_token_reaper "$tok_id" "$deadline" "$existing_nodes"
  fi

  if [ -n "$out_file" ]; then
    ( umask 077 && set -C && printf '%s\n' "$tok" > "$out_file" )
    printf 'Join token written to %s (ID %s, expires in %ss, single-use)\n' "$out_file" "$tok_id" "$ttl_secs" >&2
  else
    printf '%s\n' "$tok"
    printf 'Join token created (ID %s, expires in %ss; revoked after first worker becomes Ready).\n' "$tok_id" "$ttl_secs" >&2
  fi
  printf 'On the worker, pass the token by file or stdin (avoid --token in argv):\n' >&2
  printf '  sudo felis node join --server https://<controller-ip>:6443 --token-file /path/to/token\n' >&2
  printf '  sudo felis node join --server https://<controller-ip>:6443 --token-file -\n' >&2
}

case "${1:-}" in
  ""|-h|--help|help)
    cat <<'USAGE'
felis — Felis control-plane CLI

Usage:
  felis setup-link [-new-link]   Generate or regenerate one-time Web /setup link
  felis status                   Show control-plane pods, services and cronjobs
  felis logs [api|operator|postgres]
                                 Tail control-plane logs (default: api)
  felis node list                List cluster nodes
  felis node token [ttl] [--ttl dur] [--out file]
                                 Create a single-use worker join token (default: 10m, max: 1h)
  felis node token list|revoke <id>
                                 List or revoke active join tokens
  felis break-glass              Open emergency break-glass console
  felis version                  Show running Felis version
  felis <subcommand> [args...]   Run any felis subcommand inside deploy/felis-api
USAGE
    exit 0
    ;;
  status)
    exec $KUBECTL -n "$NS" get pods,svc,cronjobs
    ;;
  logs)
    shift
    target="${1:-api}"
    case "$target" in
      api|operator|postgres)
        shift || true
        exec $KUBECTL -n "$NS" logs -f "deploy/felis-${target}" "$@"
        ;;
      registry)
        shift || true
        exec $KUBECTL -n "$NS" logs -f deploy/registry "$@"
        ;;
      *)
        exec $KUBECTL -n "$NS" logs -f deploy/felis-api "$@"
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
    esac
    ;;
esac

if [ -t 0 ] && [ -t 1 ]; then
  exec $KUBECTL -n "$NS" exec -it deploy/felis-api -c api -- /usr/local/bin/felis "$@"
else
  exec $KUBECTL -n "$NS" exec deploy/felis-api -c api -- /usr/local/bin/felis "$@"
fi
EOF
  chmod 0755 /usr/local/bin/felis
}

install_felis_cli() {
  if [ -x /usr/local/bin/felis ]; then
    log "felis CLI already installed"
    return 0
  fi
  local url
  if [[ "$CHANNEL" == v* ]]; then
    url="https://github.com/${FELIS_REPO}/releases/download/${CHANNEL}/felis-linux-${arch}"
  else
    url="https://github.com/${FELIS_REPO}/releases/latest/download/felis-linux-${arch}"
  fi
  log "downloading felis CLI (${arch})..."
  local tmp
  tmp="$(mktemp)"
  if curl -fsSL "$url" -o "$tmp"; then
    install -m 0755 "$tmp" /usr/local/bin/felis
    rm -f "$tmp"
    return 0
  fi
  rm -f "$tmp"
  die "failed to download felis CLI from ${url}; ensure a GitHub Release exists or place felis at /usr/local/bin/felis"
}

configure_firewalld_for_k3s

if [ "$MODE" = "worker" ]; then
  if [ ! -x /usr/local/bin/k3s ]; then
    log "installing k3s agent binary (not started yet)..."
    curl -sfL https://get.k3s.io | \
      INSTALL_K3S_SELINUX_WARN=true \
      INSTALL_K3S_SKIP_START=true \
      INSTALL_K3S_SKIP_ENABLE=true \
      INSTALL_K3S_EXEC="agent" \
      sh -
  else
    log "k3s binary already installed"
  fi
  install_shell_profile
  install_felis_cli
  log "worker software installed."
  log "next step — bind this worker to your controller:"
  log "  sudo felis node join"
  log "  (or: sudo felis node join --server https://<controller-ip>:6443 --token-file /path/to/token)"
  exit 0
fi

if [ ! -f /etc/rancher/k3s/k3s.yaml ]; then
  log "installing k3s..."
  curl -sfL https://get.k3s.io | INSTALL_K3S_SELINUX_WARN=true sh -
else
  log "k3s already installed"
fi

install_shell_profile
export KUBECONFIG=/etc/rancher/k3s/k3s.yaml

label_controller_nodes() {
  local nodes n
  nodes="$(/usr/local/bin/k3s kubectl get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[*].metadata.name}' 2>/dev/null || true)"
  for n in $nodes; do
    /usr/local/bin/k3s kubectl label node "$n" \
      felis.node-restriction.kubernetes.io/role=controller \
      "felis.node-restriction.kubernetes.io/identity=${n}" \
      --overwrite >/dev/null
  done
}

log "waiting for k3s node to become Ready..."
for _ in $(seq 1 60); do
  if /usr/local/bin/k3s kubectl get nodes 2>/dev/null | grep " Ready " >/dev/null; then
    break
  fi
  sleep 2
done
/usr/local/bin/k3s kubectl get nodes | grep " Ready " >/dev/null || die "k3s node did not become Ready in time"
label_controller_nodes

if ! command -v helm >/dev/null 2>&1; then
  log "installing helm ${HELM_VERSION} (${arch})..."
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL "https://get.helm.sh/helm-${HELM_VERSION}-linux-${arch}.tar.gz" | tar -xz -C "$tmp"
  install -m 0755 "${tmp}/linux-${arch}/helm" /usr/local/bin/helm
fi

recover_stuck_helm_release() {
  local status
  status="$(helm status felis -n "$NAMESPACE" -o json 2>/dev/null | sed -n 's/.*"status":"\([^"]*\)".*/\1/p' || true)"
  case "$status" in
    pending-install|failed)
      log "previous install was interrupted (${status}); cleaning up stuck Helm release..."
      helm uninstall felis -n "$NAMESPACE" --no-hooks
      ;;
    pending-upgrade|pending-rollback)
      log "previous upgrade was interrupted (${status}); rolling back stuck Helm release..."
      helm rollback felis -n "$NAMESPACE" --no-hooks
      ;;
  esac
}

pull_felis_image() {
  local img="ghcr.io/felismc/felis:${1}"
  if [ ! -t 1 ]; then
    log "pulling ${img}..."
    /usr/local/bin/k3s crictl pull "$img"
    return 0
  fi
  local err_log
  err_log="$(mktemp)"
  /usr/local/bin/k3s crictl pull "$img" >/dev/null 2>"$err_log" &
  local pid=$!
  local start_ts elapsed ch
  start_ts="$(date +%s)"
  local spin='|/-\'
  local i=0
  while kill -0 "$pid" 2>/dev/null; do
    elapsed=$(( $(date +%s) - start_ts ))
    ch="${spin:$((i % 4)):1}"
    printf '\r[felis] pulling %s... %s (%ds)' "$img" "$ch" "$elapsed"
    i=$((i + 1))
    sleep 0.2
  done
  if wait "$pid"; then
    elapsed=$(( $(date +%s) - start_ts ))
    printf '\r[felis] pulled %s (%ds)          \n' "$img" "$elapsed"
  else
    printf '\r[felis] ERROR: failed to pull %s\n' "$img" >&2
    cat "$err_log" >&2
    rm -f "$err_log"
    return 1
  fi
  rm -f "$err_log"
}

run_helm() {
  local tag="$1"
  shift
  recover_stuck_helm_release
  pull_felis_image "$tag"
  helm upgrade --install felis "$CHART_OCI" \
    --namespace "$NAMESPACE" --create-namespace \
    --set "image.tag=${tag}" \
    "$@"
}

if [ "$CHANNEL" = "dev" ]; then
  log "deploying Felis (dev) via Helm..."
  run_helm "dev" --devel
elif [[ "$CHANNEL" == v* ]]; then
  log "deploying Felis (${CHANNEL}) via Helm..."
  run_helm "$CHANNEL" --version "${CHANNEL#v}"
else
  log "deploying Felis via Helm..."
  if ! run_helm "latest"; then
    log "no stable chart release found yet; falling back to dev channel..."
    run_helm "dev" --devel
  fi
fi

install_controller_cli_wrapper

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

log "generating one-time Web /setup link..."
/usr/local/bin/felis setup-link

log "done. Useful commands:"
log "  felis setup-link   # regenerate one-time Web /setup link"
log "  felis status       # check control-plane pods & services"
log "  felis logs         # tail felis-api logs"
log "  felis node token   # generate a worker join token"
