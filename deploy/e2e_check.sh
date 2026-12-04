#!/bin/bash
# Run after installer install, rerun, release, and upgrade scenarios.
# A rerun must also leave the proxy running (it restarts only when what it runs changed) and keep every earlier answer.
set -euo pipefail

phase="${1:?usage: e2e_check.sh install|rerun|release|upgrade}"
export KUBECONFIG=/etc/rancher/k3s/k3s.yaml
KUBECTL=(/usr/local/bin/k3s kubectl)
PID_FILE=/var/tmp/felis-e2e-velocity.pid
fails=0

pass() { printf 'PASS %s\n' "$*"; }
fail() { printf 'FAIL %s\n' "$*"; fails=$((fails + 1)); }
check() { # label command...
  local label="$1"
  shift
  if "$@"; then pass "$label"; else fail "$label"; fi
}

check "felis version runs" sh -c '/usr/local/bin/felis version | grep "^felis " >/dev/null'

deploys=(felis-api felis-operator registry)
# A release may still run the database on the host; the upgrade moves it into felis-postgres.
if [ "$phase" != release ] || "${KUBECTL[@]}" -n felis get deploy/felis-postgres >/dev/null 2>&1; then
  deploys=(felis-postgres "${deploys[@]}")
fi
if "${KUBECTL[@]}" -n felis get deploy/felis-velocity >/dev/null 2>&1; then
  deploys+=("felis-velocity")
fi
for d in "${deploys[@]}"; do
  check "deployment ${d} is rolled out" "${KUBECTL[@]}" -n felis rollout status "deploy/${d}" --timeout=180s
done

node_ip="$(ip -4 route get 1.1.1.1 | awk '{for (i = 1; i <= NF; i++) if ($i == "src") { print $(i + 1); exit }}')"
check "the panel serves its page on the NodePort" \
  sh -c "curl -skf --retry 10 --retry-delay 3 --retry-all-errors https://${node_ip}:30443/ | grep -i '<html' >/dev/null"
# Readiness lives on the internal face only; a Service ClusterIP routes from the node.
internal="$("${KUBECTL[@]}" -n felis get svc felis-api-internal -o jsonpath='{.spec.clusterIP}:{.spec.ports[0].port}')"
check "felis-api is ready (database and cluster reachable)" \
  curl -sf --retry 10 --retry-delay 3 --retry-all-errors -o /dev/null "http://${internal}/readyz"

check "k3s is active" systemctl is-active --quiet k3s
if systemctl cat felis-node-control.service >/dev/null 2>&1; then
  check "felis-node-control is active" systemctl is-active --quiet felis-node-control
fi
if systemctl cat felis-velocity.service >/dev/null 2>&1; then
  check "felis-velocity is active" systemctl is-active --quiet felis-velocity
fi
# pod_psql runs one statement in the database's pod, over its socket, as the felis role on
# the felis database.
pod_psql() {
  "${KUBECTL[@]}" -n felis exec -i deploy/felis-postgres -c postgres -- \
    psql -X -q -At -v ON_ERROR_STOP=1 -U felis -d felis -c "$1"
}

psql_rolsuper() {
  pod_psql "SELECT rolsuper FROM pg_roles WHERE rolname = 'felis'"
}

