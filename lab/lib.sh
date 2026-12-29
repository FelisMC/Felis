# shellcheck shell=bash disable=SC2034
# Shared by the scenarios; sourced by run.sh.
LAB=/var/lib/lab
OUT="$LAB/out"
NET=10.77.0
RAW=https://raw.githubusercontent.com/FelisMC/Felis/main/deploy
SSH=(ssh -i "$LAB/key" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=5 -o ServerAliveInterval=10 -o ServerAliveCountMax=6)
export HUNT_ROOT="$LAB/api"
mkdir -p "$HUNT_ROOT"/{jars,secrets} 2>/dev/null || { sudo mkdir -p "$HUNT_ROOT"/{jars,secrets}; sudo chown -R "$(id -u)" "$HUNT_ROOT"; }
PASS=0
FAIL=0
CHECKING=""

say() { printf '\n\033[1m=== %s  %s\033[0m\n' "$(date +%T)" "$*"; }
note() { printf -- '- %s\n' "$*" | tee -a "$OUT/results.txt"; }

# check TITLE COMMAND... records whether the command succeeds and goes on either way.
check() {
  local title="$1" start=$SECONDS
  CHECKING="$title"
  shift
  : > "$OUT/last.txt"
  if "$@" >> "$OUT/last.txt" 2>&1; then
    PASS=$((PASS + 1))
    note "PASS ($((SECONDS - start))s) $title"
  else
    local rc=$?
    FAIL=$((FAIL + 1))
    note "FAIL ($((SECONDS - start))s, rc $rc) $title"
    tail -n 25 "$OUT/last.txt" | sed 's/^/      /' | tee -a "$OUT/results.txt"
    api_errors $((SECONDS - start + 10)) | sed 's/^/      api: /' | tee -a "$OUT/results.txt"
  fi
}

# api_errors SECONDS prints what felis-api logged as an error in the last seconds, where the scenario has one machine with an API.
api_errors() {
  [ -e "$LAB/${h:-host1}.conf" ] || return 0
  timeout 20 "${SSH[@]}" "root@$(ip_of "${h:-host1}")" \
    "k3s kubectl -n felis logs deploy/felis-api --all-containers --since=$1s 2>/dev/null | grep -E 'unmapped|level=ERROR|status=5|file Job ended' | tail -n 5 | cut -c1-400" 2>/dev/null || true
}

refused() { ! "$@"; }

# within SECONDS COMMAND... repeats the command until it succeeds.
within() {
  local end=$((SECONDS + $1))
  shift
  until "$@"; do
    ((SECONDS < end)) || return 1
    sleep 5
  done
}

ip_of() { awk -v n="$NET" '{ print n "." $4 }' "$LAB/$1.conf"; }

# on MACHINE COMMAND runs a command line as an ordinary sudo user in a login shell, the way a reader pastes it.
on() {
  local host="$1"
  shift
  "${SSH[@]}" "tester@$(ip_of "$host")" "bash -lc $(printf %q "$*")"
}

root() {
  local host="$1"
  shift
  "${SSH[@]}" "root@$(ip_of "$host")" "$*"
}

# typed MACHINE ANSWER COMMAND gives the command a terminal, types the answer and ends with the command.
typed() {
  local host="$1" answer="$2"
  shift 2
  timeout 900 "${SSH[@]}" -tt "tester@$(ip_of "$host")" "bash -lc $(printf %q "$*")" \
    < <(sleep "${TYPE_DELAY:-20}"; printf '%s\n' "$answer"; exec sleep 900 2>/dev/null)
}

wait_ssh() {
  local host="$1" end=$((SECONDS + ${2:-300}))
  while ((SECONDS < end)); do
    "${SSH[@]}" "root@$(ip_of "$host")" true 2>/dev/null && return 0
    sleep 3
  done
  echo "$host does not answer on ssh"
  tail -n 40 "$LAB/$host.console" 2>/dev/null
  return 1
}

machine() {
  sudo bash "$HERE/vm.sh" create "$@"
  sudo chown "$(id -u)" "$LAB"
  wait_ssh "$1" 300
  root "$1" 'cloud-init status --wait >/dev/null 2>&1; true'
  [ ! -e "$LAB/source/tls.crt" ] || use_source "$1"
  on "$1" 'cat /etc/os-release | head -4; uname -r; free -m | sed -n 2,3p; df -h / | tail -1; stat -f -c %T /sys/fs/cgroup'
}

