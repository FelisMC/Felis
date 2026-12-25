# chaos IMAGE: parts of a running platform fail, one after the other.
. "$HERE/cluster.sh"
h=host1
machine "$h" "$1" 11 6144 4 40G
prepare_host "$h"
use_host "$h"
check "install" install_felis "$h" install-1
check "panel answers" panel_up 300
check "first run" first_run install-1
check "community mode with every feature" felis feature mode=community customImages=true allowSubmissions=true
check "a server" felis mksrv alpha
check "another server" felis mksrv beta paper 26.3 1Gi 8Gi
felis api main POST /api/v1/servers/alpha/wake
check "running" felis wait alpha Running 420
check "marker" felis put alpha marker.txt "kept"
check "a backup" felis api main POST /api/v1/servers/alpha/backup
check "pods healthy" settled "$h" 420

uid() { root "$h" "k3s kubectl -n minecraft get pod ${1:-alpha}-0 -o jsonpath='{.metadata.uid}'"; }
well() {
  check "$1: panel" panel_up 420
  check "$1: sign-in" back
  check "$1: pods" settled "$h" 600
  check "$1: server" felis wait alpha Running 420
  check "$1: players" ping_mc "$(ip_of "$h")"
}
back() { local end=$((SECONDS + 420)); while ((SECONDS < end)); do python3 "$HERE/felis.py" owner && return 0; sleep 4; done; return 1; }

say "each control-plane pod dies"
for app in felis-api felis-operator felis-velocity felis-postgres registry felis-artifacts; do
  before="$(uid)"
  root "$h" "k3s kubectl -n felis rollout restart deploy/$app" || note "no deployment $app"
  well "after $app"
  check "$app: the game pod was left alone" test "$(uid)" = "$before"
done

say "the database is away for two minutes"
before="$(uid)"
root "$h" 'k3s kubectl -n felis scale deploy/felis-postgres --replicas=0'
sleep 45
for path in / /login /api/v1/me; do note "$path answers $(curl -sk -m 5 -o "$OUT/pg-down.txt" -w '%{http_code}' "$FELIS_BASE$path") $(head -c 160 "$OUT/pg-down.txt" | tr '\n' ' ')"; done
check "players still see the server list" ping_mc "$(ip_of "$h")"
sleep 75
root "$h" 'k3s kubectl -n felis scale deploy/felis-postgres --replicas=1'
well "database back"
check "database back: the game pod was left alone" test "$(uid)" = "$before"

say "cluster DNS is away while the operator restarts"
root "$h" 'k3s kubectl -n kube-system scale deploy/coredns --replicas=0; k3s kubectl -n felis rollout restart deploy/felis-operator'
sleep 480
check "DNS away: the game pod was left alone" test "$(uid)" = "$before"
root "$h" 'k3s kubectl -n kube-system scale deploy/coredns --replicas=1'
well "DNS back"

say "k3s restarts ten times during work"
for i in 1 2 3 4 5 6 7 8 9 10; do
  felis api main POST /api/v1/servers/beta/wake >/dev/null
  sleep $((i % 4 * 3))
  root "$h" 'systemctl restart k3s'
  panel_up 300 >/dev/null
  felis api main POST /api/v1/servers/beta/stop >/dev/null
done
well "after ten restarts"
felis api main POST /api/v1/servers/beta/wake
check "beta runs" felis wait beta Running 420
felis api main POST /api/v1/servers/beta/stop
check "beta stops" felis wait beta Stopped 240

say "the game process is killed"
for i in 1 2; do
  root "$h" 'pkill -9 java || pkill -9 -f paper'
  sleep 10
  check "alpha comes back after kill $i" felis wait alpha Running 420
done
felis api main GET /api/v1/servers/alpha/events | head -c 1200

