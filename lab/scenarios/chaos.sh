# shellcheck shell=bash
# chaos IMAGE PART: parts of a running platform fail; PART is services, network or host.
h=host1
part="$2"
machine "$h" "$1" 11 6144 4 40G
prepare_host "$h"
use_host "$h"
check "install" install_felis "$h" install-1
check "panel answers" panel_up 300
check "first run" first_run install-1
check "community mode with every feature" felis feature mode=community customImages=true allowSubmissions=true
check "a server" felis mksrv alpha
never_idle alpha
check "another server" felis mksrv beta
never_idle beta
check "it runs" awake alpha
check "marker" felis put alpha marker.txt "kept"
check "a backup" felis api main POST /api/v1/servers/alpha/backup
check "the backup is stored" backed_up alpha manual
check "the other server runs" awake beta
check "the other server stops" stopped beta
check "pods healthy" settled "$h" 420

game_pod() { root "$h" 'k3s kubectl -n minecraft get pod alpha-0 -o jsonpath="{.metadata.uid} {.status.containerStatuses[*].restartCount}"'; }
# untouched WHAT PICTURE checks that the running server is the same as when game_pod printed PICTURE.
untouched() { check "$1: the running server was left alone" test "$(game_pod)" = "${2:-no pod}"; }
well() {
  local before=$FAIL
  check "$1: panel" panel_up 420
  check "$1: sign-in" signed_in 420
  check "$1: pods" settled "$h" 420
  check "$1: server" felis wait alpha Running 420
  check "$1: players" ping_mc "$(ip_of "$h")"
  [ "$FAIL" = "$before" ] || dump "$h" "${1// /-}"
}

services() {
  local app before path n
  say "each control-plane pod dies"
  for app in felis-api felis-operator felis-velocity felis-postgres registry felis-artifacts; do
    before="$(game_pod)"
    check "restart $app" root "$h" "k3s kubectl -n felis rollout restart deploy/$app"
    sleep 10
    well "after $app"
    untouched "after $app" "$before"
  done

  say "the database is away for two minutes"
  before="$(game_pod)"
  root "$h" 'k3s kubectl -n felis scale deploy/felis-postgres --replicas=0'
  sleep 45
  for path in / /login /api/v1/me; do note "$path answers $(curl -sk -m 5 -o "$OUT/pg-down.txt" -w '%{http_code}' "$FELIS_BASE$path") $(head -c 160 "$OUT/pg-down.txt" | tr '\n' ' ')"; done
  check "without the database: players still get an answer" ping_mc "$(ip_of "$h")"
  sleep 75
  root "$h" 'k3s kubectl -n felis scale deploy/felis-postgres --replicas=1'
  well "database back"
  untouched "database back" "$before"

  say "cluster DNS is away while the operator restarts"
  root "$h" 'k3s kubectl -n kube-system scale deploy/coredns --replicas=0; k3s kubectl -n felis rollout restart deploy/felis-operator'
  sleep 480
  untouched "eight minutes without DNS" "$before"
  root "$h" 'k3s kubectl -n kube-system scale deploy/coredns --replicas=1'
  well "DNS back"
  untouched "DNS back" "$before"

  say "the game process is killed"
  crashes() { root "$h" 'k3s kubectl -n minecraft get pod alpha-0 -o jsonpath="{.metadata.uid} {.status.containerStatuses[?(@.name==\"minecraft\")].restartCount}"'; }
  crash_seen() { [ "$(crashes)" != "$before" ]; }
  for n in 1 2; do
    before="$(crashes)"
    check "kill $n of the game process" root "$h" '
      uid="$(k3s kubectl -n minecraft get pod alpha-0 -o jsonpath="{.metadata.uid}")"
      for p in $(pgrep -x java); do ! grep -qE "$uid|$(tr - _ <<< "$uid")" /proc/$p/cgroup || pid=$p; done
      kill -9 "$pid"'
    check "the platform restarts it after kill $n" within 180 crash_seen
    check "the server runs after kill $n" felis wait alpha Running 420
  done
  felis api main GET /api/v1/servers/alpha/events | head -c 1200
  check "the world survived the crashes" felis expect alpha marker.txt "kept"
  check "doctor" within 300 doctor "$h"
}

