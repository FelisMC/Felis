# shellcheck shell=bash
# ha IMAGE1 IMAGE2 IMAGE3: three controllers; one dies, all lose power, one leaves for good.
. "$HERE/cluster.sh"
if sudo fallocate -l 12G /mnt/lab.swap; then
  sudo chmod 600 /mnt/lab.swap
  sudo mkswap -q /mnt/lab.swap
  sudo swapon /mnt/lab.swap
fi
say "boot three machines"
machine c1 "$1" 11 4864 3 180G
machine c2 "$2" 12 4864 3 180G
machine c3 "$3" 13 4864 3 180G
prepare_host c1 & prepare_host c2 & prepare_host c3 & wait
controllers=(c1 c2 c3)
panel=c1
use_host c1

# at_panel sends the requests to the controller that serves the panel now and signs the Owner in there.
at_panel() {
  local h
  for h in "$panel" "${controllers[@]}"; do
    [ "$(curl -sk -m 3 -o /dev/null -w '%{http_code}' "https://$(ip_of "$h"):30443/")" = 200 ] || continue
    [ "$h" != "$panel" ] || return 0
    use_host "$h"
    timeout 20 python3 "$HERE/felis.py" owner || return 1
    panel="$h"
    return 0
  done
  echo "no controller serves the panel"
  return 1
}

# felis looks for the panel before every request, because it moves between the controllers.
felis() { at_panel >&2 && python3 "$HERE/felis.py" "$@"; }

panel_back() { at_panel && timeout 20 python3 "$HERE/felis.py" owner; }

runs() { felis wait "$1" Running 15; }

# add_controller NEW HAVE... follows steps 2 to 4 of installing the controllers.
add_controller() {
  local new="$1" have peers=""
  shift
  for have in "$@"; do
    if uses_ufw "$have"; then
      check "open $have for $new" on "$have" "sudo ufw allow from $(ip_of "$new") to any port 6443,2379:2380,10250 proto tcp; sudo ufw allow from $(ip_of "$new") to any port 8472 proto udp"
    else
      check "open $have for $new" on "$have" "sudo felis node allow-controller $(ip_of "$new")"
    fi
    if uses_ufw "$new"; then
      check "open $new for $have" on "$new" "sudo ufw allow from $(ip_of "$have") to any port 6443,2379:2380,10250 proto tcp; sudo ufw allow from $(ip_of "$have") to any port 8472 proto udp"
    fi
    peers="$peers --peer $(ip_of "$have")"
  done
  root "$1" 'cat /var/lib/rancher/k3s/server/token' | root "$new" 'umask 077; cat > /root/server.token'
  check "$new joins as a controller" install_felis "$new" "install-$new" "--dev --join-controller --server https://$(ip_of "$1"):6443 --token-file /root/server.token $peers"
  root "$new" 'rm -f /root/server.token'
}

# volumes_whole HOST wants every replicated volume in use with all its copies.
volumes_whole() {
  local volumes
  volumes="$(root "$1" 'k3s kubectl -n longhorn-system get volumes.longhorn.io --no-headers -o custom-columns=N:.metadata.name,S:.status.state,R:.status.robustness')"
  echo "$volumes"
  awk '$2 == "attached" { used++; if ($3 != "healthy") bad = 1 } END { exit (bad || !used) }' <<< "$volumes"
}

# ready_nodes HOST NUMBER
ready_nodes() {
  local nodes
  nodes="$(root "$1" 'k3s kubectl get nodes --no-headers')"
  echo "$nodes"
  [ "$(awk '$2 == "Ready"' <<< "$nodes" | wc -l)" -eq "$2" ]
}

# entry_open HOST... wants the players' entry on every controller named.
entry_open() {
  local h
  for h in "$@"; do
    ping_mc "$(ip_of "$h")" || { echo "$h does not answer players"; return 1; }
  done
}

accounts_have() { felis api main GET /api/v1/users | head -1 | jq -e --arg name "$1" 'any(.users[]; .username == $name)'; }

say "three controllers by the docs"
check "first controller" install_felis c1 install-c1 "--dev --ha"
check "panel answers" panel_up 420
check "first run" first_run install-c1
add_controller c2 c1
add_controller c3 c1 c2
check "three controllers are ready" within 120 ready_nodes c1 3
check "every workload is ready" settled c1 900
on c1 'sudo felis node list; sudo felis status'
check "the panel answers on a controller" at_panel
note "the panel answers on $panel"
check "the game port answers on every controller" within 60 entry_open c1 c2 c3
check "every volume has its copies" within 900 volumes_whole c1
check "doctor" doctor c1

victim="$(root c1 'k3s kubectl -n felis get pods -o wide --no-headers' | awk '/^felis-postgres-/ && $3 == "Running" {print $7; exit}')"
note "the database is on ${victim:-an unknown controller}"
victim="${victim:-c1}"
home=c1 survivor=c2
[ "$victim" != c1 ] || home=c2
[ "$victim" = c1 ] || survivor=c1
others=()
for h in c1 c2 c3; do [ "$h" = "$victim" ] || others+=("$h"); done

say "a server on $home"
check "create" felis mksrv one paper 26.3 1Gi 2Gi "$home"
never_idle one
check "it runs" awake one 600
check "marker" felis put one marker.txt "kept"
check "an account created just before the failure" felis mkuser late admin
game_pod() { root "$survivor" 'k3s kubectl -n minecraft get pod one-0 -o jsonpath="{.metadata.uid} {.status.containerStatuses[*].restartCount}"'; }
one="$(game_pod)"
sleep 30

say "the controller that runs the database dies"
cut="$(date -u +%FT%TZ)" start=$SECONDS
power_off "$victim"
while :; do
  date
  timeout 40 "${SSH[@]}" "root@$(ip_of "$survivor")" 'k3s kubectl get nodes; k3s kubectl -n felis get pods -o wide; k3s kubectl get volumeattachments'
  sleep 10
done > "$OUT/outage.txt" 2>&1 3>&- 4>&- &
watcher=$!
check "the Owner can sign in again within four minutes" within 240 panel_back
check "the panel comes back" within 780 panel_back
note "sign-in worked $((SECONDS - start))s after the power cut, on $panel"
root "$survivor" "k3s kubectl get node $victim -o jsonpath='{.spec.taints}'; k3s kubectl -n felis logs -l app.kubernetes.io/component=controller-watch --prefix --tail=50" > "$OUT/controller-watch.txt" 2>&1
check "players reach the platform on the other controllers" within 120 entry_open "${others[@]}"
root "$survivor" 'k3s kubectl -n longhorn-system logs -l app=longhorn-manager --tail=600 --prefix; k3s kubectl -n longhorn-system logs -l app=csi-attacher --tail=300 --prefix' > "$OUT/longhorn-outage.txt" 2>&1
check "the account created just before is there" accounts_have late
check "the server on $home kept running" test "$(game_pod)" = "${one:-none}"
check "the panel shows it running" within 120 runs one
check "its files can be read" within 180 felis expect one marker.txt "kept"
names_lost() { local report; report="$(on "$survivor" 'sudo felis doctor' 2>&1)"; grep -E "critical +node/$victim/" <<< "$report"; }
check "doctor names the lost controller" within 300 names_lost
# watchdog_ran wants a finished check that started after the power cut.
watchdog_ran() {
  root "$survivor" 'k3s kubectl -n felis get jobs -o json' |
    jq -e --arg cut "$cut" 'any(.items[]; (.metadata.name | startswith("felis-watchdog-")) and .metadata.creationTimestamp > $cut and (.status.succeeded // 0) > 0)'
}
check "the watchdog runs while a controller is lost" within 420 watchdog_ran
dump "$survivor" outage
kill "$watcher"

say "it comes back"
power_on "$victim"
wait_ssh "$victim" 300
check "three controllers are ready" within 300 ready_nodes "$survivor" 3
check "every volume gets its copies back" within 900 volumes_whole "$survivor"
check "every workload is ready" settled "$survivor" 600
check "the server still runs" runs one
# keeps_volumes WITNESS NODE succeeds when WITNESS sees that the platform leaves NODE its volumes.
keeps_volumes() {
  local taints
  taints="$(root "$1" "k3s kubectl get node $2 -o json")" || return 1
  ! jq -r '.spec.taints[]?.value' <<<"$taints" | grep controller-lost
}
check "the returned controller may use its volumes again" within 120 keeps_volumes c1 "$victim"

say "only k3s stops on the controller with the database"
stalled="$(root c1 'k3s kubectl -n felis get pods -o wide --no-headers' | awk '/^felis-postgres-/ && $3 == "Running" {print $7; exit}')"
note "the database is on ${stalled:-an unknown controller}"
stalled="${stalled:-c2}"
root "$stalled" 'systemctl stop k3s'
sleep 150
witness=c1
[ "$stalled" != c1 ] || witness=c2
note "its state seen from $witness: $(root "$witness" "k3s kubectl get node $stalled --no-headers; k3s kubectl get node $stalled -o jsonpath='{.spec.taints}'" | tr '\n' ' ')"
check "a machine that still answers keeps its volumes" keeps_volumes "$witness" "$stalled"
root "$stalled" 'systemctl start k3s'
check "the panel comes back once k3s runs" within 420 panel_back
check "every workload is ready" settled "$witness" 600

say "everything loses power at once"
for h in c1 c2 c3; do power_off "$h"; done
for h in c1 c2 c3; do power_on "$h"; done
for h in c1 c2 c3; do wait_ssh "$h" 400; done
start=$SECONDS
check "the panel comes back" within 720 panel_back
note "sign-in worked $((SECONDS - start))s after the machines answered, on $panel"
dump c1 all-lost-power
check "every workload is ready" settled c1 600
check "the server runs again" within 420 runs one
check "its world is whole" within 60 felis expect one marker.txt "kept"
check "players reach the platform on every controller" within 60 entry_open c1 c2 c3

say "an update, one controller after the other"
for h in c1 c2 c3; do check "rerun the installer on $h" install_felis "$h" "rerun-$h"; done
check "the panel answers" within 300 panel_back
check "doctor" within 420 doctor c1

say "the database is damaged"
root c1 'k3s kubectl -n felis create job lab-recover-backup --from=cronjob/felis-db-backup && k3s kubectl -n felis wait --for=condition=complete job/lab-recover-backup --timeout=5m'
bundle="$(root c1 'k3s kubectl -n felis logs job/lab-recover-backup' | sed -n 's|.*/\(felis-db-[^/ ]*\.tar\).*|\1|p' | tail -1)"
check "back the database up" test -n "$bundle"
root c1 'k3s kubectl -n felis exec deploy/felis-postgres -c postgres -- sh -c '\''dd if=/dev/zero of="$PGDATA/global/pg_control" bs=8192 count=1 conv=notrunc && kill -QUIT 1'\'
check "recover the database" on c1 "sudo felis db recover -yes $bundle"
check "the panel comes back" within 420 panel_back
check "every workload is ready" settled c1 600
check "the account is still there" accounts_have late
check "the server still runs" runs one

say "remove a controller for good"
check "a server on c3" felis mksrv two paper 26.3 1Gi 2Gi c3
never_idle two
check "it runs" awake two 600
check "marker" felis put two marker.txt "kept by hand"
check "uninstall c3" uninstall_felis c3 uninstall-c3 "--remove-k3s --yes"
check "k3s is gone from it" root c3 '! command -v k3s && ! systemctl is-active k3s'
check "the server on c3 saved its world first" root c3 'find /var/lib/felis/retained -path "*/logs/latest.log" -exec grep -h "All RegionFile I/O tasks to complete" {} + | grep .'
check "its world is kept for copying by hand" root c3 'find /var/lib/felis/retained -name marker.txt | grep .'
check "the uninstaller says where" grep -F '/var/lib/felis/retained' "$OUT/uninstall-c3.log"
check "delete the node" on c1 'sudo k3s kubectl delete node c3'
for h in c1 c2; do
  if uses_ufw "$h"; then
    check "take back the firewall rules on $h" on "$h" "sudo ufw delete allow from $(ip_of c3) to any port 6443,2379:2380,10250 proto tcp; sudo ufw delete allow from $(ip_of c3) to any port 8472 proto udp"
  else
    check "take back the firewall rules on $h" on "$h" "sudo felis node revoke-controller $(ip_of c3)"
  fi
done
controllers=(c1 c2)
panel=c1
use_host c1
check "the panel answers on the remaining controllers" within 300 panel_back
check "players reach the platform on them" within 120 entry_open c1 c2
check "the server runs" within 420 runs one
check "its world is whole" within 60 felis expect one marker.txt "kept"
