# ha IMAGE1 IMAGE2 IMAGE3: three controllers, then one after the other fails.
. "$HERE/cluster.sh"
sudo fallocate -l 12G /mnt/lab.swap 2>/dev/null && sudo chmod 600 /mnt/lab.swap && sudo mkswap -q /mnt/lab.swap && sudo swapon /mnt/lab.swap
say "boot three machines"
machine c1 "$1" 11 4864 3 180G
machine c2 "$2" 12 4864 3 180G
machine c3 "$3" 13 4864 3 180G
prepare_host c1 & prepare_host c2 & prepare_host c3 & wait
use_host c1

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

say "three controllers by the docs"
check "first controller" install_felis c1 install-c1 "--dev --ha"
check "panel answers" panel_up 420
check "first run" first_run install-c1
add_controller c2 c1
add_controller c3 c1 c2
check "pods healthy" settled c1 900
on c1 'sudo felis node list; sudo felis status'
check "sudo felis doctor" on c1 'sudo felis doctor'
for h in c1 c2 c3; do
  check "panel through $h" curl -skf -m 10 -o /dev/null "https://$(ip_of $h):30443/"
  check "game port on $h" ping_mc "$(ip_of $h)"
done
replicas() { root "$1" 'k3s kubectl -n longhorn-system get volumes.longhorn.io --no-headers -o custom-columns=N:.metadata.name,S:.status.state,R:.status.robustness'; }
volumes_healthy() {
  local end=$((SECONDS + ${2:-900}))
  while ((SECONDS < end)); do
    replicas "$1" | awk '$2 == "attached" && $3 != "healthy" { bad = 1 } END { exit bad }' && return 0
    sleep 10
  done
  replicas "$1"
  return 1
}
check "every volume has its copies" volumes_healthy c1 900

say "a server"
check "create" felis mksrv one paper 26.3 1Gi 2Gi c2
felis api main POST /api/v1/servers/one/wake
check "running" felis wait one Running 600
check "marker" felis put one marker.txt "kept"
check "backup" felis api main POST /api/v1/servers/one/backup
sleep 60

up_on_any() {
  local end=$((SECONDS + ${1:-300})) h
  while ((SECONDS < end)); do
    for h in c1 c2 c3; do
      [ "$(curl -sk -m 4 -o /dev/null -w '%{http_code}' "https://$(ip_of $h):30443/api/v1/me")" = 401 ] && { use_host "$h"; echo "$h answers after $((SECONDS - end + ${1:-300}))s"; return 0; }
    done
    sleep 2
  done
  return 1
}

say "the controller that runs the database dies"
victim="$(root c1 'k3s kubectl -n felis get pod -l app.kubernetes.io/component=postgres -o jsonpath="{.items[0].spec.nodeName}" 2>/dev/null || k3s kubectl -n felis get pods -o wide | awk "/postgres/ {print \$7}"' | head -1)"
note "the database is on ${victim:-unknown}"
[ -n "$victim" ] || victim=c1
survivor=c1; [ "$victim" = c1 ] && survivor=c2
power_off "$victim"
start=$SECONDS
sleep 5
check "the panel answers again" up_on_any 420
cat "$OUT/last.txt"
use_host "$survivor"
login_again() { local end=$((SECONDS + 420)); while ((SECONDS < end)); do python3 "$HERE/felis.py" owner && return 0; sleep 4; done; return 1; }
check "sign-in works (database is back)" login_again
note "sign-in worked $((SECONDS - start))s after the power cut"
check "the server list is complete" felis api main GET /api/v1/servers/one
check "players reach the proxy on $survivor" ping_mc "$(ip_of $survivor)"
on "$survivor" 'sudo felis status'
on "$survivor" 'sudo felis doctor'

say "it comes back"
power_on "$victim"
wait_ssh "$victim" 300
check "three controllers ready" bash -c "for i in \$(seq 60); do n=\$(ssh -i $LAB/key -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR root@$(ip_of $survivor) 'k3s kubectl get nodes --no-headers' | grep -cw Ready); [ \"\$n\" = 3 ] && exit 0; sleep 5; done; exit 1"
check "volumes get their copies back" volumes_healthy "$survivor" 1200
check "pods healthy" settled "$survivor" 600
check "server runs again" felis wait one Running 600
check "its world is whole" felis expect one marker.txt "kept"

say "everything loses power at once"
for h in c1 c2 c3; do power_off $h; done
for h in c1 c2 c3; do power_on $h; done
for h in c1 c2 c3; do wait_ssh $h 400; done
check "the panel answers again" up_on_any 900
use_host c1
check "sign-in works" login_again
check "pods healthy" settled c1 900
check "server runs again" felis wait one Running 600
check "world whole" felis expect one marker.txt "kept"

say "upgrade path: rerun on each controller"
for h in c1 c2 c3; do check "rerun on $h" install_felis $h "rerun-$h"; done
check "panel" up_on_any 300
check "doctor" on c1 'sudo felis doctor'

say "remove a controller for good"
check "uninstall c3" on c3 "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --remove-k3s --yes"
check "delete the node" on c1 'sudo k3s kubectl delete node c3'
check "platform still answers" up_on_any 120
