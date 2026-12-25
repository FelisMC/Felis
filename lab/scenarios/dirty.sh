# shellcheck shell=bash
# dirty IMAGE KIND: installing on a machine that is not empty or not suitable.
h=host1
kind="$2"
mem=6144
[ "$kind" != small ] || mem=1900
machine "$h" "$1" 11 "$mem" 4 60G
prepare_host "$h"
use_host "$h"

# works LOG checks the result of an installation from the setup link to a server that players see.
works() {
  check "panel answers" panel_up 300
  check "first run" first_run "$1"
  if ! check_server; then dump "$h" "$1"; fi
}

check_server() {
  local before=$FAIL
  check "a server" felis mksrv alpha
  never_idle alpha
  check "it runs" awake alpha 480
  check "players see it" ping_mc "$(ip_of "$h")"
  [ "$FAIL" = "$before" ]
}

setup_link() { on "$h" 'sudo felis setup-link -new-link' | tee -a "$OUT/$1.log"; }
web_answers() { curl -fsS -m 5 -o /dev/null "http://$(ip_of "$h")/"; }
shop_runs() { root "$h" 'k3s kubectl -n shop rollout status deploy/web --timeout=60s'; }
# own_k3s [SERVER ARGS] installs k3s the way its own documentation says.
own_k3s() {
  root "$h" "
    if command -v firewall-cmd; then firewall-cmd --permanent --zone=trusted --add-source=10.42.0.0/16 --add-source=10.43.0.0/16; firewall-cmd --reload; fi
    curl -sfL https://get.k3s.io | INSTALL_K3S_EXEC='${1-}' sh -
    for i in \$(seq 60); do k3s kubectl get nodes | grep ' Ready ' && exit 0; sleep 3; done
    exit 1"
}

case "$kind" in
  small)
    check "a highly available controller is refused on a disk that is too small" refused install_felis "$h" install-0 "--dev --ha"
    check "it says what the disk needs" grep -E 'needs a disk of at least [0-9]+ GiB' "$OUT/install-0.log"
    check "it installed nothing before that" root "$h" '! command -v k3s && ! command -v helm'
    check "install with under 2 GB of memory" install_felis "$h" install-1
    root "$h" 'free -m; swapon --show'
    check "panel answers" panel_up 300
    check "first run" first_run install-1
    check "a game server is refused because the host is too small" felis refusal main POST /api/v1/servers \
      '{"name":"alpha","subdomain":"alpha","memory":"1Gi","storage":"2Gi","acceptEula":true,"software":{"type":"paper","minecraftVersion":"26.3"}}' 409 host_too_small
    check "all pods healthy" settled "$h" 420
    sleep 300
    check "the panel is still alive five minutes later" panel_up 10
    check "all pods are still healthy" settled "$h" 60
    ;;

  busy)
    root "$h" '
      if command -v dnf; then dnf install -y -q nginx; else apt-get install -yq nginx; fi
      systemctl enable --now nginx
      if command -v firewall-cmd; then firewall-cmd --permanent --add-service=http; firewall-cmd --reload; else ufw allow 80/tcp; fi
      curl -fsSL https://get.helm.sh/helm-v3.12.3-linux-amd64.tar.gz | tar xz -C /tmp && install /tmp/linux-amd64/helm /usr/local/bin/helm
      helm version --short'
    check "nginx answers before" web_answers
    check "a Helm that is too old stops the installer" refused install_felis "$h" install-1
    check "it says which Helm it needs" grep -F 'Felis needs Helm 3.14 or newer' "$OUT/install-1.log"
    check "it installed no k3s before that" root "$h" '! command -v k3s'
    root "$h" 'rm -f /usr/local/bin/helm'
    check "install once the old Helm is gone" install_felis "$h" install-2
    works install-2
    check "nginx still answers" web_answers
    check "uninstall with purge" uninstall_felis "$h" uninstall-1 "--purge --yes"
    check "nginx outlived it all" web_answers
    ;;

  ports)
    root "$h" 'for port in 25565 30443; do nohup python3 -m http.server $port > /dev/null 2>&1 < /dev/null & done; sleep 2; ss -ltnp | grep -E "25565|30443"'
    check "a taken panel port stops the installer" refused install_felis "$h" install-1
    check "it names the program and the port" grep -E 'python3 \(pid [0-9]+\) listens on port 30443/tcp' "$OUT/install-1.log"
    root "$h" "pkill -f '[h]ttp.server 30443'"
    check "a taken game port stops the installer" refused install_felis "$h" install-2
    check "it names the program and the game port" grep -E 'python3 \(pid [0-9]+\) listens on port 25565/tcp' "$OUT/install-2.log"
    check "the other program was left running" curl -fsS -m 5 -o /dev/null "http://$(ip_of "$h"):25565/"
    root "$h" "pkill -f '[h]ttp.server 25565'"
    check "install once the ports are free" install_felis "$h" install-3
    works install-3
    ;;

  mine)
    check "the user's own k3s" own_k3s
    root "$h" 'k3s kubectl create namespace minecraft
