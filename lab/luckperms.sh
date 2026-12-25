#!/usr/bin/env bash
# Lets the platform's own code read and change LuckPerms entries on real servers; LP_TEST is the compiled test.
# usage: luckperms.sh <paper|fabric>:<version>...
set -u
specs=("$@")
set --
. "$(cd "$(dirname "$0")" && pwd)/stop.sh"

modrinth() { # project loader version file
  local url
  url="$(curl -fsS -A "$ua" -G "https://api.modrinth.com/v2/project/$1/version" --data-urlencode "loaders=[\"$2\"]" --data-urlencode "game_versions=[\"$3\"]" | jq -r '.[0].files[0].url')"
  echo "  $url"
  curl -fsSL --retry 3 -A "$ua" "$url" -o "$4"
}

fabric_server() { # version file
  local loader installer
  loader="$(curl -fsS -A "$ua" "https://meta.fabricmc.net/v2/versions/loader/$1" | jq -r '.[0].loader.version')"
  installer="$(curl -fsS -A "$ua" https://meta.fabricmc.net/v2/versions/installer | jq -r '.[0].version')"
  curl -fsSL --retry 3 -A "$ua" "https://meta.fabricmc.net/v2/versions/loader/$1/$loader/$installer/server/jar" -o "$2"
}

for spec in "${specs[@]}"; do
  type="${spec%%:*}" version="${spec#*:}"
  dir="$work/$type-$version" java="$(java_for "$version")"
  mkdir -p "$dir/plugins" "$dir/mods"
  echo "== $type $version"
  if [ "$type" = fabric ]; then
    fabric_server "$version" "$dir/server.jar"
    modrinth fabric-api fabric "$version" "$dir/mods/fabric-api.jar"
    modrinth luckperms fabric "$version" "$dir/mods/luckperms.jar"
  else
    fetch "$type" "$version" "$dir" || continue
    modrinth luckperms paper "$version" "$dir/plugins/luckperms.jar"
  fi
  echo eula=true > "$dir/eula.txt"
  printf 'online-mode=false\nenable-rcon=true\nrcon.port=25575\nrcon.password=lab\nmax-tick-time=60000\n' > "$dir/server.properties"
  start "$dir" "$java"
  plain=""
  [ "$type" != fabric ] || plain=1
  LP_RCON=127.0.0.1:25575 LP_PLAIN="$plain" "$LP_TEST" -test.run TestRealLuckPerms -test.v || failed=1
  grep -i luckperms "$dir/console.txt" | head -n 5 | cut -c1-300
  stop "$dir" "$java"
  rm -rf "$dir"
done
exit "${failed:-0}"
