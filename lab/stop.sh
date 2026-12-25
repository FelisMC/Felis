#!/usr/bin/env bash
# Runs real server jars and shows how each takes the console commands and the signal that Felis stops a server with.
# usage: stop.sh <paper|purpur|vanilla>:<version>...
set -u
here="$(cd "$(dirname "$0")" && pwd)"
ua="felis-lab/1"
work=${WORK:-/tmp/stop}
manifest=https://piston-meta.mojang.com/mc/game/version_manifest_v2.json

fetch() { # type version dir
  local url
  case "$1" in
    paper) url="$(curl -fsS -A "$ua" "https://fill.papermc.io/v3/projects/paper/versions/$2/builds" | jq -r 'max_by(.id).downloads["server:default"].url')" ;;
    purpur) url="https://api.purpurmc.org/v2/purpur/$2/latest/download" ;;
    *)
      url="$(curl -fsS -A "$ua" "$manifest" | jq -r --arg v "$2" '.versions[]|select(.id==$v).url')"
      url="$(curl -fsS -A "$ua" "$url" | jq -r .downloads.server.url)"
      ;;
  esac
  curl -fsSL --retry 3 -A "$ua" "$url" -o "$3/server.jar"
}

java_for() { # version
  case "$1" in
    1.17* | 1.18* | 1.19* | 1.20 | 1.20.[1-4]) echo "$JAVA_HOME_17_X64" ;;
    1.20.* | 1.21*) echo "$JAVA_HOME_21_X64" ;;
    1.*) echo "$JAVA_HOME_8_X64" ;;
    *) echo "$JAVA_HOME_25_X64" ;;
  esac
}

start() { # dir java
  local i=0
  rm -rf "$1/in" "$1/logs"
  mkfifo "$1/in"
  (cd "$1" && exec "$2/bin/java" -Xmx1500M -jar server.jar nogui < in > console.txt 2>&1) &
  pid=$!
  exec {input}> "$1/in"
  while [ $i -lt 300 ] && kill -0 $pid 2>/dev/null && ! grep -qs 'RCON running' "$1/console.txt"; do sleep 1; i=$((i + 1)); done
  echo "  up after ${i}s"
  sleep 3
}

rcon() { timeout 60 python3 "$here/rcon.py" 127.0.0.1 25575 lab 30 "$@" 2>&1 | sed 's/^/  /'; }

size() { du -sh "$1/logs/latest.log" 2>/dev/null | cut -f1; }

stop() { # dir java [console command instead of the signal]
  local i=0
  if [ -n "${3:-}" ]; then rcon "$3"; else kill -TERM $pid; fi
  while [ $i -lt 240 ] && kill -0 $pid 2>/dev/null; do
    sleep 1
    i=$((i + 1))
    [ $i != 20 ] || "$2/bin/jstack" -l $pid > "$1/threads.txt" 2>&1 || "$2/bin/jstack" -F $pid > "$1/threads.txt" 2>&1
  done
  echo "  ended ${i}s after ${3:-SIGTERM}, log $(size "$1"), level.dat $(date -r "$1/world/level.dat" +%T), now $(date +%T)"
  exec {input}>&-
  if [ $i -ge 20 ]; then
    grep -v -e '^$' "$1/threads.txt" | head -n 160
  fi
  tail -n 6 "$1/console.txt" | cut -c1-200 | sed 's/^/  | /'
  kill -KILL $pid 2>/dev/null
  wait $pid 2>/dev/null
}

for spec in "$@"; do
  type="${spec%%:*}" version="${spec#*:}"
  dir="$work/$type-$version" java="$(java_for "$version")"
  mkdir -p "$dir"
  echo "== $type $version"
  fetch "$type" "$version" "$dir" || continue
  echo eula=true > "$dir/eula.txt"
  printf 'online-mode=false\nenable-rcon=true\nrcon.port=25575\nrcon.password=lab\nmax-tick-time=60000\n' > "$dir/server.properties"
  start "$dir" "$java"
  echo " only the signal"
  rcon list
  stop "$dir" "$java"
  start "$dir" "$java"
  echo " only the console command"
  rcon list
  stop "$dir" "$java" stop
  [ "$type" != vanilla ] || { rm -rf "$dir"; continue; }
  for save in "save-all" "save-all flush"; do
    start "$dir" "$java"
    echo " $save, then the signal"
    rcon "$save" list
    echo "  log $(size "$dir"), most frequent lines:"
    tail -n 200000 "$dir/logs/latest.log" | cut -c12-160 | sort | uniq -c | sort -rn | head -n 3 | sed 's/^/  /'
    stop "$dir" "$java"
  done
  start "$dir" "$java"
  echo " save-off, save-all flush, save-on"
  rcon save-off "save-all flush" save-on list
  echo "  log $(size "$dir")"
  stop "$dir" "$java"
  rm -rf "$dir"
done