# Verify restore refusal under live clients, safety backup, migration, and successful control-plane restart.
restore_drill() { # dir bundle
  local dir="$1" bundle="$2" out rc
  local sel="app.kubernetes.io/part-of=felis-control-plane,app.kubernetes.io/component in (api,operator)"
  if ! pod_psql "INSERT INTO platform_settings (key, value) VALUES ('e2e_restore_drill', '1')" >/dev/null; then
    fail "write a row after the bundle"
    return
  fi
  rc=0
  out="$(/usr/local/bin/felis db restore -dir "$dir" -yes "$bundle" 2>&1)" || rc=$?
  if [ "$rc" -eq 1 ] && grep -q "other clients are connected to the database" <<<"$out"; then
    pass "felis db restore refuses while the control plane is connected"
  else
    fail "felis db restore refuses while the control plane is connected (exit ${rc}): ${out}"
  fi

  "${KUBECTL[@]}" -n felis scale deployment felis-api felis-operator --replicas=0 >/dev/null
  for _ in $(seq 60); do
    [ -z "$("${KUBECTL[@]}" -n felis get pods -l "$sel" -o name)" ] && break
    sleep 2
  done
  rc=0
  out="$(/usr/local/bin/felis db restore -dir "$dir" -yes "$bundle" 2>&1)" || rc=$?
  if [ "$rc" -eq 0 ]; then
    pass "felis db restore replays the bundle with the control plane scaled to 0"
  else
    fail "felis db restore replays the bundle with the control plane scaled to 0 (exit ${rc}): ${out}"
  fi
  check "the restore dropped the row written after the bundle" \
    test "$(pod_psql "SELECT count(*) FROM platform_settings WHERE key = 'e2e_restore_drill'")" = 0
  check "the restore kept the database it replaced in a pre-restore bundle" \
    sh -c "ls '${dir}' | grep -- '-pre-restore\.tar\$' >/dev/null"
  check "felis migrate up runs on the restored database" \
    /usr/local/bin/felis migrate up -config /etc/felis/felis.host.toml
  "${KUBECTL[@]}" -n felis scale deployment felis-api felis-operator --replicas=1 >/dev/null
  for d in felis-api felis-operator; do
    check "deployment ${d} is rolled out again after the restore" "${KUBECTL[@]}" -n felis rollout status "deploy/${d}" --timeout=180s
  done
  check "felis-api is ready on the restored database" \
    curl -sf --retry 10 --retry-delay 3 --retry-all-errors -o /dev/null "http://${internal}/readyz"
}

# Verify backup bundles in host mode, or verify Helm-mode setup-link, policies, cronjobs and DB role.
if [ -f /etc/felis/felis.host.toml ]; then
  if [ "$phase" != release ]; then
    check "the host's own postgresql is stopped" sh -c '! systemctl is-active --quiet postgresql'
    bundle_dir="$(mktemp -d)"
    if out="$(/usr/local/bin/felis db backup -dir "$bundle_dir" -state-dir "" -no-servers 2>&1)"; then
      bundle="$(printf '%s\n' "$out" | sed -n 's/^felis db backup: wrote //p' | tail -n 1)"
      check "felis db backup writes a bundle that verifies" /usr/local/bin/felis db verify "$bundle"
      # A rerun keeps what the install left; the install and the upgrade restore it.
      [ "$phase" = rerun ] || restore_drill "$bundle_dir" "$bundle"
    else
      fail "felis db backup writes a bundle: ${out}"
    fi
    rm -rf "$bundle_dir"
    check "felis-offsite.timer is not installed without an [offsite] bucket" test ! -e "/etc/systemd/system/felis-offsite.timer"
    check "felis-build-tools CronJob exists" "${KUBECTL[@]}" -n felis get cronjob/felis-build-tools >/dev/null
  fi
else
  check "felis setup-link issues a fragment token URL" sh -c '/usr/local/bin/felis setup-link | grep -q "/setup#token="'
  check "minecraft default-deny NetworkPolicy exists" "${KUBECTL[@]}" -n minecraft get netpol/felis-default-deny-ingress >/dev/null
  check "minecraft server-egress NetworkPolicy exists" "${KUBECTL[@]}" -n minecraft get netpol/felis-server-egress >/dev/null
  check "felis postgres-ingress NetworkPolicy exists" "${KUBECTL[@]}" -n felis get netpol/felis-postgres-ingress >/dev/null
  check "felis registry-ingress NetworkPolicy exists" "${KUBECTL[@]}" -n felis get netpol/felis-registry-ingress >/dev/null
  check "felis-build egress NetworkPolicy exists" "${KUBECTL[@]}" -n felis-build get netpol/felis-build-egress >/dev/null
  for cj in felis-db-backup felis-watchdog felis-update-check; do
    check "CronJob ${cj} exists" "${KUBECTL[@]}" -n felis get "cronjob/${cj}" >/dev/null
  done
  check "felis postgres role is non-superuser" sh -c 'test "$(psql_rolsuper)" = f'
