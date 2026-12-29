# shellcheck shell=bash
# multinode CONTROLLER_IMAGE WORKER1_IMAGE WORKER2_IMAGE: workers join, one dies, worlds move, a worker leaves and joins again.
. "$HERE/cluster.sh"
say "boot three machines"
machine ctl "$1" 11 5120 3 60G
machine w1 "$2" 12 3584 2 60G
machine w2 "$3" 13 3584 2 60G
prepare_host ctl & prepare_host w1 & prepare_host w2 & wait
use_host ctl
picture w1 1-before

# server_on NAME NODE prints the request for a new server on the node.
server_on() { echo "{\"name\":\"$1\",\"subdomain\":\"$1\",\"memory\":\"1Gi\",\"storage\":\"2Gi\",\"acceptEula\":true,\"software\":{\"type\":\"paper\",\"minecraftVersion\":\"26.3\"},\"nodeName\":\"$2\"}"; }

game_pod() { root ctl "k3s kubectl -n minecraft get pod $1-0 -o jsonpath='{.spec.nodeName} {.metadata.uid} {.status.containerStatuses[*].restartCount}'"; }

# untouched SERVER BEFORE wants the same process as before.
untouched() {
  local now
  now="$(game_pod "$1")"
  echo "before: $2, now: $now"
  [ -n "$2" ] && [ "$now" = "$2" ]
}

node_is() {
  local state
  state="$(node_state "$1")"
  echo "$1: $state"
  [ "$state" = "$2" ]
}

# copies_every MINUTES sets how often worlds on workers are copied for a failover; 0 turns it off.
copies_every() {
  local revision
  revision="$(felis api main GET /api/v1/settings/failover | head -1 | jq -r .revision)"
  felis api main PUT /api/v1/settings/failover "{\"automatic\":false,\"afterMinutes\":10,\"replicaMinutes\":$1,\"revision\":\"$revision\"}"
}

# newest_backup SERVER prints the newest backup that is no failover copy.
newest_backup() { backups_of "$1" | jq -r 'map(select(.status == "present" and .reason != "replica")) | max_by(.created_at).id // empty'; }
has_backup() { newest_backup "$1" | grep .; }

two_copies() {
  local copies
  copies="$(backups_of "$1" | jq -c 'map(select(.reason == "replica" and .status == "present") | .created_at)')"
  echo "$copies"
  jq -e 'length >= 2' <<< "$copies"
}

say "controller"
check "install the controller" install_felis ctl install-ctl
check "panel answers" panel_up 300
check "first run" first_run install-ctl
check "a server from the single-host days" felis mksrv oldie
never_idle oldie
check "it runs" awake oldie
oldie="$(game_pod oldie)"

say "two workers, one command after the other"
add_worker ctl w1
add_worker ctl w2 "--docker-mirror https://mirror.gcr.io"
for w in w1 w2; do
  for port in 8472 10250; do check "$w lets the controller in at port $port" firewall_names "$w" ctl "$port"; done
done
check "w2 has its mirror of Docker Hub and the platform's registry" root w2 "grep -F https://mirror.gcr.io /etc/rancher/k3s/registries.yaml && grep -F registry.felis.svc:5000 /etc/rancher/k3s/registries.yaml"
check "rerun the installer to turn on multi-machine mode" install_felis ctl install-ctl-2
check "panel answers" panel_up 420
check "the Owner signs in" signed_in 120
check "the running server was left alone" untouched oldie "$oldie"
felis api main GET /api/v1/nodes | head -1 | jq -c '.nodes[] | {name, role, ready, approved, k3sVersion}'
check "a server on a worker that is not approved is refused" felis refusal main POST /api/v1/servers "$(server_on early w1)" 400 'is not .*approved'
check "approve w1" approve w1
check "approve w2" approve w2
check "every workload is ready" settled ctl 300
check "doctor" doctor ctl

say "a server on each worker"
check "no copies until the worlds are prepared" copies_every 0
check "create one on w1" felis mksrv one paper 26.3 1Gi 2Gi w1
check "create two on w2" felis mksrv two paper 26.3 1Gi 2Gi w2
never_idle one
never_idle two
check "one runs" awake one 480
check "two runs" awake two 480
check "one is on w1" on_node one w1
check "two is on w2" on_node two w2
check "the panel has figures for the processor and the memory of one" within 240 shows_usage one
check "the panel has figures for the processor and the memory of two" within 240 shows_usage two
check "players get an answer for one" ping_mc "$(ip_of ctl)" 25565 one.example
check "the console of one answers" felis api main POST /api/v1/servers/one/command '{"command":"list"}'
check "progress before the copy" felis put one marker.txt "before the copy"
check "marker on two" felis put two marker.txt "on w2"