k3s kubectl apply -f -
k3s kubectl -n minecraft rollout status statefulset/mine --timeout=180s
if command -v firewall-cmd; then firewall-cmd --permanent --add-port=25565/tcp; firewall-cmd --reload; fi' <<'EOF'
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: mine, namespace: minecraft}
spec:
  serviceName: mine
  selector: {matchLabels: {app: mine}}
  template:
    metadata: {labels: {app: mine}}
    spec:
      containers: [{name: c, image: docker.io/library/busybox:1.37, command: [sh, -c, "echo world > /d/level.dat; sleep 1000000"], volumeMounts: [{name: d, mountPath: /d}]}]
  volumeClaimTemplates: [{metadata: {name: d}, spec: {accessModes: [ReadWriteOnce], resources: {requests: {storage: 1Gi}}}}]
EOF
    pod_of_mine() { root "$h" 'k3s kubectl -n minecraft get pod mine-0 -o jsonpath="{.metadata.uid} {.status.phase} {.status.containerStatuses[*].restartCount}"'; }
    before="$(pod_of_mine)"
    # untouched AFTER checks that the user's server, world and firewall opening are as before.
    untouched() {
      check "the user's server still runs after $1" test "$(pod_of_mine)" = "${before:-no pod}"
      check "the user's world is still there after $1" root "$h" 'grep -x world /var/lib/rancher/k3s/storage/*_minecraft_d-mine-0/level.dat'
      check "the user's firewall opening is still there after $1" root "$h" '! command -v firewall-cmd || firewall-cmd --permanent --query-port=25565/tcp'
    }
    untouched "the preparation"
    check "a namespace minecraft of the user's stops the installer" refused install_felis "$h" install-1
    check "it says so" grep -F 'this cluster already has a namespace minecraft, which Felis did not create' "$OUT/install-1.log"
    untouched "the refused install"
    check "plain uninstall" uninstall_felis "$h" uninstall-1 --yes
    untouched "the uninstall"
    check "purge" uninstall_felis "$h" uninstall-2 "--purge --yes"
    untouched "the purge"
    ;;

  etcd)
    check "the user's own k3s on etcd" own_k3s "server --cluster-init"
    root "$h" 'k3s kubectl create namespace shop; k3s kubectl -n shop create deployment web --image=docker.io/library/nginx:1.29-alpine; k3s kubectl -n shop rollout status deploy/web --timeout=180s; k3s kubectl get sc'
    check "install next to it" install_felis "$h" install-1
    check "no Longhorn was installed" root "$h" '! k3s kubectl get namespace longhorn-system'
    if ! grep -q 'setup#token=' "$OUT/install-1.log"; then
      dump "$h" install-1
      return 0
    fi
    works install-1
    check "the user's own app still runs" shop_runs
    check "rerun" install_felis "$h" install-2
    check "the server still runs after the rerun" felis wait alpha Running 420
    check "purge" uninstall_felis "$h" uninstall-1 "--purge --yes"
    check "the user's own app outlived the purge" shop_runs
    check "nothing of Felis is left in the cluster" root "$h" '! k3s kubectl get namespaces -o name | grep -E "/(felis|felis-build|minecraft)$"'
    ;;

  broken)
    check "the user's own k3s" own_k3s
    root "$h" 'systemctl stop k3s; /usr/local/bin/k3s-killall.sh >/dev/null 2>&1; dd if=/dev/urandom of=/var/lib/rancher/k3s/server/db/state.db bs=4096 count=1 conv=notrunc; systemctl start --no-block k3s; sleep 20; journalctl -u k3s -n 3 --no-pager -o cat'
    check "a k3s that cannot start stops the installer" refused install_felis "$h" install-1
    check "it passes on the reason k3s gives" grep -E 'k3s node did not become Ready in time \(k3s: .*level=(fatal|error)' "$OUT/install-1.log"
    check "uninstall on a broken k3s" uninstall_felis "$h" uninstall-1 "--purge --yes --remove-k3s --no-backup"
    check "install after the clean-up" install_felis "$h" install-2
    works install-2
    ;;

  killed)
    root "$h" "curl -fsSL $RAW/install.sh > /root/install.sh"
    # killed_at NUMBER MARK runs the installer until it logs the mark and kills it with everything it started.
    killed_at() {
      root "$h" "setsid bash /root/install.sh --dev > /root/run-$1.log 2>&1 < /dev/null & echo \$! > /root/run.pid"
      check "run $1 reaches: $2" root "$h" "for i in \$(seq 1200); do ! grep -F '$2' /root/run-$1.log || exit 0; kill -0 \$(cat /root/run.pid) || break; sleep 0.5; done; tail -n 20 /root/run-$1.log; exit 1"
      sleep 1
      root "$h" 'pkill -9 -s "$(cat /root/run.pid)"'
    }
    killed_at 1 "installing k3s controller"
    killed_at 2 "waiting for k3s node"
    killed_at 3 "deploying Felis"
    killed_at 4 "restarting k3s to load"
    killed_at 5 "waiting for felis-api"
    root "$h" 'tail -n 60 /root/run-*.log' > "$OUT/killed-runs.log"
    check "a full run after five kills" install_felis "$h" install-1
    grep -q 'setup#token=' "$OUT/install-1.log" || check "a fresh setup link" setup_link install-1
    works install-1
    check "all pods healthy" settled "$h" 300
    check "doctor" doctor "$h"
    ;;

  twice)
    root "$h" "curl -fsSL $RAW/install.sh > /root/install.sh"
    root "$h" 'bash /root/install.sh --dev > /root/first.log 2>&1 & first=$!; sleep 5; bash /root/install.sh --dev > /root/second.log 2>&1; echo "second $?"; wait "$first"; echo "first $?"' > "$OUT/twice.txt"
    copy_log() { root "$h" "cat /root/$1.log" > "$OUT/$1.log"; }
    copy_log first
    copy_log second
    check "the run that came first finishes" grep -x 'first 0' "$OUT/twice.txt"
    check "the second run is refused" grep -xE 'second [1-9][0-9]*' "$OUT/twice.txt"
    check "it says why" grep -F 'another run of the Felis installer or uninstaller is in progress' "$OUT/second.log"
    works first
    check "a third run works" install_felis "$h" install-3
    check "the server still runs" felis wait alpha Running 420
    ;;

  renamed)
    check "install" install_felis "$h" install-1
    works install-1
    root "$h" 'hostnamectl set-hostname another-name'
    reboot_vm "$h"
    check "panel after a new host name" panel_up 120
    dump "$h" renamed
    check "all pods healthy" settled "$h" 420
    check "the server runs" felis wait alpha Running 420
    check "felis status works after the new host name" on "$h" 'sudo felis status'
    check "rerun" install_felis "$h" install-2
    check "the server runs after the rerun" felis wait alpha Running 420
    check "the cluster has one node" root "$h" 'k3s kubectl get nodes; [ "$(k3s kubectl get nodes --no-headers | wc -l)" = 1 ]'
    check "doctor" within 300 doctor "$h"
    ;;

  namespace)
    into_fel2() { on "$h" "set -o pipefail; curl -fsSL $RAW/install.sh | sudo FELIS_NAMESPACE=fel2 bash -s -- --dev" > "$OUT/$1.log" 2>&1 || { tail -n 25 "$OUT/$1.log"; return 1; }; }
    check "install into another namespace" into_fel2 install-1
    works install-1
    check "an upload" felis put alpha marker.txt "in fel2"
    check "a world backup" felis api main POST /api/v1/servers/alpha/backup
    check "it is stored" backed_up alpha manual
    check "a database backup from the panel" felis task '{"action":"db-backup","params":{},"secrets":{},"confirmMaintenance":true}' 420
    check "a support bundle from the panel" felis task '{"action":"support-bundle","params":{},"secrets":{},"confirmMaintenance":true}' 420
    check "doctor from the panel" felis task '{"action":"doctor","params":{},"secrets":{},"confirmMaintenance":true}' 420
    check "a rerun without the variable keeps the namespace" install_felis "$h" install-2
    check "panel answers after it" panel_up 120
    check "a rerun with the variable works" into_fel2 install-3
    check "there is one installation" root "$h" '[ "$(KUBECONFIG=/etc/rancher/k3s/k3s.yaml /usr/local/bin/helm list -A | tee /dev/stderr | grep -c "^felis[[:space:]]")" = 1 ] && ! k3s kubectl get namespace felis'
    check "panel still answers" panel_up 120
    check "the server still runs" felis wait alpha Running 420
    check "sudo felis status finds the namespace" on "$h" 'sudo felis status'
    check "doctor" within 300 doctor "$h"
    check "uninstall without the variable" uninstall_felis "$h" uninstall-1 --yes
    check "no Helm release is left" root "$h" '! KUBECONFIG=/etc/rancher/k3s/k3s.yaml /usr/local/bin/helm list -A | grep felis'
    check "no pod is left in fel2" root "$h" '! k3s kubectl -n fel2 get pods --no-headers | grep -v Completed'
    check "reinstall into the namespace" into_fel2 install-4
    check "the Owner is back" signed_in 300
    check "the server runs again" awake alpha
    ;;

  *) echo "unknown kind $kind"; exit 2 ;;
esac