fi
# Run an actual reaper Job because accepted templates may reference missing ServiceAccounts or Secrets.
if [ "$phase" != release ]; then
  reaper_job="felis-e2e-reaper-${phase}"
  "${KUBECTL[@]}" -n minecraft delete job "$reaper_job" --ignore-not-found >/dev/null
  if "${KUBECTL[@]}" -n minecraft create job --from=cronjob/felis-reaper "$reaper_job" >/dev/null; then
    check "the reaper CronJob runs to completion" \
      "${KUBECTL[@]}" -n minecraft wait --for=condition=complete "job/${reaper_job}" --timeout=180s
    "${KUBECTL[@]}" -n minecraft delete job "$reaper_job" --ignore-not-found >/dev/null
  else
    fail "a Job can be created from the reaper CronJob"
  fi
fi

# A status ping is the proxy's own answer (ping passthrough is off), so it proves the JRE,
# Velocity and its config without a login gate or a Mojang account.
ping_proxy() {
  python3 - <<'EOF'
import json, socket, struct, sys

def varint(n):
    out = b""
    n &= 0xFFFFFFFF
    while True:
        b, n = n & 0x7F, n >> 7
        if n:
            out += bytes([b | 0x80])
        else:
            return out + bytes([b])

def read_varint(s):
    n = 0
    for i in range(5):
        b = s.recv(1)
        if not b:
            raise EOFError("connection closed")
        n |= (b[0] & 0x7F) << (7 * i)
        if not b[0] & 0x80:
            return n
    raise ValueError("varint too long")

host, port = "127.0.0.1", 25565
s = socket.create_connection((host, port), timeout=10)
hs = varint(0) + varint(767) + varint(len(host)) + host.encode() + struct.pack(">H", port) + varint(1)
s.sendall(varint(len(hs)) + hs + varint(1) + varint(0))
read_varint(s)
read_varint(s)
size = read_varint(s)
data = b""
while len(data) < size:
    chunk = s.recv(size - len(data))
    if not chunk:
        raise EOFError("short status response")
    data += chunk
print(json.loads(data)["version"]["name"])
EOF
}
# The installer returns once the unit is started; the JVM binds the port a few
# seconds later.
if "${KUBECTL[@]}" -n felis get deploy/felis-velocity >/dev/null 2>&1 || systemctl cat felis-velocity.service >/dev/null 2>&1; then
  for _ in $(seq 30); do
    if version="$(ping_proxy 2>&1)"; then
      break
    fi
    sleep 2
  done
  if version="$(ping_proxy 2>&1)"; then
    pass "the proxy answers a status ping (${version})"
  else
    fail "the proxy answers a status ping: ${version}"
  fi

  if "${KUBECTL[@]}" -n felis get deploy/felis-velocity >/dev/null 2>&1; then
    pid="$("${KUBECTL[@]}" -n felis get pods -l app.kubernetes.io/component=velocity -o jsonpath='{.items[0].metadata.uid}')"
  else
    pid="$(systemctl show -p MainPID --value felis-velocity)"
  fi
  case "$phase" in
    install | release) printf '%s\n' "$pid" > "$PID_FILE" ;;
    rerun)
      if [ "$pid" = "$(cat "$PID_FILE" 2>/dev/null)" ]; then
        pass "the rerun left the proxy running (${pid})"
      else
        fail "the rerun restarted the proxy ($(cat "$PID_FILE" 2>/dev/null || echo '?') -> ${pid}) though nothing it runs changed"
      fi
      ;;
    upgrade) ;; # a new release may well change what the proxy runs
    *) fail "unknown phase ${phase}" ;;
  esac
fi

if [ "$fails" -eq 0 ]; then
  echo "ALL PASS (${phase})"
else
  echo "${fails} FAILED (${phase})"
  exit 1
fi
