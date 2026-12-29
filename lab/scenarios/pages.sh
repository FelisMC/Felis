# shellcheck shell=bash
# pages IMAGE: commands of the docs pages that no other scenario runs, pasted the way the pages print them.
h=host1
MARKER="a world to fetch by hand"
api=/api/v1/servers

# prints WANT COMMAND... succeeds when the output has a line that matches the pattern.
prints() {
  local want="$1" got
  shift
  got="$(on "$h" "$@" 2>&1)"
  printf '%s\n' "$got"
  grep -qE -- "$want" <<< "$got"
}

registries() {
  root "$h" 'mkdir -p /etc/rancher/k3s && cat > /etc/rancher/k3s/registries.yaml'
}

pod_start() { root "$h" "k3s kubectl -n minecraft get pod alpha-0 -o jsonpath='{.status.startTime} {.status.containerStatuses[*].restartCount}'"; }
same_pod() { [ "$(pod_start | tee /dev/stderr)" = "$1" ]; }

admin_works() { panel_up 300 && signed_in 180 && felis api main GET /api/v1/users >/dev/null; }

runtime_copy() {
  local job
  job="$(on "$h" 'sudo felis mirror-build-tools -only runtime-java25' | tee /dev/stderr | sed -n 's|^job.batch/\(.*\) created$|\1|p')"
  [ -n "$job" ] && within 30 prints . "sudo k3s kubectl -n felis logs -f job/$job"
}

allow_database() {
  local version
  version="$(on "$h" 'sudo KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm list -n felis' | tee /dev/stderr | grep -oE 'felis-[0-9][^[:space:]]*' | head -n 1)"
  on "$h" "sudo KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm upgrade felis oci://ghcr.io/felismc/charts/felis \\
  --version ${version#felis-} -n felis --reset-then-reuse-values \\
  --set 'networkPolicies.serverEgressAllowCIDRs={192.168.1.10/32}'"
}

pack_world() {
  local dir
  dir="$(on "$h" "sudo find /var/lib/felis/retained -maxdepth 2 -name '*_world-*'" | tee /dev/stderr | grep 'world-alpha-0$')"
  [ -n "$dir" ] || return 1
  on "$h" "sudo tar -czf /root/alpha.tar.gz -C $dir ."
  prints 'level\.dat$' "sudo tar -tzf /root/alpha.tar.gz | grep 'level\.dat$'"
}

unpacked() {
  local op
  felis api main POST "$api/alpha/files/unzip?path=alpha.tar.gz" '{"overwrite":true}' || return 1
  for _ in {1..60}; do
    op="$(felis api main GET "$api/alpha/files/ops" | head -1 | jq -c '.ops[0]')"
    case "$(jq -r .state <<< "$op")" in
      succeeded) printf '%s\n' "$op"; return 0 ;;
      failed) break ;;
    esac
    sleep 5
  done
  printf '%s\n' "$op"
  return 1
}

machine "$h" "$1" 11 8192 4 60G
registries <<'EOF'
mirrors:
  docker.io:
    endpoint:
      - "https://mirror.gcr.io"
  quay.io:
    endpoint:
      - "https://quay.io"
EOF
prepare_host "$h"
use_host "$h"
check "the address of the host" prints "src $(ip_of "$h") " 'ip -4 route get 1.1.1.1'

say "install on a host with its own registry settings"
check "install" install_felis "$h" install-1
check "the runtime copy uses the mirror of the file too" on "$h" "sudo k3s kubectl -n felis get cronjob felis-build-tools -o yaml | grep -A1 FELIS_DOCKER_MIRROR | grep -F https://mirror.gcr.io"
check "the installer prints the entry to add" grep -F '"registry.felis.svc:5000":' "$OUT/install-1.log"
registry="$(on "$h" "sudo k3s kubectl -n felis get svc registry -o jsonpath='{.spec.clusterIP}{\"\\n\"}'")"
check "with the address of the registry" grep -F "http://$registry:5000" "$OUT/install-1.log"
registries <<EOF
mirrors:
  docker.io:
    endpoint:
      - "https://mirror.gcr.io"
  quay.io:
    endpoint:
      - "https://quay.io"
  "registry.felis.svc:5000":
    endpoint:
      - "http://$registry:5000"
EOF
check "restart k3s" on "$h" 'sudo systemctl restart k3s'
check "the panel answers" panel_up 420
check "first run" first_run install-1
check "create a server" felis mksrv alpha paper 26.3 2Gi
never_idle alpha
check "start it" awake alpha 600
check "write a marker file" felis put alpha marker.txt "$MARKER"
before="$(pod_start)"
check "restart k3s with a running server" on "$h" 'sudo systemctl restart k3s'
check "the panel answers again" panel_up 420
check "everything is ready again" settled "$h" 420
check "the server kept running" same_pod "$before"

say "looking things up"
check "the log of the runtime copy" within 60 prints . 'sudo k3s kubectl -n felis logs -l app.kubernetes.io/component=build-tools --tail=50'
check "copy a runtime again and follow its log" runtime_copy
check "the state of a server" prints '^Name: +alpha$' 'sudo k3s kubectl -n minecraft describe minecraftserver alpha'
check "the token for servers with mods" prints '^[A-Za-z0-9_-]{20,}$' "sudo k3s kubectl -n felis get secret felis-mod-token -o jsonpath='{.data.token}' | base64 -d"
check "the settings for a proxy on another host" prints 'FELIS_LOGIN_SERVER=login' 'sudo felis setup-link -proxy-settings'
check "restart metrics-server" on "$h" 'sudo k3s kubectl -n kube-system rollout restart deployment metrics-server'
check "metrics-server is ready again" on "$h" 'sudo k3s kubectl -n kube-system rollout status deployment metrics-server --timeout=180s'

say "a chart value"
check "let servers reach a database in the local network" allow_database
check "the address is in the network rules" root "$h" 'k3s kubectl -n minecraft get networkpolicy -o yaml | grep -F 192.168.1.10/32'
check "everything is ready" settled "$h" 420
check "doctor" doctor "$h"

say "a domain that is not reachable, then the address of the host"
on "$h" 'sudo felis domain set -yes play.test'
sleep 10
check "the panel answers" panel_up 300
check "administration is refused at the address" refused felis api main GET /api/v1/users
on "$h" "sudo felis domain set -yes $(ip_of "$h").nip.io"
sleep 10
check "administration works at the address again" admin_works
sleep 45
check "a minute later every part uses the new domain" on "$h" 'sudo felis domain check'

say "fetching a world after k3s was removed"
check "uninstall --remove-k3s --yes" uninstall_felis "$h" uninstall "--remove-k3s --yes"
check "pack the kept world" pack_world
root "$h" 'cat /root/alpha.tar.gz' > "$LAB/alpha.tar.gz"
check "install again" install_felis "$h" install-2
check "the panel answers" panel_up 420
check "first run" first_run install-2
check "a server of the same version" felis mksrv alpha paper 26.3 2Gi
check "upload the archive" python3 "$HERE/software.py" upload_parts alpha alpha.tar.gz "$LAB/alpha.tar.gz"
check "extract it" unpacked
check "the files are back" felis expect alpha marker.txt "$MARKER"
check "start it" awake alpha 600
