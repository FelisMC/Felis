#!/usr/bin/env bash
# Starts real server jars and checks whether a console message evaluates a Log4j lookup.
# usage: log4j.sh <type:version[:build]>...
set -u
ua="felis-lab/1"
work=${WORK:-/tmp/log4j}
filter=$work/filter.xml
mkdir -p "$work"
cat >"$filter" <<'XML'
<?xml version="1.0" encoding="UTF-8"?>
<Configuration status="WARN">
    <Filters>
        <RegexFilter regex="(?s).*\$\{[^}]*\}.*" onMatch="DENY" onMismatch="NEUTRAL"/>
    </Filters>
</Configuration>
XML
get() { curl -fsSL --retry 3 -A "$ua" "$1" -o "$2"; }
get https://launcher.mojang.com/v1/objects/02937d122c86ce73319ef9975b58896fc1b491d1/log4j2_112-116.xml "$work/112.xml"
get https://launcher.mojang.com/v1/objects/4bb89a97a66f350bc9f73b3ca8509632682aea2e/log4j2_17-111.xml "$work/17.xml"

fetch() { # type version build dir -> build actually used
  local type=$1 mc=$2 build=$3 dir=$4 url
  case $type in
    paper)
      [ -n "$build" ] || build=$(curl -fsS -A "$ua" "https://fill.papermc.io/v3/projects/paper/versions/$mc/builds" | jq 'max_by(.id).id')
      url=$(curl -fsS -A "$ua" "https://fill.papermc.io/v3/projects/paper/versions/$mc/builds/$build" | jq -r '.downloads["server:default"].url') ;;
    purpur)
      [ -n "$build" ] || build=$(curl -fsS -A "$ua" "https://api.purpurmc.org/v2/purpur/$mc" | jq -r .builds.latest)
      url=https://api.purpurmc.org/v2/purpur/$mc/$build/download ;;
    vanilla)
      url=$(curl -fsS -A "$ua" https://piston-meta.mojang.com/mc/game/version_manifest_v2.json | jq -r --arg v "$mc" '.versions[]|select(.id==$v).url')
      url=$(curl -fsS -A "$ua" "$url" | jq -r .downloads.server.url) ;;
    forge)
      get "https://maven.minecraftforge.net/net/minecraftforge/forge/$mc-$build/forge-$mc-$build-installer.jar" "$dir/installer.jar"
      (cd "$dir" && "$JAVA_HOME_8_X64/bin/java" -jar installer.jar --installServer . >install.log 2>&1)
      mv "$dir/forge-$mc-$build.jar" "$dir/server.jar" 2>/dev/null || mv "$dir/forge-$mc-$build-universal.jar" "$dir/server.jar"
      echo "$build"; return ;;
  esac
  get "$url" "$dir/server.jar"
  if [ "$type" = paper ] && [[ $mc == 1.12* ]]; then
    url=$(curl -fsS -A "$ua" https://piston-meta.mojang.com/mc/game/version_manifest_v2.json | jq -r --arg v "$mc" '.versions[]|select(.id==$v).url')
    mkdir -p "$dir/cache"
    get "$(curl -fsS -A "$ua" "$url" | jq -r .downloads.server.url)" "$dir/cache/mojang_$mc.jar"
  fi
  echo "${build:--}"
}

try() { # type version build protection java port
  local type=$1 mc=$2 build=$3 how=$4 java=$5 port=$6
  local dir=$work/$type-$mc-${build:-latest}-$how
  mkdir -p "$dir"; build=$(fetch "$type" "$mc" "$build" "$dir")
  echo eula=true >"$dir/eula.txt"
  printf 'server-port=%s\nonline-mode=false\nlevel-type=flat\nspawn-protection=0\n' "$port" >"$dir/server.properties"
  local args=()
  case $how in
    flag) args=(-Dlog4j2.formatMsgNoLookups=true) ;;
    filter) args=(-Dlog4j2.formatMsgNoLookups=true "-Dlog4j.configurationFile=log4j2.xml,$filter") ;;
    forgefilter) args=(-Dlog4j2.formatMsgNoLookups=true "-Dlog4j.configurationFile=log4j2_server.xml,$filter") ;;
    mojang112) args=(-Dlog4j2.formatMsgNoLookups=true "-Dlog4j.configurationFile=$work/112.xml") ;;
    mojang17) args=(-Dlog4j2.formatMsgNoLookups=true "-Dlog4j.configurationFile=$work/17.xml") ;;
  esac
  mkfifo "$dir/in"
  (cd "$dir" && exec "$java" -Xmx1200M "${args[@]}" -jar server.jar nogui <in >console.txt 2>&1) &
  local pid=$!
  exec {fd}>"$dir/in"
  local i=0 up=no
  while [ $i -lt 240 ] && kill -0 $pid 2>/dev/null; do
    grep -qsE 'Done \(' "$dir/console.txt" "$dir/logs/latest.log" && { up=yes; break; }
    sleep 1; i=$((i + 1))
  done
  # shellcheck disable=SC2016
  { echo 'say before-probe'; echo 'say probe ${java:version} end'; echo 'say after-probe'; } >&"$fd"
  sleep 4
  echo stop >&"$fd"; exec {fd}>&-
  local j=0
  while [ $j -lt 60 ] && kill -0 $pid 2>/dev/null; do sleep 1; j=$((j + 1)); done
  kill -9 $pid 2>/dev/null; wait $pid 2>/dev/null
  local all="$dir/console.txt $dir/logs/latest.log" eval=no console=no file=no
  # shellcheck disable=SC2086
  grep -qs 'probe Java version' $all && eval=YES
  grep -qs before-probe "$dir/console.txt" && grep -qs after-probe "$dir/console.txt" && console=yes
  grep -qs before-probe "$dir/logs/latest.log" && grep -qs after-probe "$dir/logs/latest.log" && file=yes
  echo "RESULT $type $mc build=$build $how up=$up(${i}s) evaluates=$eval console=$console logfile=$file lines=$(wc -l <"$dir/console.txt") errors=$(grep -ciE 'ERROR StatusLogger|log4j:ERROR|WARN StatusLogger' "$dir/console.txt")"
  grep -E 'StatusLogger' "$dir/console.txt" | head -3
  grep -h -m2 probe "$dir/console.txt" | head -4
  [ $up = yes ] || head -40 "$dir/console.txt"
  rm -rf "$dir/world" "$dir/cache" "$dir/server.jar" "$dir/libraries"
}

port=25600
for spec in "$@"; do
  IFS=: read -r type mc build how <<<"$spec"
  java=$JAVA_HOME_8_X64/bin/java
  case $mc in 1.17* | 1.18* | 21w20a | 21w[34]*) java=$JAVA_HOME_17_X64/bin/java ;; esac
  for h in ${how//,/ }; do
    while [ "$(jobs -rp | wc -l)" -ge "${PARALLEL:-4}" ]; do sleep 1; done
    port=$((port + 1))
    try "$type" "$mc" "$build" "$h" "$java" "$port" >"$work/result-$port.txt" 2>&1 &
  done
done
wait
cat "$work"/result-*.txt