# use_source MACHINE sends the machine's own downloads to the runner, which serves the branch under test under the documented addresses.
use_source() {
  root "$1" 'cat > /tmp/lab-source.crt' < "$LAB/source/tls.crt"
  root "$1" "
    for dir in /usr/local/share/ca-certificates /etc/pki/ca-trust/source/anchors /etc/pki/trust/anchors /etc/ca-certificates/trust-source/anchors; do
      [ ! -d \$dir ] || install -m 644 /tmp/lab-source.crt \$dir/lab-source.crt
    done
    if command -v update-ca-trust; then update-ca-trust; else update-ca-certificates; fi
    for file in /etc/hosts /etc/cloud/templates/hosts.*.tmpl; do
      [ ! -f \$file ] || echo '$NET.1 ghcr.io github.com raw.githubusercontent.com' >> \$file
    done" >/dev/null
}

power_off() { sudo bash "$HERE/vm.sh" off "$1"; }
power_on() { sudo bash "$HERE/vm.sh" start "$1"; }
unplug() { sudo bash "$HERE/vm.sh" unplug "$1"; }
plug() { sudo bash "$HERE/vm.sh" plug "$1"; }

reboot_vm() {
  root "$1" 'systemctl reboot' || true
  sleep 15
  wait_ssh "$1" 300
}

# prepare_host brings a cloud image to what the requirements page asks for, with the system's usual firewall on.
prepare_host() {
  local host="$1" id
  id="$(root "$host" '. /etc/os-release; echo "$ID $VERSION_ID"')"
  case "$id" in
    rocky*|almalinux*|centos*|rhel*)
      on "$host" 'sudo dnf install -y -q tar firewalld >/dev/null && sudo systemctl enable --now firewalld'
      case "${id#* }" in
        10*) on "$host" 'sudo dnf install -y -q kernel-modules-extra >/dev/null'; reboot_vm "$host" ;;
      esac
      ;;
    fedora*) on "$host" 'sudo dnf install -y -q tar firewalld >/dev/null && sudo systemctl enable --now firewalld' ;;
    ubuntu*|debian*)
      on "$host" 'sudo apt-get -o DPkg::Lock::Timeout=300 update -q >/dev/null; sudo apt-get -o DPkg::Lock::Timeout=300 install -yq ufw curl tar >/dev/null; sudo ufw allow OpenSSH >/dev/null || sudo ufw allow 22/tcp; sudo ufw --force enable'
      ;;
    opensuse*) on "$host" 'sudo zypper -n -q install tar gzip curl >/dev/null || true' ;;
    arch*) on "$host" 'sudo pacman -Sy --noconfirm --needed tar curl >/dev/null || true' ;;
  esac
}

# picture MACHINE NAME records what the machine looks like, to compare before and after.
picture() {
  root "$1" '
    echo "## packages"; { rpm -qa || dpkg-query -W -f "\${Package}\n" || pacman -Qq; } 2>/dev/null | sort
    echo "## etc"; find /etc -xdev \( -type f -o -type l \) -printf "%p %s\n" | grep -vE "/(ld.so.cache|adjtime|resolv.conf|mtab|machine-id)|/selinux/|\.cache" | sort
    echo "## usr-local and opt"; find /usr/local /opt /usr/bin/felis /usr/bin/k3s /usr/bin/helm -xdev \( -type f -o -type l \) 2>/dev/null | sort
    echo "## var-lib"; ls -1 /var/lib /var/log 2>/dev/null | sort
    echo "## root home"; ls -A /root /home/tester
    echo "## units"; systemctl list-unit-files --no-legend 2>/dev/null | awk "{print \$1, \$2}" | sort
    echo "## listening"; ss -Hltnu | awk "{print \$1, \$5}" | sort -u
    echo "## firewall"; { firewall-cmd --list-all; firewall-cmd --zone=trusted --list-all; ufw status; } 2>/dev/null
    echo "## iptables"; { iptables-save; ip6tables-save; nft list ruleset; } 2>/dev/null | grep -vE "^#|^:|counter packets" | sort -u | grep -iE "kube|cni|flannel|felis|10\.4[23]\." | head -40
    echo "## links"; ip -br link | awk "{print \$1}" | sed "s/@.*//" | sort
    echo "## mounts"; findmnt -rno TARGET | grep -iE "k3s|kube|containerd|felis|longhorn" | sort
    echo "## sysctl"; sysctl -n vm.swappiness net.ipv4.ip_forward fs.inotify.max_user_instances
    echo "## swap"; swapon --noheadings --show=NAME
    echo "## users"; cut -d: -f1 /etc/passwd | sort
    echo "## processes"; ps -eo comm | grep -iE "k3s|containerd|felis|velocity|java" | sort -u
  ' > "$OUT/picture-$1-$2.txt"
}

