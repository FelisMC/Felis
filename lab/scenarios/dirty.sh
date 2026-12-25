# dirty IMAGE KIND: installing on a machine that is not empty or not suitable.
. "$HERE/cluster.sh"
h=host1
kind="$2"
mem=6144
[ "$kind" = small ] && mem=1900
machine "$h" "$1" 11 $mem 4 60G
[ "$kind" = nomodules ] || prepare_host "$h"
use_host "$h"
has_felis() { check "panel answers" panel_up 300; check "first run" first_run "$1"; check "a server" felis mksrv alpha; felis api main POST /api/v1/servers/alpha/wake; check "running" felis wait alpha Running 480; check "players" ping_mc "$(ip_of "$h")"; }
kube() { root "$h" "k3s kubectl $*"; }

case "$kind" in
  small)
    check "install with under 2 GB of memory" install_felis "$h" install-1
    root "$h" 'free -m; swapon --show'
    panel_up 300 && first_run install-1
    felis mksrv alpha paper 26.3 1Gi 2Gi
    felis api main POST /api/v1/servers/alpha/wake
    felis wait alpha Running 480 || note "the server does not run on this machine"
    felis api main GET /api/v1/servers/alpha/status | head -c 700
    check "the panel is still alive" panel_up 60
    ;;
  busy)
    root "$h" 'command -v dnf >/dev/null && dnf install -y -q nginx podman || { apt-get update -q; apt-get install -yq nginx docker.io; }; systemctl enable --now nginx; curl -fsSL https://get.helm.sh/helm-v3.12.3-linux-amd64.tar.gz | tar xz -C /tmp && install /tmp/linux-amd64/helm /usr/local/bin/helm; helm version --short'
    check "nginx runs before" curl -fsS -m 5 -o /dev/null "http://$(ip_of "$h")/"
    install_felis "$h" install-1 && note "installed over the old Helm" || tail -n 6 "$OUT/install-1.log"
    root "$h" 'rm -f /usr/local/bin/helm'
    check "install once the old Helm is gone" install_felis "$h" install-2
    has_felis install-2
    check "nginx still runs" curl -fsS -m 5 -o /dev/null "http://$(ip_of "$h")/"
    check "uninstall with purge" on "$h" "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --purge --yes"
    check "nginx outlived it all" curl -fsS -m 5 -o /dev/null "http://$(ip_of "$h")/"
    ;;
  ports)
    root "$h" 'command -v python3 >/dev/null; (nohup python3 -m http.server 25565 >/dev/null 2>&1 &); (nohup python3 -m http.server 30443 >/dev/null 2>&1 &); sleep 1; ss -ltn | grep -E "25565|30443"'
    install_felis "$h" install-1 && note "installed although 25565 and 30443 were taken"
    tail -n 25 "$OUT/install-1.log"
    root "$h" 'pkill -f http.server; true'
    check "install once the ports are free" install_felis "$h" install-2
    has_felis install-2
    ;;
  mine)
    root "$h" 'curl -sfL https://get.k3s.io | sh - >/dev/null 2>&1; sleep 30