say "files change all the time while the disk is measured"
root "$h" "k3s kubectl -n minecraft exec beta-0 -- true" 2>/dev/null
root "$h" 'k3s kubectl -n minecraft exec alpha-0 -c minecraft -- sh -c "end=\$((\$(date +%s) + 420)); while [ \$(date +%s) -lt \$end ]; do mkdir -p /data/churn; for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do : > /data/churn/\$i; done; rm -rf /data/churn; done" || k3s kubectl -n minecraft get pod alpha-0 -o jsonpath="{.spec.containers[*].name}"'
check "alpha survived the churn" felis wait alpha Running 30
root "$h" "k3s kubectl -n minecraft get minecraftserver alpha -o jsonpath='{.metadata.annotations}'"

say "no internet"
root "$h" "iptables -I OUTPUT ! -d $NET.0/24 -o \$(ip route show default | awk '{print \$5; exit}') -j DROP; iptables -I FORWARD ! -d $NET.0/24 -o \$(ip route show default | awk '{print \$5; exit}') ! -s $NET.0/24 -j DROP"
felis api main POST /api/v1/servers/alpha/stop
check "offline: stop" felis wait alpha Stopped 240
felis api main POST /api/v1/servers/alpha/wake
check "offline: an installed server starts" felis wait alpha Running 420
check "offline: a new server says what is wrong" felis mksrv gamma paper 1.21.8
felis api main POST /api/v1/servers/gamma/wake
sleep 120
felis api main GET /api/v1/servers/gamma/status | head -c 900
reboot_vm "$h"
root "$h" "iptables -I OUTPUT ! -d $NET.0/24 -o \$(ip route show default | awk '{print \$5; exit}') -j DROP"
well "offline reboot"
root "$h" 'iptables -D OUTPUT 1'
felis api main POST /api/v1/servers/gamma/wake
check "online again: the new server installs" felis wait gamma Running 600
felis api main POST /api/v1/servers/gamma/stop

say "the clock jumps"
before="$(uid)"
backups="$(python3 "$HERE/felis.py" api main GET /api/v1/servers/alpha/backups | head -1 | jq '.backups | length')"
root "$h" 'systemctl stop chronyd chrony systemd-timesyncd ntp 2>/dev/null; date -s "+400 days"; k3s kubectl -n minecraft create job jump-reaper --from=cronjob/felis-reaper; sleep 100; k3s kubectl -n minecraft logs job/jump-reaper --tail=30'
root "$h" 'date -s "-400 days"; systemctl start chronyd 2>/dev/null || systemctl start chrony 2>/dev/null || systemctl start systemd-timesyncd'
root "$h" 'systemctl restart k3s'
well "after the clock jump"
check "the backups are still there" bash -c "[ \"\$(python3 '$HERE/felis.py' api main GET /api/v1/servers/alpha/backups | head -1 | jq '.backups | length')\" = '$backups' ]"
check "the stopped server is still there" felis api main GET /api/v1/servers/beta
check "the marker is still there" felis expect alpha marker.txt "kept"

say "the disk runs full"
root "$h" 'fallocate -l "$(($(df --output=avail -B1 / | tail -1) - 200000000))" /var/lib/filler; df -h / | tail -1'
sleep 240
felis api main GET /api/v1/servers/alpha/status | head -c 600
note "disk full: the panel answers $(curl -sk -m 5 -o /dev/null -w '%{http_code}' "$FELIS_BASE/")"
felis api main POST /api/v1/servers/alpha/backup
felis api main POST /api/v1/servers/beta/wake
sleep 60
felis api main GET /api/v1/servers/beta/status | head -c 600
root "$h" 'k3s kubectl get pods -A --no-headers | awk "{print \$1, \$2, \$4}" | grep -v Completed; rm -f /var/lib/filler; df -h / | tail -1'
sleep 330
well "after the disk was full"
check "the marker is still there" felis expect alpha marker.txt "kept"
check "server.properties is not empty" bash -c "python3 '$HERE/felis.py' api main GET '/api/v1/servers/alpha/file?path=server.properties' | head -1 | jq -r .content | base64 -d | grep -q level-name"
check "doctor" on "$h" 'sudo felis doctor'
