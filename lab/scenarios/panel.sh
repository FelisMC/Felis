# shellcheck shell=bash
# panel IMAGE walk community|team, panel IMAGE flows|admin|careful: the installed panel in headless Chromium, from the setup link on.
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
  local left=$((4500 - SECONDS)) script=panel.cjs
  [ "$1" != careful ] || script=panel-careful.cjs
  timeout --foreground "$((left > 60 ? left : 60))" env OUT="$OUT" node "$HERE/$script" "$@" > "$OUT/panel-$1.log" 2>&1 && return 0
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

# aside TITLE COMMAND... is a check whose failure touches one section only, so the browser still starts.
aside() {
  local failed=$FAIL
  check "$@"
  before=$((before + FAIL - failed))
}

# The host's network keeps Docker from adding an interface, which would make the browser drop its requests.
bucket() {
  sudo mkdir -p "$S3_DIR" && sudo chmod -R 777 "$LAB/s3" \
    && docker run -d --name s3 --network host -v "$LAB/s3:/data" docker.io/versity/versitygw:v1.12.0 --port "$NET.1:7070" --access lab-access --secret lab-secret-key posix /data
}

api_keys() {
  local now
  now="$(set -o pipefail; felis api main GET /api/v1/settings/api-tokens | head -1)" || return 1
  felis api main PUT /api/v1/settings/api-tokens "$(jq -c '.enabled = true' <<< "$now")"
}

# migrating PLAYER starts an account migration with the call the proxy makes for /felis migrate.
migrating() {
  local token address
  token="$(root "$h" "k3s kubectl -n felis get secret felis-service-token -o jsonpath={.data.token}" | base64 -d)"
  address="$(root "$h" "k3s kubectl -n felis get service felis-api-internal -o jsonpath={.spec.clusterIP}")"
  root "$h" "curl -fsS -m 30 -H 'Authorization: Bearer $token' -H 'Content-Type: application/json' -d '{\"mc_uuid\":\"$1\"}' http://$address:8081/api/v1/internal/account/migrate/start"
}

# luckperms SERVER adds LuckPerms, which already knows the player LabAnna, to a server that never ran.
luckperms() {
  local jar="$LAB/LuckPerms.jar" folder
  curl -fsSL -m 300 --retry 3 -A lab-check/1 -o "$jar" https://cdn.modrinth.com/data/Vebnzrzj/versions/kDV5uNjT/LuckPerms-Bukkit-5.5.95.jar || return 1
  for folder in plugins plugins/LuckPerms plugins/LuckPerms/yaml-storage; do
    python3 "$HERE/software.py" folder "$1" "$folder" || return 1
  done
  felis put "$1" plugins/LuckPerms/config.yml "storage-method: yaml" \
    && felis put "$1" plugins/LuckPerms/yaml-storage/uuidcache.txt "5b0f6a1e-2f4c-3d8a-9c11-6f0a7d2e4b93:LabAnna" \
    && python3 "$HERE/software.py" upload "$1" plugins/LuckPerms.jar "$jar"
}

case "$part $mode" in
  "walk community" | "walk team" | "admin community") ;;
  "flows community" | "careful community") memory=10240 ;;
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
    check "a bucket on the runner" bucket
    check "a server for the node page" felis mksrv anchor
    ;;
  careful)
    people anna:admin otto:user kim:user nora:user mira:user
    player=7d1b6a52-3c4e-4f7a-9b21-0a1b2c3d4e5f
    export KIM="${ids[kim]}" OTTO="${ids[otto]}" SOURCE_URL=http://11.77.0.1:8088
    check "a server" felis mksrv alpha
    aside "it gets LuckPerms" luckperms alpha
    check "it stays up without players" never_idle alpha
    check "it runs" awake alpha 600
    check "otto is its operator" felis api main PUT "/api/v1/servers/alpha/collaborators/$OTTO" '{"role":"operator"}'
    check "a second server, which stays stopped" felis mksrv spare
    check "it has a file" within 120 felis put spare marker.txt "in the backup"
    aside "a backup of it is started" within 120 felis api main POST /api/v1/servers/spare/backup
    aside "the backup is stored" backed_up spare manual 300
    aside "every tag of an image is allowed" felis api main POST /api/v1/images '{"image_ref":"registry.k8s.io/pause:*"}'
    aside "a server with one of its tags" felis api main POST /api/v1/servers '{"name":"imaged","subdomain":"imaged","memory":"1Gi","storage":"2Gi","image":"registry.k8s.io/pause:3.9"}'
    aside "API keys are allowed" api_keys
    aside "mira has a linked player" felis api main POST "/api/v1/users/${ids[mira]}/links" "{\"mc_uuid\":\"$player\"}"
    aside "mira starts an account migration" migrating "$player"
    aside "a bucket on the runner" bucket
    # The platform refuses downloads from private addresses, so the runner also answers at one that counts as public.
    aside "a public address on the runner" sudo ip addr add 11.77.0.1/32 dev br-lab
    ;;
esac
if [ "$FAIL" -gt "$before" ]; then
  note "the browser does not start without its people and servers"
  return 0
fi

say "the browser: $part $mode"
if [ "$part" = walk ]; then drive walk "$mode"; else drive "$part"; fi
check "the platform pods are healthy after the browser" settled "$h" 300