k3s kubectl create namespace minecraft; k3s kubectl create namespace shop
cat <<EOF | k3s kubectl apply -f -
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
k3s kubectl -n minecraft rollout status statefulset/mine --timeout=180s'
    command -v firewall-cmd >/dev/null; root "$h" 'command -v firewall-cmd >/dev/null && firewall-cmd --permanent --add-port=25565/tcp && firewall-cmd --reload; true'
    install_felis "$h" install-1 && note "installed next to a foreign namespace minecraft"
    tail -n 12 "$OUT/install-1.log"
    replicas() { root "$h" 'k3s kubectl -n minecraft get statefulset mine -o jsonpath="{.spec.replicas}"'; }
    note "the user's server has $(replicas) replicas after the install"
    check "plain uninstall" on "$h" "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --yes"
    cat "$OUT/last.txt"
    check "the user's server is still running" test "$(replicas)" = 1
    check "purge" on "$h" "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --purge --yes"
    cat "$OUT/last.txt"
    check "the user's world is still there" root "$h" 'cat /var/lib/rancher/k3s/storage/*_minecraft_d-mine-0/level.dat'
    check "the user's server outlived the purge" test "$(replicas)" = 1
    ;;
  etcd)
    root "$h" 'curl -sfL https://get.k3s.io | INSTALL_K3S_EXEC="server --cluster-init" sh - >/dev/null 2>&1; sleep 30; k3s kubectl create namespace shop; k3s kubectl -n shop create deployment web --image=docker.io/library/nginx:1.29-alpine; k3s kubectl -n shop rollout status deploy/web --timeout=180s'
    root "$h" 'k3s kubectl get sc; systemctl cat k3s | grep -A3 ExecStart'
    check "install next to the user's own etcd k3s" install_felis "$h" install-1
    check "no Longhorn was installed" root "$h" '! k3s kubectl get ns longhorn-system'
    has_felis install-1
    check "the user's own app still runs" root "$h" 'k3s kubectl -n shop rollout status deploy/web --timeout=60s'
    check "rerun" install_felis "$h" install-2
    check "purge" on "$h" "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --purge --yes"
    tail -n 25 "$OUT/last.txt"
    check "the user's own app outlived the purge" root "$h" 'k3s kubectl -n shop rollout status deploy/web --timeout=60s'
    ;;
  broken)
    root "$h" 'curl -sfL https://get.k3s.io | sh - >/dev/null 2>&1; sleep 20; systemctl stop k3s; /usr/local/bin/k3s-killall.sh >/dev/null 2>&1; head -c 4096 /dev/urandom | dd of=/var/lib/rancher/k3s/server/db/state.db bs=4096 seek=0 conv=notrunc 2>/dev/null; systemctl start --no-block k3s; sleep 20; systemctl is-active k3s; journalctl -u k3s -n 3 --no-pager -o cat'
    install_felis "$h" install-1 && note "installed on a broken k3s"
    tail -n 12 "$OUT/install-1.log"
    check "uninstall on a broken k3s" on "$h" "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --purge --yes --remove-k3s --no-backup"
    tail -n 12 "$OUT/last.txt"
    check "install after the clean-up" install_felis "$h" install-2
    has_felis install-2
    ;;
  killed)
    for mark in "installing k3s controller" "waiting for k3s node" "deploying Felis" "waiting for felis-api" "restarting k3s to load"; do
      root "$h" "curl -fsSL $RAW/install.sh > /root/install.sh; (setsid bash /root/install.sh --dev > /root/run.log 2>&1 &); for i in \$(seq 600); do grep -q '$mark' /root/run.log && break; pgrep -f /root/install.sh >/dev/null || break; sleep 0.5; done; sleep 1; pkill -9 -f /root/install.sh; pkill -9 helm; tail -n 2 /root/run.log"
      note "killed at: $mark"
    done
    check "a full run after five kills" install_felis "$h" install-1
    has_felis install-1
    ;;
  twice)
    root "$h" "curl -fsSL $RAW/install.sh > /root/install.sh; bash /root/install.sh --dev > /root/a.log 2>&1 & sleep 5; bash /root/install.sh --dev > /root/b.log 2>&1; echo second \$?; wait %1; echo first \$?; tail -n 5 /root/a.log; echo ---; tail -n 5 /root/b.log"
    check "a third run repairs whatever happened" install_felis "$h" install-1
    grep -q 'setup#token=' "$OUT/install-1.log" || root "$h" 'cat /root/a.log /root/b.log' >> "$OUT/install-1.log"
    has_felis install-1
    root "$h" 'KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm history felis -n felis'
    ;;
  renamed)
    check "install" install_felis "$h" install-1
    has_felis install-1
    root "$h" 'hostnamectl set-hostname another-name'
    reboot_vm "$h"
    check "panel after a new host name" panel_up 420
    check "pods" settled "$h" 420
    check "server" felis wait alpha Running 420
    check "rerun" install_felis "$h" install-2
    check "server after the rerun" felis wait alpha Running 420
    check "own namespace is asked for again" on "$h" 'sudo felis status'
    ;;
  namespace)
    check "install into another namespace" bash -c "ssh -i $LAB/key -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR root@$(ip_of "$h") 'curl -fsSL $RAW/install.sh | FELIS_NAMESPACE=fel2 bash -s -- --dev' | tee '$OUT/install-1.log' | tail -5"
    has_felis install-1
    check "rerun without the variable" install_felis "$h" install-2
    tail -n 8 "$OUT/install-2.log"
    check "panel still answers" panel_up 120
    check "uninstall without the variable" on "$h" "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --yes"
    tail -n 8 "$OUT/last.txt"
    check "no pod is left in fel2" root "$h" '[ -z "$(k3s kubectl -n fel2 get pods --no-headers 2>/dev/null | grep -v Completed)" ]'
    ;;
  nomodules)
    install_felis "$h" install-1 && has_felis install-1
    tail -n 12 "$OUT/install-1.log"
    ;;
  *) echo "unknown kind $kind"; exit 2 ;;
esac
