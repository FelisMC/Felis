# shellcheck shell=bash
# mirror IMAGE: an installation with a Docker Hub mirror on a host that cannot reach Docker Hub, then every change of the setting.
h=host1
mirror=https://mirror.gcr.io
file=/etc/rancher/k3s/registries.yaml

no_docker_hub() { root "$h" 'printf "127.0.0.1 %s\n" registry-1.docker.io auth.docker.io production.cloudflare.docker.com >> /etc/hosts; ! curl -sS -m 5 https://registry-1.docker.io/v2/'; }
docker_hub_again() { root "$h" "sed -i '/docker/d' /etc/hosts; curl -sS -m 20 -o /dev/null https://registry-1.docker.io/v2/"; }

# mirrors prints the registries k3s has other addresses for, in the order of the file.
mirrors() { root "$h" "grep -E '^  [^ ]|http' $file" | tr -d ' "' | paste -sd' ' -; }
mirrors_are() {
  local got registry
  registry="$(root "$h" "k3s kubectl -n felis get svc registry -o jsonpath='{.spec.clusterIP}'" 2>/dev/null)"
  got="$(mirrors)"
  echo "$got"
  [ "$got" = "${1//REGISTRY/$registry}" ]
}

# copy_uses ADDRESS wants the Java runtimes to be copied from this mirror; an empty address stands for none.
copy_uses() {
  local got
  got="$(root "$h" "k3s kubectl -n felis get cronjob felis-build-tools -o json" | jq -r '[.. | objects | select(.name? == "FELIS_DOCKER_MIRROR") | .value] | join(" ")')"
  echo "mirror of the copy: $got"
  [ "$got" = "$1" ]
}

copy_log() { root "$h" 'k3s kubectl -n felis logs -l app.kubernetes.io/component=build-tools --tail=-1'; }
nothing_from_docker_hub() {
  copy_log > "$OUT/copy-first.txt"
  for version in 8 17 21 25; do
    grep -F "mirrored mirror.gcr.io/library/eclipse-temurin:$version-jre" "$OUT/copy-first.txt" || return 1
  done
  refused grep -F 'trying Docker Hub itself' "$OUT/copy-first.txt"
}

copy_falls_back() {
  local job
  job="$(on "$h" 'sudo felis mirror-build-tools -only runtime-java25' | tee /dev/stderr | sed -n 's|^job.batch/\(.*\) created$|\1|p')"
  [ -n "$job" ] && root "$h" "k3s kubectl -n felis wait --for=condition=complete job/$job --timeout=300s" || return 1
  root "$h" "k3s kubectl -n felis logs job/$job" | tee /dev/stderr | grep -F 'trying Docker Hub itself'
}

k3s_start() { root "$h" 'systemctl show -p ActiveEnterTimestampMonotonic k3s'; }
k3s_since() { [ "$(k3s_start | tee /dev/stderr)" = "$1" ]; }
pod_start() { root "$h" "k3s kubectl -n minecraft get pod alpha-0 -o jsonpath='{.metadata.uid} {.status.containerStatuses[*].restartCount}'"; }
same_pod() { [ "$(pod_start | tee /dev/stderr)" = "$1" ]; }

machine "$h" "$1" 11 8192 4 60G
prepare_host "$h"
use_host "$h"
check "Docker Hub is out of reach" no_docker_hub

say "addresses that are no mirror"
check "a web site is refused" refused install_felis "$h" refused-1 '--dev --docker-mirror https://www.example.com'
check "with the reason" grep -F 'is no mirror of Docker Hub' "$OUT/refused-1.log"
check "an address with a path is refused" refused install_felis "$h" refused-2 '--dev --docker-mirror https://mirror.gcr.io/hub'
check "without a mirror the installer names Docker Hub" refused install_felis "$h" refused-3
check "with the page to read" grep -F 'guide/deployment#proxy' "$OUT/refused-3.log"
check "nothing was installed" root "$h" '! test -e /usr/local/bin/k3s && ! test -e /etc/rancher'

say "install"
check "install with the mirror" install_felis "$h" install-1 '--dev --docker-mirror mirror.gcr.io'
check "nothing is left to be added by hand" refused grep -F 'registries.yaml' "$OUT/install-1.log"
check "k3s has the mirror and the platform's registry" mirrors_are "docker.io: -$mirror registry.felis.svc:5000: -http://REGISTRY:5000"
check "the copy has the mirror" copy_uses "$mirror"
check "every runtime came from the mirror" nothing_from_docker_hub
check "the panel answers" panel_up 420
check "first run" first_run install-1
check "everything is ready" settled "$h" 420
check "create a server" felis mksrv alpha paper 26.3 2Gi
never_idle alpha
check "start it" awake alpha 600
pod="$(pod_start)"

say "a later run"
since="$(k3s_start)"
check "run the installer without the option" install_felis "$h" install-2
check "k3s keeps the mirror" mirrors_are "docker.io: -$mirror registry.felis.svc:5000: -http://REGISTRY:5000"
check "so does the copy" copy_uses "$mirror"
check "k3s was not restarted" k3s_since "$since"

say "a file with settings of the administrator"
root "$h" "cp -p $file /root/registries.yaml; printf 'configs:\n  mirror.example.com:\n    tls:\n      insecure_skip_verify: true\n' >> $file"
before="$(root "$h" "sha256sum $file")"
check "the option is refused" refused install_felis "$h" refused-4 '--dev --docker-mirror none'
check "with the reason" grep -F 'holds other settings' "$OUT/refused-4.log"
check "the file is unchanged" test "$before" = "$(root "$h" "sha256sum $file")"
root "$h" "mv /root/registries.yaml $file"

say "a mirror that has none of the images"
check "Docker Hub is within reach" docker_hub_again
check "set it" install_felis "$h" install-3 '--dev --docker-mirror https://ghcr.io'
check "k3s has the new address" mirrors_are "docker.io: -https://ghcr.io registry.felis.svc:5000: -http://REGISTRY:5000"
check "the copy falls back to Docker Hub" copy_falls_back
check "k3s falls back to Docker Hub" root "$h" 'k3s crictl pull docker.io/library/busybox:1.36.0'
check "the panel answers" panel_up 420
check "the server kept running" same_pod "$pod"

say "no mirror"
check "remove it" install_felis "$h" install-4 '--dev --docker-mirror none'
check "k3s has only the platform's registry" mirrors_are "registry.felis.svc:5000: -http://REGISTRY:5000"
check "the copy has none" copy_uses ""
check "the server kept running" same_pod "$pod"
check "the panel answers" panel_up 420
check "everything is ready" settled "$h" 420
check "doctor" doctor "$h"

say "uninstall and keep k3s"
check "set the mirror again" install_felis "$h" install-5 "--dev --docker-mirror $mirror"
check "purge" uninstall_felis "$h" uninstall-1 '--purge --keep-k3s --yes'
check "the mirror stays, the platform's registry is gone" mirrors_are "docker.io: -$mirror"
check "k3s runs" within 180 root "$h" 'k3s kubectl wait --for=condition=ready node --all --timeout=60s'
check "k3s still pulls from Docker Hub" root "$h" 'k3s crictl pull docker.io/library/busybox:1.36.1'
