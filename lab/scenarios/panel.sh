# shellcheck shell=bash
# panel IMAGE walk community|team, panel IMAGE flows, panel IMAGE admin: the installed panel in headless Chromium, from the setup link on.
part="${2:-}" mode="${3:-community}"
h=host1
memory=8192
declare -A ids=()
export NODE_PATH="$LAB/browser/node_modules" RUNNER_IP="$NET.1" S3_DIR="$LAB/s3/felis" MOJANG=no

install_browser() {
  mkdir -p "$LAB/browser"
  (cd "$LAB/browser" && npm init -y && timeout 300 npm install --silent playwright@1 && timeout 600 npx playwright install --with-deps chromium) > "$OUT/browser-install.log" 2>&1 && return 0
  tail -n 20 "$OUT/browser-install.log"
  return 1
}

# browse ACTION [ARG] ends at minute 75 at the latest, which leaves time for the last checks and the evidence.
browse() {
  local left=$((4500 - SECONDS))
  timeout --foreground "$((left > 60 ? left : 60))" env OUT="$OUT" node "$HERE/panel.cjs" "$@" > "$OUT/panel-$1.log" 2>&1 && return 0
  tail -n 25 "$OUT/panel-$1.log"
  return 1
}

# drive ACTION [ARG] runs the browser and adds each of its results to those of the scenario.
drive() {
  local verdict secs title details
  export PANEL_RESULTS="$OUT/panel-$1.tsv"
  : > "$PANEL_RESULTS"
  check "the browser gets to the end of: $*" browse "$@"
  while IFS=$'\t' read -r verdict secs title details; do
    if [ "$verdict" = PASS ]; then PASS=$((PASS + 1)); else FAIL=$((FAIL + 1)); fi
    note "$verdict (${secs}s) $title"
    [ -z "$details" ] || tr '\037' '\n' <<< "$details" | sed 's/^/      /' | tee -a "$OUT/results.txt"
  done < "$PANEL_RESULTS"
}

# people NAME:ROLE... creates the accounts and keeps their ids.
people() {
  local one
  for one in "$@"; do
    check "an account ${one%:*} with the role ${one#*:}" felis mkuser "${one%:*}" "${one#*:}"
    ids[${one%:*}]="$(sed -n 's/.* id //p' "$OUT/last.txt")"
  done
}

case "$part $mode" in
  "walk community" | "walk team" | "admin community") ;;
  "flows community") memory=10240 ;;
  *) check "panel.sh knows the part '$part $mode'" false; return 0 ;;
esac

machine "$h" "$1" 11 "$memory" 4 60G
prepare_host "$h"
use_host "$h"
check "Chromium is ready on the runner" install_browser
check "install" install_felis "$h" install-1
check "the panel answers" panel_up 300
check "the platform pods are healthy after the install" settled "$h" 420
link="$(grep -oE 'setup#token=[A-Za-z0-9_-]+' "$OUT/install-1.log" | tail -1)"
check "the installer prints a setup link" test -n "$link"

say "the setup wizard"
export SETUP_LINK="$FELIS_BASE/$link"
drive wizard
signin=$FAIL
check "the password set in the wizard signs the Owner in" signed_in 30
if [ "$FAIL" -gt "$signin" ]; then
  note "nothing else can be tested without an Owner"
  return 0
fi

say "people and servers for: $part $mode"
before=$FAIL
check "community mode" felis feature mode=community customImages=true allowSubmissions=true
case "$part" in
  walk)
    people anna:admin uma:user vic:user otto:user mira:user
    check "a server" felis mksrv alpha
    check "it stays up without players" never_idle alpha
    check "it runs" awake alpha 600
    check "otto is its operator" felis api main PUT "/api/v1/servers/alpha/collaborators/${ids[otto]}" '{"role":"operator"}'
    check "mira is its manager" felis api main PUT "/api/v1/servers/alpha/collaborators/${ids[mira]}" '{"role":"manager"}'
    check "a second server, which stays stopped" felis mksrv gamma
    check "it belongs to uma" felis api main POST /api/v1/servers/gamma/assignment "{\"user_id\":\"${ids[uma]}\",\"allow_over_quota\":true}"
    check "it is protected" felis api main PUT /api/v1/servers/gamma/protection '{"protected":true}'
    check "$mode mode" felis feature mode="$mode"
    export WALK_USER="${ids[uma]}"
    ;;
  flows)
    people anna:admin uma:user mira:user
    check "uma may have one server" felis api main PUT "/api/v1/users/${ids[uma]}/quotas" '{"max_servers":1,"max_memory_mb":4096,"max_storage_gb":10}'
    check "uma has a linked player, which creating a server requires" felis api main POST "/api/v1/users/${ids[uma]}/links" '{"mc_uuid":"7d1b6a52-3c4e-4f7a-9b21-0a1b2c3d4e5f"}'
    check "servers can be created" felis mksrv anchor
    if root "$h" 'curl -fsS -m 15 -o /dev/null https://api.mojang.com/users/profiles/minecraft/jeb_'; then
      MOJANG=yes
    else
      note "not tested: the whitelist, because Mojang does not tell the machine who jeb_ is"
    fi
    ;;
  admin)
    sudo mkdir -p "$S3_DIR" && sudo chmod -R 777 "$LAB/s3"
    check "a bucket on the runner" docker run -d --name s3 -p "$NET.1:7070:7070" -v "$LAB/s3:/data" docker.io/versity/versitygw:v1.12.0 --access lab-access --secret lab-secret-key posix /data
    check "a server for the node page" felis mksrv anchor
    ;;
esac
if [ "$FAIL" -gt "$before" ]; then
  note "the browser does not start without its people and servers"
  return 0
fi

say "the browser: $part $mode"
if [ "$part" = walk ]; then drive walk "$mode"; else drive "$part"; fi
check "the platform pods are healthy after the browser" settled "$h" 300