network() {
  local before n
  say "k3s restarts ten times during work"
  before="$(game_pod)"
  for n in 1 2 3 4 5 6 7 8 9 10; do
    felis api main POST /api/v1/servers/beta/wake >/dev/null
    sleep $((n % 4 * 3))
    root "$h" 'systemctl restart k3s'
    panel_up 300 >/dev/null
    felis api main POST /api/v1/servers/beta/stop >/dev/null
  done
  well "after ten restarts"
  untouched "after ten restarts" "$before"
  check "the other server still obeys" stopped beta
  check "the other server runs" awake beta
  check "the other server stops" stopped beta

  say "files change all the time while the disk is measured"
  before="$(game_pod)"
  check "seven minutes of changing files" root "$h" 'k3s kubectl -n minecraft exec alpha-0 -c minecraft -- sh -c "end=\$((\$(date +%s) + 420)); while [ \$(date +%s) -lt \$end ]; do mkdir -p /data/churn; for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do : > /data/churn/\$i; done; rm -rf /data/churn; done"'
  untouched "after the churn" "$before"
  check "the server runs" felis wait alpha Running 30

  say "no internet"
  # internet off|on cuts the machine off at the router, which the runner is; its neighbours stay reachable.
  internet() {
    local op=-I rule
    [ "$1" = off ] || op=-D
    for rule in "FORWARD ! -o br-lab" "INPUT -p tcp --dport 443" "INPUT -p tcp --dport 53" "INPUT -p udp --dport 53"; do
      # shellcheck disable=SC2086
      sudo iptables "$op" ${rule/ / -i br-lab } -j DROP
    done
  }
  internet off
  check "the machine is cut off" refused root "$h" 'curl -sS -m 10 -o /dev/null https://fill.papermc.io/v3/projects/paper'
  check "offline: stop" stopped alpha
  check "offline: an installed server starts" awake alpha
  check "offline: a new server is refused with the reason" felis refusal main POST /api/v1/servers \
    '{"name":"gamma","subdomain":"gamma","memory":"1Gi","storage":"2Gi","acceptEula":true,"software":{"type":"paper","minecraftVersion":"1.21.8"}}' 502 'software_metadata_unavailable.*could not be reached'
  reboot_vm "$h"
  well "offline reboot"
  internet on
  check "online again: a new server" within 300 felis mksrv gamma paper 1.21.8
  check "online again: it installs and runs" awake gamma 600
  check "it stops" stopped gamma
  check "doctor" within 420 doctor "$h"
}

host() {
  local backups since
  say "the clock jumps by 200 days and back"
  backups="$(backups_of alpha | jq -c 'map(.id) | sort')"
  root "$h" 'systemctl stop chronyd chrony systemd-timesyncd 2>/dev/null; date -s "+200 days"'
  check "the clean-up job runs while the clock is wrong" root "$h" '
    k3s kubectl -n minecraft create job jump-reaper --from=cronjob/felis-reaper
    k3s kubectl -n minecraft wait --for=condition=complete job/jump-reaper --timeout=300s; rc=$?
    k3s kubectl -n minecraft logs job/jump-reaper --tail=40
    exit $rc'
  cat "$OUT/last.txt"
  root "$h" 'date -s "-200 days"; for unit in chronyd chrony systemd-timesyncd; do ! systemctl start $unit 2>/dev/null || break; done'
  reboot_vm "$h"
  well "after the clock jump"
  backups_kept() { [ "$(backups_of alpha | jq -c --argjson old "$backups" '$old - map(.id)')" = "[]" ]; }
  check "no backup expired" backups_kept
  check "the stopped server is still there" felis wait beta Stopped 60
  check "the marker is still there" felis expect alpha marker.txt "kept"
  since="$(root "$h" 'date -u +%FT%TZ')"
  watchdog_ran() { root "$h" 'k3s kubectl -n felis get jobs -o json' | jq -e --arg since "$since" --argjson day 86400 'any(.items[]; .metadata.ownerReferences[0].name? == "felis-watchdog" and .metadata.creationTimestamp >= $since and (.metadata.creationTimestamp | fromdate) < ($since | fromdate) + $day)'; }
  check "scheduled jobs run again once the clock is right" within 900 watchdog_ran

  say "the disk runs full"
  root "$h" 'fallocate -l "$(($(df --output=avail -B1 / | tail -1) - 200000000))" /var/lib/filler; df -h / | tail -1'
  sleep 240
  note "disk full: the panel answers $(curl -sk -m 5 -o /dev/null -w '%{http_code}' "$FELIS_BASE/")"
  felis api main GET /api/v1/servers/alpha/status | head -c 600
  felis api main POST /api/v1/servers/alpha/backup
  felis api main POST /api/v1/servers/beta/wake
  sleep 60
  dump "$h" disk-full
  root "$h" 'rm -f /var/lib/filler; df -h / | tail -1'
  sleep 300
  check "after the disk was full: panel" panel_up 420
  check "after the disk was full: sign-in" signed_in 420
  check "after the disk was full: the server can be started again" awake alpha
  check "after the disk was full: the other server can be started again" awake beta
  well "after the disk was full"
  check "no backup was deleted" backups_kept
  check "the marker is still there" felis expect alpha marker.txt "kept"
  file_has() { felis api main GET "/api/v1/servers/alpha/file?path=$1" | head -1 | jq -r .content | base64 -d | grep "$2"; }
  check "server.properties is not empty" file_has server.properties level-name
  check "a new backup can be taken" felis api main POST /api/v1/servers/alpha/backup
  check "doctor" within 420 doctor "$h"
}

case "$part" in
  services|network|host) "$part" ;;
  *) echo "unknown part $part"; exit 2 ;;
esac
