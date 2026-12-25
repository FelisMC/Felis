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
# shellcheck disable=SC2086
set -- $args
trap 'for conf in "$LAB"/*.conf; do [ -e "$conf" ] && dump "$(basename "$conf" .conf)"; done' EXIT
# shellcheck source=/dev/null
. "$HERE/scenarios/$name.sh"
finish
