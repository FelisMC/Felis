#!/bin/sh
# Collects unreferenced blobs once a day inside a read-only window leased from the gate; untagged manifests stay because servers pin images by digest.
set -u
# sh as PID 1 runs its TERM trap only after the foreground child exits, so naps run in the background.
trap 'exit 0' TERM
nap() { sleep "$1" & wait $!; }
maint="http://127.0.0.1:${FELIS_GC_MAINT_PORT}"
stamp=/var/lib/registry/.felis-last-gc
lease_tries=180

# lease_readonly asks the gate for a read-only window every 10 seconds and gives up after lease_tries attempts.
lease_readonly() {
  tries=0
  until wget -q -O /dev/null --post-data '' "$maint/readonly?lease=3600" 2>/dev/null; do
    tries=$((tries + 1))
    [ "$tries" -lt "$lease_tries" ] || return 1
    nap 10
  done
}

collect() {
  echo "felis-gc: registry is read-only; collecting"
  # garbage-collect fails on a registry that has not stored anything yet.
  mkdir -p /var/lib/registry/docker/registry/v2/repositories /var/lib/registry/docker/registry/v2/blobs
  # A push during the collection would lose blobs, so the window is renewed for as long as it runs.
  while sleep 1200; do wget -q -O /dev/null --post-data '' "$maint/readonly?lease=3600"; done &
  renewal=$!
  if registry garbage-collect /etc/felis-registry/config.yml > /tmp/gc.log 2>&1; then
    date +%s > "$stamp"
    echo "felis-gc: done ($(grep -c 'blob eligible for deletion' /tmp/gc.log) blob(s) deleted)"
  else
    echo "felis-gc: garbage-collect failed:" >&2
    # Its last line has no newline, which the container log would hold back.
    { tail -n 20 /tmp/gc.log; echo; } >&2
  fi
  kill "$renewal"
  wget -q -O /dev/null --post-data '' "$maint/readwrite" \
    || echo "felis-gc: could not hand the read-only window back; it lapses with its lease" >&2
}

while :; do
  last=$(cat "$stamp" 2>/dev/null)
  case "$last" in ''|*[!0-9]*) last=0 ;; esac
  now=$(date +%s)
  # A stamp later than now comes from a clock that has since been set back.
  [ "$last" -le "$now" ] || last=0
  if [ $((now - last)) -lt "$FELIS_GC_INTERVAL_SECONDS" ]; then
    nap 600
    continue
  fi
  if lease_readonly; then
    collect
  else
    echo "felis-gc: pushes never went quiet for $((lease_tries * 10 / 60)) minutes; trying again later" >&2
  fi
  nap 600
done
