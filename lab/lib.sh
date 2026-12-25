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

say() { printf '\n\033[1m=== %s  %s\033[0m\n' "$(date +%T)" "$*"; }
note() { printf -- '- %s\n' "$*" | tee -a "$OUT/results.txt"; }

# check TITLE COMMAND... records whether the command succeeds and goes on either way.
check() {
  local title="$1" start=$SECONDS
  shift
  if "$@" > "$OUT/last.txt" 2>&1; then
    PASS=$((PASS + 1))
    note "PASS ($((SECONDS - start))s) $title"
  else
    local rc=$?
    FAIL=$((FAIL + 1))
    note "FAIL ($((SECONDS - start))s, rc $rc) $title"
    tail -n 25 "$OUT/last.txt" | sed 's/^/      /' | tee -a "$OUT/results.txt"
  fi
}

refused() { ! "$@"; }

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

# typed MACHINE ANSWER COMMAND gives the command a terminal and types the answer.
typed() {
  local host="$1" answer="$2"
  shift 2
  { sleep "${TYPE_DELAY:-20}"; printf '%s\n' "$answer"; sleep 600; } | timeout 900 "${SSH[@]}" -tt "tester@$(ip_of "$host")" "bash -lc $(printf %q "$*"); exit" &
  local pid=$!
  wait "$pid"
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
  on "$1" 'cat /etc/os-release | head -4; uname -r; free -m | sed -n 2,3p; df -h / | tail -1; stat -f -c %T /sys/fs/cgroup'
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
      on "$host" 'sudo apt-get update -q >/dev/null; sudo apt-get install -yq ufw curl tar >/dev/null; sudo ufw allow OpenSSH >/dev/null || sudo ufw allow 22/tcp; sudo ufw allow 25565/tcp; sudo ufw allow 30443/tcp; sudo ufw allow from 10.42.0.0/16; sudo ufw allow from 10.43.0.0/16; sudo ufw --force enable'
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
    grep -qE '^curl: \(22\).*50[0-9]' "$OUT/$log.log" || break
    sleep 10
  done
  tail -n 12 "$OUT/$log.log"
  return $rc
}

use_host() { export FELIS_BASE="https://$(ip_of "$1"):30443"; }
felis() { python3 "$HERE/felis.py" "$@"; }

# first_run LOG redeems the setup link the installer printed and gives the Owner a password.
first_run() {
  local token
  token="$(grep -oE 'setup#token=[A-Za-z0-9_-]+' "$OUT/$1.log" | tail -1)"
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

# ping_mc HOST [PORT] [VHOST] asks for the server list entry.
ping_mc() { python3 "$HERE/mc.py" "$@"; }

# settled MACHINE waits until no pod is in trouble.
settled() {
  local end=$((SECONDS + ${2:-300})) bad=start
  while ((SECONDS < end)); do
    bad="$(root "$1" "k3s kubectl get pods -A --no-headers 2>&1 | awk '\$4 != \"Running\" && \$4 != \"Completed\" || (\$4 == \"Running\" && split(\$3, r, \"/\") && r[1] != r[2])'")"
    [ -z "$bad" ] && return 0
    sleep 5
  done
  echo "$bad"
  return 1
}

dump() {
  local host="$1"
  root "$host" '
    export KUBECONFIG=/etc/rancher/k3s/k3s.yaml
    k3s kubectl get nodes -o wide; k3s kubectl get pods,pvc,jobs -A -o wide; k3s kubectl get minecraftservers -A
    k3s kubectl get events -A --sort-by=.lastTimestamp | tail -n 80
    for d in felis-api felis-operator felis-velocity; do echo "#### $d"; k3s kubectl -n felis logs "deploy/$d" --all-containers --tail=300; done
    journalctl -u k3s -u k3s-agent -n 200 --no-pager
    free -m; df -h; swapon --show; dmesg | tail -n 40
  ' > "$OUT/dump-$host.txt" 2>&1 || true
}

finish() {
  say "$PASS passed, $FAIL failed"
  cat "$OUT/results.txt"
  { echo "### $SCENARIO: $PASS passed, $FAIL failed"; cat "$OUT/results.txt"; } >> "${GITHUB_STEP_SUMMARY:-/dev/null}"
  [ "$FAIL" -eq 0 ]
}
