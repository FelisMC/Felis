#!/usr/bin/env bash
# Shows whether an RCON session that stays open keeps a stopped server's process alive.
# usage: hold.sh <paper|purpur|vanilla>:<version>...
set -u
specs=("$@")
set --
# shellcheck source=lab/stop.sh
. "$(dirname "$0")/stop.sh"

ended() { # dir java title
  local i=0
  while [ $i -lt 90 ] && kill -0 $pid 2>/dev/null; do
    sleep 1
    i=$((i + 1))
    [ $i != 15 ] || "$2/bin/jstack" -l $pid > "$1/threads.txt" 2>&1
  done
  echo "  $3: ended after ${i}s"
  exec {input}>&-
  [ $i -lt 15 ] || grep -A6 -E '^"' "$1/threads.txt" | grep -i -A6 -E '^"(.*rcon|.*server|.*shutdown|destroyjavavm)' | head -n 60
  tail -n 4 "$1/console.txt" | cut -c1-200 | sed 's/^/  | /'
  kill -KILL $pid 2>/dev/null
  wait $pid 2>/dev/null
  pkill -f rcon.py
  sleep 1
}

for spec in "${specs[@]}"; do
  type="${spec%%:*}" version="${spec#*:}"
  dir="$work/$type-$version" java="$(java_for "$version")"
  mkdir -p "$dir"
  echo "== $type $version"
  fetch "$type" "$version" "$dir" || continue
  echo eula=true > "$dir/eula.txt"
  printf 'online-mode=false\nenable-rcon=true\nrcon.port=25575\nrcon.password=lab\n' > "$dir/server.properties"
  start "$dir" "$java"
  rcon stop
  ended "$dir" "$java" "every session closed"
  start "$dir" "$java"
  RCON_HOLD=50 rcon stop &
  ended "$dir" "$java" "the session that sent stop stays open for 50 s"
  start "$dir" "$java"
  RCON_HOLD=50 rcon list &
  sleep 3
  rcon stop
  ended "$dir" "$java" "another session stays open for 50 s"
  start "$dir" "$java"
  RCON_HOLD=50 rcon list &
  sleep 3
  kill -TERM $pid
  ended "$dir" "$java" "another session stays open for 50 s, stopped by the signal"
  rm -rf "$dir"
done