# install_felis MACHINE LOG [ARGS] pastes the documented command.
install_felis() {
  local host="$1" log="$2" args="${3---dev}" rc=1
  for _ in 1 2 3; do
    on "$host" "set -o pipefail; curl -fsSL $RAW/install.sh | sudo bash -s -- $args" > "$OUT/$log.log" 2>&1
    rc=$?
    [ "$rc" -ne 0 ] && grep -qE '^curl: \(22\).*50[0-9]' "$OUT/$log.log" || break
    sleep 10
  done
  tail -n 12 "$OUT/$log.log"
  return $rc
}

# uninstall_felis MACHINE LOG [ARGS] pastes the documented command.
uninstall_felis() {
  local rc
  on "$1" "set -o pipefail; curl -fsSL $RAW/uninstall.sh | sudo bash -s -- ${3-}" > "$OUT/$2.log" 2>&1
  rc=$?
  tail -n 25 "$OUT/$2.log"
  return $rc
}

use_host() {
  FELIS_BASE="https://$(ip_of "$1"):30443"
  export FELIS_BASE
}
felis() { python3 "$HERE/felis.py" "$@"; }

# first_run LOG redeems the setup link the installer printed and gives the Owner a password.
first_run() {
  local token
  token="$(grep -oE 'setup#token=[A-Za-z0-9_-]+' "$OUT/$1.log" | tail -1)"
  [ -n "$token" ] || { echo "$1.log holds no setup link"; return 1; }
  felis setup "${token#setup#token=}"
}

panel_up() {
  local end=$((SECONDS + ${1:-420}))
  while ((SECONDS < end)); do
    [ "$(curl -sk -m 5 -o /dev/null -w '%{http_code}' "$FELIS_BASE/")" = 200 ] && return 0
    sleep 3
  done
  echo "the panel at $FELIS_BASE does not answer"
  return 1
}

# signed_in [SECONDS] signs the Owner in as soon as the platform lets it.
signed_in() { within "${1:-420}" felis owner; }

# awake SERVER [SECONDS] starts the server, after a running backup, and waits until it runs.
awake() {
  local answer end=$((SECONDS + 120))
  until answer="$(felis api main POST "/api/v1/servers/$1/wake" 2>&1)"; do
    grep -qE 'maintenance_in_progress|"cooldown"' <<< "$answer" && ((SECONDS < end)) || break
    sleep 5
  done
  printf '%s\n' "$answer"
  felis wait "$1" Running "${2:-420}"
}

# stopped SERVER [SECONDS] stops the server and waits for it.
stopped() {
  felis api main POST "/api/v1/servers/$1/stop"
  felis wait "$1" Stopped "${2:-240}"
}

# never_idle SERVER keeps the server from hibernating while nobody plays.
never_idle() { felis api main PATCH "/api/v1/servers/$1" '{"idleStopSeconds":0}'; }

# backups_of SERVER prints the listed backups as one JSON array.
backups_of() { felis api main GET "/api/v1/backups?server=$1" | head -1 | jq -c .backups; }

# backed_up SERVER REASON [SECONDS] waits for a stored backup taken for that reason.
backed_up() {
  local list end=$((SECONDS + ${3:-300}))
  while ((SECONDS < end)); do
    list="$(backups_of "$1")"
    jq -e --arg reason "$2" 'any(.[]; .reason == $reason and .status == "present")' <<< "$list" >/dev/null 2>&1 && return 0
    sleep 5
  done
  printf '%s\n' "$list"
  return 1
}

# sink_up starts a mail relay for the machines that keeps every message in the file $BOX.
sink_up() {
  python3 "$HERE/images.py" sink "$NET.1" 2525 "$BOX" >> "$OUT/sink.log" 2>&1 &
  SINK=$!
  for _ in {1..50}; do
    (exec 3<> "/dev/tcp/$NET.1/2525") 2> /dev/null && return 0
    sleep 0.2
  done
  return 1
}

sink_down() {
  kill "$SINK" 2> /dev/null
  wait "$SINK" 2> /dev/null
  ! (exec 3<> "/dev/tcp/$NET.1/2525") 2> /dev/null
}

