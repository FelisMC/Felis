#!/usr/bin/env bash
# run.sh "SCENARIO ARGS" runs lab/scenarios/SCENARIO.sh.
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
SCENARIO="$1"
# shellcheck source=lib.sh
. "$HERE/lib.sh"
sudo mkdir -p "$OUT"
sudo chown "$(id -u)" "$LAB" "$OUT"
read -r name args <<< "$SCENARIO"
[ -f "$HERE/scenarios/$name.sh" ] || { echo "there is no scenario $name"; exit 2; }
# shellcheck disable=SC2086
set -- $args

dump_all() {
  local conf dumps=()
  for conf in "$LAB"/*.conf; do
    [ -e "$conf" ] || return
    dump "$(basename "$conf" .conf)" &
    dumps+=("$!")
  done
  wait "${dumps[@]}"
}

# out_of_time turns the end of the allowed time into a failed check with evidence.
out_of_time() {
  trap : TERM
  exec 1>&3 2>&4
  FAIL=$((FAIL + 1))
  note "FAIL the scenario did not end within its time; it was at: ${CHECKING:-the preparation}"
  tail -n 25 "$OUT/last.txt"
  finish
  exit 1
}

exec 3>&1 4>&2
trap out_of_time TERM
trap dump_all EXIT
[ ! -e "$LAB/source/version" ] || note "branch under test: $(cat "$LAB/source/version")"
# shellcheck source=/dev/null
. "$HERE/scenarios/$name.sh"
finish