say "a worker without the rule for the kubelet, as earlier versions left it"
one="$(game_pod one)"
root w1 "ufw delete allow from $(ip_of ctl) to any port 10250 proto tcp"
check "the worker's command once more" install_felis w1 install-w1-again "--worker --dev"
check "w1 lets the controller in at port 10250 again" firewall_names w1 ctl 10250
check "the server on w1 was left alone" untouched one "$one"

say "world copies and a dead worker"
check "a copy every 15 minutes" copies_every 15
check "a failover copy of one appears" backed_up one replica 420
check "a failover copy of two appears" backed_up two replica 420
check "progress after the copy" felis put one later.txt "lost with the worker"
power_off w1
check "the panel notices the dead worker" node_lost w1
# plan_names SERVER wants the server in the plan together with the backup it would come back from.
plan_names() {
  local plan
  plan="$(felis api main GET /api/v1/nodes/w1/failover | head -1)"
  echo "$plan"
  jq -e --arg server "$1" '.lost and any(.servers[]; .name == $server and .backup != null)' <<< "$plan" >/dev/null
}
check "the failover plan names one and its backup" plan_names one
# failed_over SERVER wants the server's restore started and no server left behind.
failed_over() {
  local answer
  answer="$(felis api main POST /api/v1/nodes/w1/failover '{"targetNode":"w2","confirm":"w1"}')"
  echo "$answer"
  head -1 <<< "$answer" | jq -e --arg server "$1" 'any(.operations[]; .server == $server) and (.skipped | length) == 0' >/dev/null
}
check "fail over to w2" failed_over one
check "the failover ends well" migration_ends one succeeded 600
check "one runs again without anyone starting it" felis wait one Running 480
dump ctl failover
check "it is on w2" on_node one w2
check "the progress up to the copy is there" felis expect one marker.txt "before the copy"
check "the progress after the copy is gone, as announced" felis refusal main GET "/api/v1/servers/one/file?path=later.txt" "" 404 not_found
check "players get an answer for one" ping_mc "$(ip_of ctl)" 25565 one.example
check "the server on the controller was left alone" untouched oldie "$oldie"

say "the dead worker comes back"
power_on w1
wait_ssh w1 300
check "it is online and stays fenced" within 240 node_is w1 "ready=true approved=false fenced=true"
sleep 45
check "it is still fenced a while later" node_is w1 "ready=true approved=false fenced=true"
check "no game server runs on it" root ctl '! k3s kubectl -n minecraft get pods --field-selector spec.nodeName=w1,status.phase=Running --no-headers | grep .'
check "a new server on it is refused" felis refusal main POST /api/v1/servers "$(server_on early w1)" 400 'is not .*approved'
check "one still runs on w2" on_node one w2
check "approve it again" approve w1
check "it is back in service" within 60 node_is w1 "ready=true approved=true fenced=false"

say "backup and restore on a worker"
check "back up while running" felis api main POST /api/v1/servers/one/backup
check "the backup is listed" within 240 has_backup one
saved="$(newest_backup one)"
check "progress after the backup" felis put one marker.txt "after the backup"
check "stop" stopped one
check "restore it" felis api main POST /api/v1/servers/one/restore-backup "{\"backup_id\":\"$saved\"}"
check "the world is the one from the backup" within 300 felis expect one marker.txt "before the copy"

say "planned migration w2 to w1"
check "start the migration" migrate one w1
check "starting the server during the migration is refused" felis refusal main POST /api/v1/servers/one/wake "" 409 .
check "the migration ends well" migration_ends one succeeded
check "it stays stopped, waiting for a person" felis wait one Stopped 10
check "it starts" awake one
check "it runs on w1" on_node one w1
check "the world came along" felis expect one marker.txt "before the copy"
check "another marker" felis put one marker.txt "moved once"

