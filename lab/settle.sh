#!/usr/bin/env bash
# Shows what each server jar answers to version, and how long its region files change after save-off and save-all.
# usage: settle.sh <paper|purpur|vanilla>:<version>...
set -u
specs=("$@")
set --
. "$(cd "$(dirname "$0")" && pwd)/stop.sh"

regions() { find "$1" -name '*.mca' -printf '%T@ %s %p\n' | sort | md5sum; }

settle() { # dir
  local i=0 last=0 before now
  before="$(regions "$1")"
  while [ $i -lt 150 ]; do
    sleep 0.2
    i=$((i + 1))
    now="$(regions "$1")"
    if [ "$now" != "$before" ]; then
      before="$now" last=$i
    fi
  done
  echo "  region files changed for another $((last / 5)).$((last % 5 * 2))s: $(find "$1" -name '*.mca' | wc -l) files, $(du -shc "$1"/world* | tail -n 1 | cut -f1)"
}

for spec in "${specs[@]}"; do
  type="${spec%%:*}" version="${spec#*:}"
  dir="$work/$type-$version" java="$(java_for "$version")"
  mkdir -p "$dir"
  echo "== $type $version"
  fetch "$type" "$version" "$dir" || continue
  echo eula=true > "$dir/eula.txt"
  printf 'online-mode=false\nenable-rcon=true\nrcon.port=25575\nrcon.password=lab\nmax-tick-time=60000\n' > "$dir/server.properties"
  start "$dir" "$java"
  rcon version
  rcon save-off save-all
  settle "$dir"
  rcon save-all
  settle "$dir"
  stop "$dir" "$java"
  rm -rf "$dir"
done