# game_process HOST SERVER prints the number of the game's process on the host.
game_process() {
  root "$1" "
    id=\$(k3s crictl ps -q --label io.kubernetes.pod.name=$2-0 --label io.kubernetes.container.name=minecraft | head -1)
    [ -n \"\$id\" ] && k3s crictl inspect -o go-template --template '{{.info.pid}}' \"\$id\""
}

# signal_game HOST SERVER SIGNAL sends a signal to the game's process.
signal_game() {
  local pid
  pid="$(game_process "$1" "$2")"
  echo "game process ${pid:-not found}"
  [ "${pid:-0}" -gt 1 ] && root "$1" "kill -$3 $pid"
}

# ping_mc HOST [PORT] [VHOST] asks for the server list entry.
ping_mc() { python3 "$HERE/mc.py" "$@"; }

# troubles names each workload of the JSON list on standard input that is not ready, and each kind of Job whose latest run failed.
troubles() {
  jq -r --arg known "$(cat "$OUT/failed-jobs.txt" 2>/dev/null)" '
    def id: "\(.metadata.namespace)/\(.metadata.name)";
    def owner: .metadata.ownerReferences[0]? // {};
    .items
    | (.[]
        | select(.kind == "Pod" and owner.kind != "Job" and .status.phase != "Succeeded" and .status.phase != "Failed")
        | [.status.containerStatuses[]? | select(.ready | not) | .state.waiting.reason // .state.terminated.reason // "not ready"] as $bad
        | select(.metadata.deletionTimestamp != null or .status.phase != "Running" or ($bad | length) > 0)
        | "pod \(id) \(.status.phase) \($bad | join(" "))"),
      (.[]
        | select(.kind == "Deployment" or .kind == "StatefulSet")
        | select((.status.readyReplicas // 0) < (.spec.replicas // 1))
        | "\(.kind) \(id) has \(.status.readyReplicas // 0) of \(.spec.replicas // 1) ready"),
      (.[]
        | select(.kind == "DaemonSet" and (.status.numberReady // 0) < (.status.desiredNumberScheduled // 0))
        | "DaemonSet \(id) has \(.status.numberReady // 0) of \(.status.desiredNumberScheduled) ready"),
      (map(select(.kind == "Job"))
        | group_by([.metadata.namespace, (owner.name // .metadata.name)])[]
        | max_by(.metadata.creationTimestamp)
        | select(any(.status.conditions[]?; .type == "Failed" and .status == "True"))
        | id as $id
        | select($known | split("\n") | index($id) | not)
        | "job \($id) failed")'
}

# settled MACHINE [SECONDS] waits until every workload is ready and no scheduled run failed last; a failed run counts once.
settled() {
  local end=$((SECONDS + ${2:-300})) bad
  while :; do
    if bad="$(set -o pipefail; root "$1" 'k3s kubectl get pods,jobs,deployments,statefulsets,daemonsets -A -o json' | troubles)"; then
      [ -n "$bad" ] || return 0
    else
      bad="the cluster does not list its workloads"
    fi
    ((SECONDS < end)) || break
    sleep 5
  done
  printf '%s\n' "$bad"
  sed -n 's/^job \(.*\) failed$/\1/p' <<< "$bad" >> "$OUT/failed-jobs.txt"
  return 1
}

# doctor MACHINE [KEY...] wants a finished report with no finding besides the missing mail relay and the keys named as patterns.
doctor() {
  local host="$1" allowed="alerts/(relay|recipients)" report found key
  shift
  for key in "$@"; do allowed+="|$key"; done
  report="$(on "$host" 'sudo felis doctor' 2>&1)"
  printf '%s\n' "$report"
  grep -qE '^(no problems found|checks finished: [0-9]+ problem\(s\): .*)$' <<< "$report" || { echo "the report has no end"; return 1; }
  found="$(sed -nE 's/^ {5}(critical|warning) +([^ ]+): .*/\2/p' <<< "$report" | grep -vxE "$allowed")"
  [ -z "$found" ] || { echo "unexpected: ${found//$'\n'/ }"; return 1; }
}

# dump MACHINE [NAME] saves the state of the machine as dump-MACHINE[-NAME].txt.
dump() {
  timeout 150 "${SSH[@]}" "root@$(ip_of "$1")" 'bash -s' < "$HERE/dump.sh" > "$OUT/dump-$1${2:+-$2}.txt" 2>&1 || true
}

finish() {
  say "$PASS passed, $FAIL failed"
  cat "$OUT/results.txt"
  { echo "### $SCENARIO: $PASS passed, $FAIL failed"; cat "$OUT/results.txt"; } >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
  [ "$FAIL" -eq 0 ] && [ "$PASS" -gt 0 ]
}