say "migration back while the target loses its network"
two="$(game_pod two)"
check "stop" stopped one
check "start the migration" migrate one w2
unplug w2
sleep 90
felis api main GET /api/v1/servers/one/migrations
plug w2
check "the migration waits for the target and ends well" migration_ends one succeeded 420
dump ctl outage
check "it starts" awake one
check "it runs on w2" on_node one w2
check "the world is whole" felis expect one marker.txt "moved once"
check "the panel shows two running again" felis wait two Running 180
check "two kept running through the outage" untouched two "$two"
check "stop one" stopped one
check "a move to the node it is on is refused" within 120 felis refusal main POST /api/v1/servers/one/migrations '{"targetNode":"w2"}' 400 bad_node

say "k3s restarts on the controller during a migration"
for target in w1 w2; do
  check "start the migration to $target" migrate one "$target"
  sleep 4
  root ctl 'systemctl restart k3s'
  check "the migration ends well" migration_ends one succeeded 420
done
check "the world is still whole" within 60 felis expect one marker.txt "moved once"

say "the target stays away for longer than five minutes"
check "start the migration" migrate one w1
unplug w1
check "the migration fails" migration_ends one failed 720
op="$(felis api main GET /api/v1/servers/one/migrations | head -1 | jq -r .id)"
check "a retry before the target is back is refused" within 60 felis refusal main POST "/api/v1/servers/one/migrations/$op/retry" "" 503 node_unavailable
check "a start before a retry is refused" felis refusal main POST /api/v1/servers/one/wake "" 409 .
plug w1
check "w1 is back" within 240 node_is w1 "ready=true approved=true fenced=false"
check "retry" within 120 felis api main POST "/api/v1/servers/one/migrations/$op/retry"
check "the migration ends well" migration_ends one succeeded
check "and back to w2" migrate one w2
check "the migration ends well" migration_ends one succeeded
check "the world is still whole" within 60 felis expect one marker.txt "moved once"

say "worker reboots with a running server"
check "a new server on w1" felis mksrv three paper 26.3 1Gi 2Gi w1
never_idle three
check "a move before its first start is refused" within 60 felis refusal main POST /api/v1/servers/three/migrations '{"targetNode":"w2"}' 409 no_world_volume
check "it runs" awake three 480
check "marker" felis put three marker.txt "on w1"
three="$(game_pod three)"
reboot_vm w1
started_again() { ! untouched three "$three"; }
check "three was started again" within 300 started_again
check "three runs again" felis wait three Running 480
check "its world is whole" within 60 felis expect three marker.txt "on w1"

say "controller reboots"
two="$(game_pod two)" three="$(game_pod three)"
reboot_vm ctl
check "panel back" panel_up 420
check "the Owner signs in" signed_in 300
dump ctl after-reboot
check "every workload is ready" settled ctl 420
check "the server on the controller runs again" felis wait oldie Running 300
check "two kept running on its worker" untouched two "$two"
check "three kept running on its worker" untouched three "$three"
check "the panel shows two running" felis wait two Running 120

say "remove a worker"
check "stop three" stopped three
check "move three away" migrate three w2
check "the migration ends well" migration_ends three succeeded
check "uninstall the worker" uninstall_felis w1 uninstall-w1 "--remove-k3s --yes"
check "k3s is gone from it" root w1 '! command -v k3s && ! systemctl is-active k3s-agent && ! ls -d /var/lib/rancher/k3s'
check "delete the node" on ctl 'sudo k3s kubectl delete node w1'
check "take back the firewall rules" on ctl "sudo felis node revoke-peer $(ip_of w1)"
check "the controller admits it no more" refused firewall_names ctl w1
check "the removed worker admits the controller no more" refused firewall_names w1 ctl
picture w1 2-after
diff "$OUT/picture-w1-1-before.txt" "$OUT/picture-w1-2-after.txt" | head -60
check "two was copied again after 15 minutes" within 600 two_copies two
check "doctor with the remaining nodes" within 420 doctor ctl

say "the removed machine joins again"
add_worker ctl w1
check "rerun the installer" install_felis ctl install-ctl-3
check "panel answers" panel_up 420
check "the Owner signs in" signed_in 120
check "approve" approve w1
check "move three back" migrate three w1
check "the migration ends well" migration_ends three succeeded
check "it runs there" awake three 480
check "it is on w1" on_node three w1
check "its world is whole" felis expect three marker.txt "on w1"
