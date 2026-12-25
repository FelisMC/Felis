# multinode CONTROLLER_IMAGE WORKER1_IMAGE WORKER2_IMAGE
. "$HERE/cluster.sh"
say "boot three machines"
machine ctl "$1" 11 5120 3 60G
machine w1 "$2" 12 3584 2 60G
machine w2 "$3" 13 3584 2 60G
prepare_host ctl & prepare_host w1 & prepare_host w2 & wait
use_host ctl
picture w1 1-before

say "controller"
check "install the controller" install_felis ctl install-ctl
check "panel answers" panel_up 300
check "first run" first_run install-ctl
check "a server from the single-host days" felis mksrv oldie
felis api main POST /api/v1/servers/oldie/wake
check "it runs" felis wait oldie Running 420

say "two workers, one command after the other"
add_worker ctl w1
add_worker ctl w2
check "rerun the installer to turn on multi-machine mode" install_felis ctl install-ctl-2
check "panel answers" panel_up 420
check "the running server stayed up" felis wait oldie Running 120
felis api main GET /api/v1/nodes | head -1 | jq -c '.nodes[] | {name, role, ready, approved, k3sVersion}'
check "a server on a worker that is not approved is refused" bash -c "! python3 '$HERE/felis.py' mksrv early paper 26.3 1Gi 2Gi w1"
check "approve w1" approve w1
check "approve w2" approve w2
check "pods healthy" settled ctl 300
check "sudo felis doctor" on ctl 'sudo felis doctor'

say "a server on each worker"
check "create one on w1" felis mksrv one paper 26.3 1Gi 2Gi w1
check "create two on w2" felis mksrv two paper 26.3 1Gi 2Gi w2
felis api main POST /api/v1/servers/one/wake
check "one runs" felis wait one Running 480
felis api main POST /api/v1/servers/two/wake
check "two runs" felis wait two Running 480
check "one is on w1" on_node one w1
check "players see one" ping_mc "$(ip_of ctl)" 25565 one.example
check "marker" felis put one marker.txt "first life"
check "console" felis api main POST /api/v1/servers/one/command '{"command":"list"}'
check "backup while running" felis api main POST /api/v1/servers/one/backup

say "planned migration w1 to w2"
felis api main POST /api/v1/servers/one/stop
check "stopped" felis wait one Stopped 180
sleep 20
check "start the migration" felis api main POST /api/v1/servers/one/migrations '{"targetNode":"w2"}'
check "starting it during the migration is refused" bash -c "! python3 '$HERE/felis.py' api main POST /api/v1/servers/one/wake"
check "migration finishes" migration_ends one succeeded
check "one is on w2" on_node one w2
felis api main POST /api/v1/servers/one/wake
check "it runs on w2" felis wait one Running 420
check "the world came along" felis expect one marker.txt "first life"

say "migration back while the target loses its network"
felis api main POST /api/v1/servers/one/stop
felis wait one Stopped 180
check "start the migration" felis api main POST /api/v1/servers/one/migrations '{"targetNode":"w1"}'
unplug w1
sleep 90
felis api main GET /api/v1/servers/one/migrations
plug w1
migration_ends one succeeded 600 || {
  note "the migration did not survive the outage by itself: $(python3 "$HERE/felis.py" api main GET /api/v1/servers/one/migrations | head -1 | jq -c '{state, error}')"
  id="$(python3 "$HERE/felis.py" api main GET /api/v1/servers/one/migrations | head -1 | jq -r .id)"
  check "retry" felis api main POST "/api/v1/servers/one/migrations/$id/retry"
  check "migration finishes after the retry" migration_ends one succeeded
}
felis api main POST /api/v1/servers/one/wake
check "it runs on w1 again" felis wait one Running 420
check "the world is whole" felis expect one marker.txt "first life"

say "world copies and a dead worker"
rev="$(python3 "$HERE/felis.py" api main GET /api/v1/settings/failover | head -1 | jq -r .revision)"
check "copies every 15 minutes" felis api main PUT /api/v1/settings/failover "{\"automatic\":false,\"afterMinutes\":10,\"replicaMinutes\":15,\"revision\":\"$rev\"}"
check "progress before the copy" felis put one marker.txt "second life"
end=$((SECONDS + 1200))
until python3 "$HERE/felis.py" api main GET /api/v1/servers/one/backups | grep -q replica || ((SECONDS > end)); do sleep 15; done
check "a failover copy exists" bash -c "python3 '$HERE/felis.py' api main GET /api/v1/servers/one/backups | grep -q replica"
felis api main GET /api/v1/servers/one/backups | head -c 1500
check "progress after the copy" felis put one later.txt "lost"
power_off w1
check "the panel notices the dead worker" node_lost w1
felis api main GET /api/v1/servers/one/status
check "the plan names one" bash -c "python3 '$HERE/felis.py' api main GET /api/v1/nodes/w1/failover | tee /dev/stderr | grep -q '\"one\"'"
check "fail over to w2" felis api main POST /api/v1/nodes/w1/failover '{"targetNode":"w2","confirm":"w1"}'
check "failover finishes" migration_ends one succeeded 600
check "one runs on w2" felis wait one Running 480
check "it is on w2" on_node one w2
check "the copied progress is there" felis expect one marker.txt "second life"
check "oldie kept running all the time" felis wait oldie Running 30

say "the dead worker comes back"
power_on w1
wait_ssh w1 300
sleep 90
node_state w1
is_fenced() { [[ "$(node_state "$1")" == *fenced=true ]]; }
check "it stays fenced" is_fenced w1
check "no game server runs on it" root ctl "! k3s kubectl -n minecraft get pods -o wide --no-headers | grep ' w1 ' | grep Running"
check "one still runs on w2 with one world" felis expect one marker.txt "second life"
check "approve it again" approve w1
check "a new server on it" felis mksrv three paper 26.3 1Gi 2Gi w1
felis api main POST /api/v1/servers/two/stop
felis api main POST /api/v1/servers/three/wake
check "three runs on w1" felis wait three Running 480

say "worker reboots with a running server"
reboot_vm w1
check "three runs again" felis wait three Running 480

say "controller reboots"
reboot_vm ctl
check "panel back" panel_up 420
check "pods healthy" settled ctl 420
check "servers on workers survived" felis wait one Running 300

say "remove a worker"
felis api main POST /api/v1/servers/three/stop
felis wait three Stopped 180
sleep 15
check "move three away" felis api main POST /api/v1/servers/three/migrations '{"targetNode":"w2"}'
check "moved" migration_ends three succeeded
check "uninstall the worker" on w1 "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --remove-k3s --yes"
check "delete the node" on ctl 'sudo k3s kubectl delete node w1'
if ! uses_ufw ctl; then check "revoke the firewall rule" on ctl "sudo felis node revoke-peer $(ip_of w1)"; fi
picture w1 2-after
diff "$OUT/picture-w1-1-before.txt" "$OUT/picture-w1-2-after.txt" | head -60
check "doctor is content with the remaining nodes" on ctl 'sudo felis doctor'

say "the removed machine joins again"
add_worker ctl w1
check "rerun the installer" install_felis ctl install-ctl-3
panel_up 420
check "approve" approve w1
felis api main GET /api/v1/nodes | head -1 | jq -c '.nodes[] | {name, ready, approved, fenced}'
