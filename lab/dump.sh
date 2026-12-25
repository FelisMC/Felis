#!/usr/bin/env bash
# Prints the state of a lab machine; runs on it as root.
export KUBECONFIG=/etc/rancher/k3s/k3s.yaml
kube() { timeout 20 k3s kubectl "$@" < /dev/null; }
part() { printf '\n#### %s\n' "$*"; }

part "host"
date
uptime
free -m
df -h
swapon --show
dmesg | tail -n 40

if command -v docker >/dev/null; then
  part "docker"
  docker ps -a
  for id in $(docker ps -aq); do
    part "container $(docker inspect -f '{{.Name}} {{.State.Status}}, exit code {{.State.ExitCode}}, {{.RestartCount}} restarts' "$id")"
    docker logs --tail 80 "$id"
  done
  journalctl -u docker -n 120 --no-pager
fi

command -v k3s >/dev/null || exit 0
part "k3s"
journalctl -u k3s -u k3s-agent -n 200 --no-pager
[ -f "$KUBECONFIG" ] || exit 0
# shellcheck disable=SC2016
ns="$(sed -n 's/^NS="${FELIS_NAMESPACE:-\([a-z0-9-]*\)}"$/\1/p' /usr/local/bin/felis 2>/dev/null)"
ns="${ns:-felis}"
part "objects"
kube get nodes -o wide
kube get pods,pvc,jobs -A -o wide
kube get minecraftservers -A -o wide
kube get volumeattachments
part "events"
kube get events -A --sort-by=.lastTimestamp | tail -n 120
kube get pods -A --no-headers | awk '{ split($3, ready, "/") } $4 != "Completed" && ($4 != "Running" || ready[1] != ready[2]) { print $1, $2 }' | head -n 12 |
  while read -r space pod; do
    part "describe $space/$pod"
    kube -n "$space" describe pod "$pod"
    kube -n "$space" logs "$pod" --all-containers --previous --tail=60
  done
for space in "$ns" minecraft; do
  for pod in $(kube -n "$space" get pods --no-headers -o custom-columns=:metadata.name | head -n 40); do
    part "logs $space/$pod"
    kube -n "$space" logs "$pod" --all-containers --tail=200
  done
done
