#!/usr/bin/env bash
# Shows whether a changed difficulty in server.properties reaches a world that already exists.
# usage: difficulty.sh <paper|vanilla>:<version>...
set -u
ua="felis-lab/1"
work=${WORK:-/tmp/difficulty}
java=${JAVA:-$JAVA_HOME_25_X64/bin/java}
manifest=https://piston-meta.mojang.com/mc/game/version_manifest_v2.json

fetch() { # type version dir
  local url
  if [ "$1" = paper ]; then
    url="$(curl -fsS -A "$ua" "https://fill.papermc.io/v3/projects/paper/versions/$2/builds" | jq -r 'max_by(.id).downloads["server:default"].url')"
  else
    url="$(curl -fsS -A "$ua" "$manifest" | jq -r --arg v "$2" '.versions[]|select(.id==$v).url')"
    url="$(curl -fsS -A "$ua" "$url" | jq -r .downloads.server.url)"
  fi
  curl -fsSL --retry 3 -A "$ua" "$url" -o "$3/server.jar"
}

run() { # dir label command...
  local dir="$1" label="$2" i=0 pid fd
  shift 2
  rm -f "$dir/in"
  mkfifo "$dir/in"
  (cd "$dir" && exec "$java" -Xmx1500M -jar server.jar nogui < in > console.txt 2>&1) &
  pid=$!
  exec {fd}> "$dir/in"
  while [ $i -lt 300 ] && kill -0 $pid 2>/dev/null && ! grep -qs 'Done (' "$dir/console.txt"; do sleep 1; i=$((i + 1)); done
  printf '%s\n' "$@" >&"$fd"
  sleep 5
  echo stop >&"$fd"
  exec {fd}>&-
  wait $pid
  echo "$label: $(grep -h 'difficulty' "$dir/console.txt" | tail -n 3 | tr '\n' '|') file: $(grep '^difficulty' "$dir/server.properties")"
}

rewrites() { # dir command...
  local dir="$1" command i=0 pid fd
  shift
  rm -f "$dir/in"
  mkfifo "$dir/in"
  (cd "$dir" && exec "$java" -Xmx1500M -jar server.jar nogui < in > console.txt 2>&1) &
  pid=$!
  exec {fd}> "$dir/in"
  while [ $i -lt 300 ] && kill -0 $pid 2>/dev/null && ! grep -qs 'Done (' "$dir/console.txt"; do sleep 1; i=$((i + 1)); done
  for command in "$@"; do
    sed -i 's/^motd=.*/motd=edited by hand/' "$dir/server.properties"
    echo "$command" >&"$fd"
    sleep 3
    if grep -qx 'motd=edited by hand' "$dir/server.properties"; then
      echo "$command: the file keeps the edit"
    else
      echo "$command: THE FILE IS WRITTEN AGAIN with $(grep '^motd' "$dir/server.properties")"
    fi
  done
  exec {fd}>&-
  wait $pid
}

for spec in "$@"; do
  type="${spec%%:*}" version="${spec#*:}"
  dir="$work/$type-$version"
  mkdir -p "$dir"
  fetch "$type" "$version" "$dir"
  echo eula=true > "$dir/eula.txt"
  printf 'online-mode=false\nlevel-type=flat\n' > "$dir/server.properties"
  echo "== $type $version"
  run "$dir" "new world, no value set" difficulty
  sed -i 's/^difficulty=.*/difficulty=hard/' "$dir/server.properties"
  run "$dir" "file set to hard" difficulty
  run "$dir" "command sets normal" "difficulty normal" difficulty
  run "$dir" "started again" difficulty
  sed -i 's/^difficulty=.*/difficulty=peaceful/' "$dir/server.properties"
  run "$dir" "file set to peaceful" difficulty
  rewrites "$dir" "difficulty normal" "defaultgamemode creative" "gamerule doDaylightCycle false" "whitelist on" "whitelist off" "setidletimeout 5" "op Notch" "save-all" "reload confirm" stop
done
