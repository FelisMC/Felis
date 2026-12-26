# shellcheck shell=bash
# images IMAGE PART [IMAGE2]: mod packs and custom images; PART is build, server, storage, offsite or mail.
. "$HERE/cluster.sh"
h=host1
REG=registry.felis.svc:5000
CTX="$LAB/ctx"
BOX="$OUT/mail.jsonl"
OLD="from the old host"
mkdir -p "$CTX"

img() { python3 "$HERE/images.py" "$@"; }

kube() {
  local host="$1"
  shift
  root "$host" "k3s kubectl $*"
}

# platform HOST IMAGE LAST_OCTET MEM_MB
platform() {
  say "a fresh platform on $2"
  machine "$1" "$2" "$3" "$4" 4 60G
  prepare_host "$1"
  use_host "$1"
  check "install" install_felis "$1" "install-$1"
  check "the panel answers" panel_up 300
  check "first run" first_run "install-$1"
}

people() {
  check "community mode" felis feature mode=community
  check "an admin account" felis mkuser anna admin
  check "a player account" felis mkuser ben user
}

# images_on HOST turns the feature on and waits for what a build needs.
images_on() {
  check "custom images and mod packs can be turned on" felis feature mode=community customImages=true allowSubmissions=true
  check "turning them on copies the build tools without another step" tools_ready "$1"
  check "the documented Java base images are in the registry" base_images "$1"
}

tools_ready() {
  local jobs job end=$((SECONDS + 1500))
  local ok='^felis-build-tools-[0-9]{8}-[0-9]{6}=1/' bad='^felis-build-tools-[0-9]{8}-[0-9]{6}=[0-9]*/True'
  while ((SECONDS < end)); do
    jobs="$(kube "$1" "-n felis get jobs -o jsonpath='{range .items[*]}{.metadata.name}={.status.succeeded}/{.status.conditions[?(@.type==\"Failed\")].status} {end}'")"
    for job in $jobs; do
      [[ "$job" =~ $ok ]] && return 0
      [[ "$job" =~ $bad ]] && { echo "$jobs"; return 1; }
    done
    sleep 5
  done
  echo "jobs: $jobs"
  return 1
}

# digest_of HOST REF prints the digest a tag has in the platform's registry, or absent.
digest_of() {
  local path="${2#"$REG"/}" answer
  answer="$(root "$1" "curl -sI -m 20 -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json' http://\$(k3s kubectl -n felis get svc registry -o jsonpath={.spec.clusterIP}):5000/v2/${path%:*}/manifests/${path##*:}" | tr -d '\r')"
  case "$answer" in
    'HTTP/1.1 200'*) awk 'tolower($1) == "docker-content-digest:" { print $2 }' <<< "$answer" ;;
    'HTTP/1.1 404'*) echo absent ;;
    *) echo "the registry answers: $answer" >&2; return 1 ;;
  esac
}

in_registry() {
  local digest
  digest="$(digest_of "$1" "$2")" || return 1
  echo "$2 is $digest"
  [[ "$digest" == sha256:* ]]
}

base_images() {
  local tag
  for tag in 8 17 21 25; do in_registry "$1" "$REG/mirror/eclipse-temurin:$tag-jre" || return 1; done
}

# submitted KEY KIND [ARGS] sends a new pack as the player and approves it as the admin.
submitted() {
  local key="$1"
  shift
  img ctx "$CTX/$key.tgz" "$@" && img create ben "$key" && img upload ben "$key" "$CTX/$key.tgz" && img approve "$key"
}

# reach HOST KEY STEP running|over [SECS] watches one step of the build pod.
reach() {
  local id want
  id="$(img recall "$2" build)" || return 1
  if [ "$4" = running ]; then want=";$3=2"; else want=";$3=/0;"; fi
  root "$1" "
    end=\$((SECONDS + ${5:-900}))
    while ((SECONDS < end)); do
      now=\";\$(k3s kubectl -n felis-build get pod -l felis.lolicon.best/build-id=$id -o jsonpath='{range .items[*].status.initContainerStatuses[*]}{.name}={.state.running.startedAt}/{.state.terminated.exitCode};{end}{range .items[*].status.containerStatuses[*]}{.name}={.state.running.startedAt}/{.state.terminated.exitCode};{end}' 2>/dev/null)\"
      case \"\$now\" in
        *'$want'*) echo \"\$now\"; exit 0 ;;
        *';$3=/'[0-9]*) echo \"$3 is over: \$now\"; exit 1 ;;
      esac
      sleep 0.2
    done
    echo \"\$now\"
    exit 1"
}

# waits_for_turn KEY wants the approved build still queued.
waits_for_turn() {
  local now
  now="$(img state "$1")"
  echo "the build is $now"
  [ "$now" = pending ]
}

# registry_killed HOST succeeds only when kubectl names the pod it deleted.
registry_killed() {
  local gone
  gone="$(kube "$1" "-n felis delete pod -l app.kubernetes.io/component=registry --force --grace-period=0 2>&1")"
  echo "$gone"
  grep -qE '^pod .*deleted' <<< "$gone"
}

# tools_by_hand HOST runs the documented command and waits for the Job it names.
tools_by_hand() {
  local said job
  said="$(on "$1" 'sudo felis mirror-build-tools')" || return 1
  echo "$said"
  job="$(grep -oE 'felis-build-tools-[0-9]+' <<< "$said" | head -1)"
  [ -n "$job" ] && kube "$1" "-n felis wait --for=condition=complete job/$job --timeout=900s"
}

build_stopped() {
  local id pods end=$((SECONDS + 120))
  id="$(img recall "$2" build)" || return 1
  while ((SECONDS < end)); do
    pods="$(kube "$1" "-n felis-build get pods -l felis.lolicon.best/build-id=$id --field-selector=status.phase!=Succeeded,status.phase!=Failed -o name")" && [ -z "$pods" ] && return 0
    sleep 3
  done
  echo "still there: $pods"
  return 1
}

# told_the_truth HOST KEY compares the recorded result of a new tag's build with the registry and the whitelist.
told_the_truth() {
  local state digest
  sleep 20
  state="$(img state "$2")" && digest="$(digest_of "$1" "$(img recall "$2" image)")" || return 1
  echo "the build says $state, the registry holds $digest"
  if [ "$state" = succeeded ]; then
    [ "$digest" != absent ] && img listed "$2"
  else
    [ "$digest" = absent ] && img listed "$2" no
  fi
}

used() { root "$1" 'sync; df -B1 --output=used / | tail -1 | tr -d " "'; }

# disk_back HOST BYTES GIB waits until at most GIB more than BYTES are in use.
disk_back() {
  local now end=$((SECONDS + 600))
  while :; do
    now="$(used "$1")" || return 1
    echo "$(date +%T) $(((now - $2) >> 20)) MiB above the start"
    ((now - $2 < $3 << 30)) && return 0
    ((SECONDS < end)) || return 1
    sleep 20
  done
}

fetch_paper() {
  local lock="$HERE/../deploy/game-stack.lock"
  curl -fsSL --retry 5 --retry-all-errors -o "$CTX/paper.jar" "$(sed -n 's/^PAPER_JAR_URL=//p' "$lock")" &&
    echo "$(sed -n 's/^PAPER_JAR_SHA256=//p' "$lock")  $CTX/paper.jar" | sha256sum -c
}

paper_pack() { submitted "$1" paper "$CTX/paper.jar" "$HERE/../deploy/paper/entrypoint.sh" "$2"; }

console() {
  local got
  got="$(felis api main POST "/api/v1/servers/$1/command" '{"command":"list"}')"
  echo "$got"
  grep -qi 'players online' <<< "$got"
}

marker_is() {
  local got
  got="$(kube "$1" "-n minecraft exec $2-0 -c minecraft -- cat /lab-marker.txt")"
  echo "the image says: $got"
  [ "$got" = "$3" ]
}

pinned() {
  local got
  got="$(kube "$1" "-n minecraft get minecraftserver $2 -o jsonpath={.spec.image}")"
  echo "$2 is set to $got, expected $3"
  [ "$got" = "$3" ]
}

runs_digest() {
  local got end=$((SECONDS + 300))
  while ((SECONDS < end)); do
    got="$(kube "$1" "-n minecraft get pod $2-0 -o jsonpath='{.status.containerStatuses[?(@.name==\"minecraft\")].imageID}'" 2>&1)"
    [[ "$got" == *"@$3" ]] && return 0
    sleep 3
  done
  echo "$2 runs $got, expected $3"
  return 1
}

outside_digest() { docker buildx imagetools inspect "$1" --format '{{json .Manifest}}' | jq -r .digest; }

server_json() { printf '{"name":"%s","subdomain":"%s","memory":"1Gi","storage":"2Gi","image":"%s"}' "$1" "$1" "$2"; }

# gateway NAME PORT DIR ACCESS SECRET [FLAGS] serves the directories under DIR as buckets.
gateway() {
  docker run -d --name "$1" -p "$NET.1:$2:7070" -v "$3:/data" docker.io/versity/versitygw:v1.12.0 --access "$4" --secret "$5" "${@:6}" posix /data
}

# s3 PORT ACCESS SECRET ARGS
s3() {
  AWS_ACCESS_KEY_ID="$2" AWS_SECRET_ACCESS_KEY="$3" AWS_EC2_METADATA_DISABLED=true \
    aws --endpoint-url "http://$NET.1:$1" --region us-east-1 --cli-read-timeout 20 s3api "${@:4}"
}

rw_serves() {
  local end=$((SECONDS + 60))
  while ((SECONDS < end)); do
    s3 "$1" lab-access lab-secret-key put-object --bucket "$2" --key lab-probe --body "$HERE/run.txt" &&
      s3 "$1" lab-access lab-secret-key delete-object --bucket "$2" --key lab-probe && return 0
    sleep 2
  done
  return 1
}

ro_serves() {
  local answer
  within 60 s3 7071 lab-reader lab-reader-key list-objects-v2 --bucket felis || return 1
  answer="$(s3 7071 lab-reader lab-reader-key put-object --bucket felis --key lab-probe --body "$HERE/run.txt" 2>&1)" && { echo "the second account can write"; return 1; }
  echo "$answer"
  grep -qi denied <<< "$answer"
}

buckets_up() {
  sudo mkdir -p "$LAB/s3/felis" "$LAB/s3b/second"
  sudo chmod -R 777 "$LAB/s3" "$LAB/s3b"
  gateway s3 7070 "$LAB/s3" lab-access lab-secret-key
  gateway s3ro 7071 "$LAB/s3" lab-reader lab-reader-key --readonly
  check "lab: the bucket takes objects" rw_serves 7070 felis
  check "lab: the second account may read the bucket and cannot write" ro_serves
}

host_view() { felis api main GET /api/v1/platform/host | head -1; }

# store PORT BUCKET ACCESS SECRET
store() {
  printf '{"action":"storage-configure","params":{"mode":"s3","endpoint":"http://%s:%s","bucket":"%s","region":"us-east-1"},"secrets":{"accessKey":"%s","secretKey":"%s"},"confirmMaintenance":true}' "$NET.1" "$@"
}

LOCAL='{"action":"storage-configure","params":{"mode":"local"},"confirmMaintenance":true}'

stored_on() {
  local view
  view="$(host_view | jq -c .storage)"
  echo "$view"
  [ "$(jq -r .mode <<< "$view")" = "$1" ]
}

# switch_store JSON MODE follows a change through the panel's restart.
switch_store() { node_task "$1" 600 && sleep 10 && panel_up 240 && kube "$h" "-n felis rollout status deploy/felis-api --timeout=240s" && stored_on "$2"; }

# store_refused TITLE PATTERN JSON expects a refusal when saving and puts the local store back if it was taken.
store_refused() {
  local before=$FAIL
  check "$1" node_refuses "$3" "$2"
  ((FAIL == before)) || stored_on local || switch_store "$LOCAL" local || true
}

secret_hidden() {
  local view
  view="$(host_view)"
  jq -e .storage <<< "$view" > /dev/null && ! grep -q lab-secret-key <<< "$view"
}

# in_bucket KEY compares the object on the runner's disk with what was uploaded.
in_bucket() {
  local id sha file got
  id="$(img recall "$1" submission)" && sha="$(img recall "$1" sha)" || return 1
  file="$(sudo find "$LAB/s3/felis" -type f -path "*$id*" | head -1)"
  [ -n "$file" ] || { echo "nothing of $id is in the bucket"; return 1; }
  got="$(sudo sha256sum "$file")"
  echo "$got, sent was $sha"
  [ "${got%% *}" = "$sha" ]
}

# offsite PORT BUCKET ACCESS SECRET [KEY]
offsite() {
  printf '{"action":"offsite-configure","params":{"endpoint":"http://%s:%s","bucket":"%s","region":"us-east-1"},"secrets":{"accessKey":"%s","secretKey":"%s"%s},"confirmMaintenance":false}' \
    "$NET.1" "$1" "$2" "$3" "$4" "${5:+,\"key\":\"$5\"}"
}

SYNC='{"action":"offsite-sync","params":{},"confirmMaintenance":false}'

offsite_bucket() {
  local view
  view="$(host_view | jq -c .offsite)"
  echo "$view"
  [ "$(jq -r .bucket <<< "$view")" = "$1" ]
}

# sync_is HOST running|over [SECS]
sync_is() {
  local jobs now active='felis-offsite-[^;=]*=1;' end=$((SECONDS + ${3:-120}))
  while ((SECONDS < end)); do
    if jobs="$(kube "$1" "-n felis get jobs -o jsonpath='{range .items[*]}{.metadata.name}={.status.active};{end}'")"; then
      now=over
      [[ "$jobs" =~ $active ]] && now=running
      [ "$now" = "$2" ] && return 0
    fi
    sleep 2
  done
  echo "jobs: $jobs"
  return 1
}

# synced BUCKET SINCE [SECS] waits for a sync that succeeded after SINCE.
synced() {
  local off end=$((SECONDS + ${3:-900}))
  while ((SECONDS < end)); do
    off="$(host_view | jq -c .offsite)"
    jq -e --arg b "$1" --arg t "$2" '.status.bucket == $b and (.status.last_success // "") >= $t and (.status.last_error // "") == ""' <<< "$off" > /dev/null 2>&1 && return 0
    sleep 5
  done
  echo "$off"
  return 1
}

restore_ends() {
  local task="" end=$((SECONDS + 1800))
  while ((SECONDS < end)); do
    if ! task="$(felis api main GET /api/v1/settings/node-control | head -1 | jq -c '[.tasks[] | select(.request.action == "restore-host")][0] | {state, stage, error, log}' 2> /dev/null)" || [ -z "$task" ]; then
      felis owner
    fi
    case "$(jq -r .state <<< "$task" 2> /dev/null)" in
      succeeded) echo "$task"; return 0 ;;
      failed) echo "$task"; return 1 ;;
    esac
    sleep 8
  done
  echo "$task"
  return 1
}

sink_up() {
  python3 "$HERE/images.py" sink "$NET.1" 2525 "$BOX" >> "$OUT/sink.log" 2>&1 &
  SINK=$!
  for _ in {1..50}; do
    (exec 3<> "/dev/tcp/$NET.1/2525") 2> /dev/null && return 0
    sleep 0.2
  done
  return 1
}

sink_down() {
  kill "$SINK" 2> /dev/null
  wait "$SINK" 2> /dev/null
  ! (exec 3<> "/dev/tcp/$NET.1/2525") 2> /dev/null
}

kill_game() {
  root "$1" "
    id=\$(k3s crictl ps -q --label io.kubernetes.pod.name=$2-0 --label io.kubernetes.container.name=minecraft | head -1)
    [ -n \"\$id\" ] || { echo 'no game container'; exit 1; }
    pid=\$(k3s crictl inspect -o go-template --template '{{.info.pid}}' \"\$id\")
    echo \"container \$id, process \$pid\"
    [ \"\$pid\" -gt 1 ] && kill -9 \"\$pid\" && sleep 2 && ! kill -0 \"\$pid\" 2>/dev/null"
}

part_build() {
  local kind n before now ref
  platform "$h" "$image" 11 10240
  people

  say "while custom images are off"
  check "a mod pack is refused with the reason" img answers 403 feature_disabled ben POST /api/v1/me/submissions '{"display_name":"too early"}'
  check "a whitelist entry is refused with the reason" img answers 403 feature_disabled anna POST /api/v1/images '{"image_ref":"registry.k8s.io/pause:3.10"}'
  images_on "$h"

  say "a mod pack from the upload to the whitelist"
  img ctx "$CTX/pack.tgz" padded 70
  check "a new submission" img create ben pack
  check "the first part of the upload" img upload ben pack "$CTX/pack.tgz" part
  check "the upload continues after the first part" img upload ben pack "$CTX/pack.tgz" resume
  check "the admin downloads the same bytes and approves" img approve pack

  for kind in notgzip nodocker symlink truncated; do img ctx "$CTX/$kind.tgz" "$kind"; done
  check "a submission for broken archives" img create ben repair
  check "an archive without gzip is refused with the reason" img refused_upload ben repair "$CTX/notgzip.tgz" 400 gzip
  check "an archive without a Dockerfile is refused with the reason" img refused_upload ben repair "$CTX/nodocker.tgz" 400 Dockerfile
  check "an archive with a link is refused with the reason" img refused_upload ben repair "$CTX/symlink.tgz" 400 link
  check "an archive that was cut off is refused with the reason" img refused_upload ben repair "$CTX/truncated.tgz" 400 tarball
  check "a sound archive then goes through on the same submission" img upload ben repair "$CTX/pack.tgz"

  check "the build succeeds" img ended pack succeeded 1500
  ref="$(img recall pack image)"
  check "its image is on the whitelist" img listed pack
  check "its image is in the registry" in_registry "$h" "$ref"
  check "the player sees the result" img seen ben pack succeeded

  say "a RUN step that fails"
  check "the pack is accepted" submitted broken fail
  check "the build fails and names the exit code of the step" img ended broken failed 900 "exit code: 7"
  check "the player reads the same reason" img seen ben broken failed "exit code: 7"
  check "the log holds what the step printed" img log broken lab-42-printed
  check "the image is not offered" img listed broken no

  say "cancelling a build"
  check "a long build is accepted" submitted slow sleep 900
  check "it runs" reach "$h" slow build running
  check "it can be cancelled" img cancel slow
  check "it ends as cancelled" img ended slow cancelled 120
  check "nothing of it keeps running" build_stopped "$h" slow
  check "neither the registry nor the whitelist has its image" told_the_truth "$h" slow

  say "the API restarts during a build"
  check "a build is accepted" submitted restart sleep 60
  check "it runs" reach "$h" restart build running
  check "the API restarts" kube "$h" "-n felis rollout restart deploy/felis-api && k3s kubectl -n felis rollout status deploy/felis-api --timeout=240s"
  check "the panel answers" panel_up 240
  check "the build succeeds all the same" img ended restart succeeded 900
  check "its image is on the whitelist" img listed restart

  say "cancelling at the push"
  check "a big image is accepted" submitted big big 1200
  check "its push runs" reach "$h" big push running
  check "cancel is answered" img cancel big
  check "the build ends" img ended big any 300
  check "its result agrees with the registry and the whitelist" told_the_truth "$h" big
  check "a small image is accepted" submitted late marker late
  check "its push is over" reach "$h" late push over
  check "cancel is answered" img cancel late
  check "the build ends" img ended late any 300
  check "its result agrees with the registry and the whitelist" told_the_truth "$h" late

  say "the registry pod dies during a push"
  check "a big image is accepted" submitted torn big 1200
  check "its push runs" reach "$h" torn push running
  check "the registry pod is killed" registry_killed "$h"
  check "the build ends and a failure names the push" img ended torn any 900 push
  check "the registry is back" kube "$h" "-n felis rollout status deploy/registry --timeout=300s"
  check "the result agrees with the registry and the whitelist" told_the_truth "$h" torn

  say "eight builds in a row"
  root "$h" 'fstrim -a > /dev/null 2>&1; true'
  before="$(used "$h")"
  before="${before:-0}"
  note "disk use before the row: $((before >> 20)) MiB"
  for n in {1..8}; do check "build $n is accepted" img build pack "$REG/lab/row:$n" "row$n"; done
  for n in {1..8}; do
    check "build $n succeeds" img ended "row$n" succeeded 1500
    now="$(used "$h")"
    note "disk use after build $n: $(((${now:-0} - before) >> 20)) MiB above the start"
    root "$h" 'fstrim -a > /dev/null 2>&1; true'
  done
  check "the disk use falls back to within 4 GiB of the start" disk_back "$h" "$before" 4
}

part_server() {
  local ref pin outside older ext=registry.k8s.io/pause
  platform "$h" "$image" 11 8192
  people
  images_on "$h"

  say "a server from a built image"
  check "lab: download Paper" fetch_paper
  check "a Paper pack is accepted" paper_pack first "first build"
  check "another pack is accepted" submitted other marker "second build"
  check "the Paper image is built" img ended first succeeded 1500
  ref="$(img recall first image)"
  pin="$(digest_of "$h" "$ref")"
  check "a server from it" img server packed "$ref"
  check "the server is fixed to the build behind the tag" pinned "$h" packed "$ref@$pin"
  check "it does not hibernate" never_idle packed
  check "it runs" awake packed 600
  check "its container runs that build" runs_digest "$h" packed "$pin"
  check "its console answers" console packed

  say "the tag moves on"
  check "a build by hand for the same tag" img build other "$ref" moved
  check "it succeeds" img ended moved succeeded 1500
  check "the tag names the new build" bash -c '[[ "$1" == sha256:* && "$1" != "$2" ]]' _ "$(digest_of "$h" "$ref")" "$pin"
  check "the server stops" stopped packed 300
  check "it starts again" awake packed 600
  check "it still runs the first build" marker_is "$h" packed "first build"
  check "and is still fixed to it" pinned "$h" packed "$ref@$pin"

  say "images from elsewhere"
  outside="$(outside_digest "$ext:3.10")"
  older="$(outside_digest "$ext:3.9")"
  check "lab: two digests of an outside image" bash -c '[[ "$1" == sha256:* && "$2" == sha256:* && "$1" != "$2" ]]' _ "$outside" "$older"
  check "an image that is on no list is refused" img answers 400 image_not_whitelisted main POST /api/v1/servers "$(server_json unlisted "$ext:3.10")"
  check "an entry with a digest" img answers 201 "$outside" anna POST /api/v1/images "{\"image_ref\":\"$ext@$outside\"}"
  check "a server from that digest" img server outside "$ext@$outside"
  check "start it" felis api main POST /api/v1/servers/outside/wake
  check "its container runs exactly that digest" runs_digest "$h" outside "$outside"
  check "another digest of the repository is refused" img answers 400 image_not_whitelisted main POST /api/v1/servers "$(server_json older "$ext@$older")"
  check "an entry with a wildcard" img answers 201 "$ext:*" anna POST /api/v1/images "{\"image_ref\":\"$ext:*\"}"
  check "a tag under the wildcard" img server wildcard "$ext:3.9"
  check "the server is fixed to what the tag names now" pinned "$h" wildcard "$ext:3.9@$older"
  check "the asterisk itself is no tag" img answers 400 "" main POST /api/v1/servers "$(server_json asterisk "$ext:*")"
  check "the wildcard does not cover a similar name" img answers 400 image_not_whitelisted main POST /api/v1/servers "$(server_json similar "$ext-amd64:3.9")"
  check "the wildcard can be removed" img answers 204 "" anna DELETE "/api/v1/images?ref=registry.k8s.io%2Fpause%3A%2A"
  check "its tags are then refused" img answers 400 image_not_whitelisted main POST /api/v1/servers "$(server_json removed "$ext:3.8")"
}

part_storage() {
  local url body n
  buckets_up
  platform "$h" "$image" 11 8192
  people
  images_on "$h"

  img ctx "$CTX/early.tgz" marker early
  img ctx "$CTX/before.tgz" marker before
  img ctx "$CTX/first.tgz" marker first
  img ctx "$CTX/second.tgz" padded 70

  say "uploads that are still needed"
  check "a pack on the local store" img create ben early
  check "its upload" img upload ben early "$CTX/early.tgz"
  check "the store stays while the pack waits for review" node_refuses "$(store 7070 felis lab-access lab-secret-key)" 'wait for review'
  check "the pack is approved" img approve early
  check "the store stays while the build needs the pack" node_refuses "$(store 7070 felis lab-access lab-secret-key)" 'builds still use'
  check "the build succeeds" img ended early succeeded 1500

  say "credentials that must not be saved"
  store_refused "a wrong secret key is refused with the reason" credential "$(store 7070 felis lab-access wrong-secret-key)"
  store_refused "a bucket that does not exist is refused with the reason" bucket "$(store 7070 nowhere lab-access lab-secret-key)"
  store_refused "credentials that can only read are refused with the reason" 'writ|denied|read.only|credential' "$(store 7071 felis lab-reader lab-reader-key)"
  check "after the refusals the local store is still set" stored_on local
  check "and takes uploads" submitted late marker late
  check "the build from it succeeds" img ended late succeeded 1500

  say "the bucket"
  check "the bucket is taken over" switch_store "$(store 7070 felis lab-access lab-secret-key)" s3
  check "the panel does not show the secret key" secret_hidden
  check "a new pack" img create ben first
  check "its upload" img upload ben first "$CTX/first.tgz"
  check "the bucket holds the same bytes" in_bucket first
  check "another pack that waits for review" img create ben before
  check "its upload to the bucket" img upload ben before "$CTX/before.tgz"
  check "the bucket holds it too" in_bucket before
  check "the admin approves a pack from the bucket" img approve first
  check "it is built" img ended first succeeded 1500

  say "the bucket goes away"
  check "a pack in parts" img create ben second
  check "its first part" img upload ben second "$CTX/second.tgz" part
  docker kill s3
  check "the rest of the upload answers 503 and names the store" img refused_upload ben second "$CTX/second.tgz" 503 uploads_store_unavailable resume
  url="/api/v1/submissions/$(img recall before submission)/approve"
  body="{\"expected_digest\":\"$(img recall before sha)\"}"
  check "approving answers 503" img answers 503 "" anna POST "$url" "$body"
  check "the player's list still answers" img answers 200 '"submissions"' ben GET /api/v1/me/submissions
  check "the admin's list still answers" img answers 200 '"submissions"' anna GET /api/v1/submissions
  check "a bucket that does not answer is refused with the reason" node_refuses "$(store 7070 felis lab-access lab-secret-key)" 'reach|connect'
  docker start s3
  check "lab: the bucket is back" rw_serves 7070 felis
  check "the same upload continues where it stood" img upload ben second "$CTX/second.tgz" resume
  check "the bucket holds the same bytes" in_bucket second

  say "the bucket goes away between approval and build"
  for n in 1 2; do
    check "long build $n is accepted" submitted "hold$n" sleep 900
    check "long build $n runs" reach "$h" "hold$n" build running
  done
  check "a third pack is approved" img approve second
  check "its build waits for a free place" waits_for_turn second
  docker kill s3
  for n in 1 2; do check "long build $n is cancelled" img cancel "hold$n"; done
  check "the waiting build fails and names the build context" img ended second failed 600 context
  docker start s3
  check "lab: the bucket is back" rw_serves 7070 felis
  check "the refused approval works now" img approve before
  check "a build by hand from the same pack" img build second "$REG/lab/again:1" again
  check "it succeeds" img ended again succeeded 1500
  check "the approved pack is built" img ended before succeeded 1500

  say "back to the local store"
  check "the local store is taken again" switch_store "$LOCAL" local
  docker kill s3
  img ctx "$CTX/last.tgz" marker last
  check "a pack without the bucket is taken, reviewed and approved" submitted last marker last
  check "it is built" img ended last succeeded 1500
}

part_offsite() {
  local ref pin key since before name
  buckets_up
  gateway s3b 7072 "$LAB/s3b" lab-access lab-secret-key
  check "lab: the second bucket takes objects" rw_serves 7072 second

  platform old "$image" 11 7168
  people
  images_on old
  check "lab: download Paper" fetch_paper
  check "a Paper pack is accepted" paper_pack first "first build"
  check "it is built" img ended first succeeded 1500
  ref="$(img recall first image)"
  pin="$(digest_of old "$ref")"
  check "a server from the built image" img server packed "$ref"
  check "a server with Paper on its volume" felis mksrv plain
  for name in packed plain; do
    check "$name does not hibernate" never_idle "$name"
    check "$name runs" awake "$name" 600
    check "$name gets a marker" felis put "$name" marker.txt "$OLD"
    check "a backup of $name by hand" felis api main POST "/api/v1/servers/$name/backup"
    check "it is stored" backed_up "$name" manual 600
  done
  img ctx "$CTX/waiting.tgz" marker waiting
  check "a pack that waits for review" img create ben waiting
  check "its upload" img upload ben waiting "$CTX/waiting.tgz"

  say "copies to a bucket"
  check "credentials that can only read are refused with the reason" node_refuses "$(offsite 7071 felis lab-reader lab-reader-key)" 'cannot write|denied'
  check "the bucket is taken over" node_task "$(offsite 7070 felis lab-access lab-secret-key)"
  key="$(felis api main POST /api/v1/platform/offsite/key | head -1 | jq -r .key)"
  check "the encryption key can be read" test "${#key}" -gt 20
  check "lab: no sync is running" sync_is old over 600
  docker pause s3
  check "a sync starts" node_task "$SYNC"
  check "it runs" sync_is old running
  check "another bucket is refused while the sync runs, with the reason" node_refuses "$(offsite 7072 second lab-access lab-secret-key)" 'still running'
  check "the bucket stays as it was" offsite_bucket felis
  docker unpause s3
  check "the sync ends" sync_is old over 900

  check "after the sync the other bucket is taken" node_task "$(offsite 7072 second lab-access lab-secret-key)"
  check "the panel shows it" offsite_bucket second
  since="$(date -u +%FT%TZ)"
  check "sync now" node_task "$SYNC"
  check "the sync to the other bucket succeeds" synced second "$since"

  say "the old host is lost"
  dump old
  power_off old
  sudo rm -f "$LAB/old.qcow2" "$LAB/old.conf"

  platform new "$image2" 12 7168
  check "the bucket and the old key" node_task "$(offsite 7072 second lab-access lab-secret-key "$key")"
  check "the rebuild starts" felis api main POST /api/v1/settings/node-control/tasks '{"action":"restore-host","params":{"takeOver":"true","force":"false"},"confirmMaintenance":true}'
  sleep 20
  check "the rebuild succeeds" restore_ends
  check "the panel answers" panel_up 300
  check "the Owner can sign in after the rebuild" signed_in 120
  check "the admin signs in with the old authenticator" felis login anna
  check "the player signs in with the old authenticator" felis login ben
  check "the whitelist came along" img listed first
  check "the built image came along unchanged" bash -c '[[ "$1" == sha256:* && "$1" == "$2" ]]' _ "$(digest_of new "$ref")" "$pin"
  check "the pack still waits for review with its bytes" img pending anna waiting
  for name in packed plain; do
    check "$name runs on the new host" awake "$name" 600
    check "the world of $name came along" felis expect "$name" marker.txt "$OLD"
  done
  check "the server from the image runs the old build" marker_is new packed "first build"
  check "its console answers" console packed

  say "the new host goes on"
  check "the waiting pack is approved" img approve waiting
  before=$FAIL
  check "the new host builds it without another step" img ended waiting succeeded 600
  if ((FAIL > before)); then
    img cancel waiting
    check "the documented command copies the build tools" tools_by_hand new
    check "a build by hand" img build waiting "$REG/lab/waiting:1" byhand
    check "it succeeds" img ended byhand succeeded 1500
  fi
  since="$(date -u +%FT%TZ)"
  check "the new host syncs to the bucket" node_task "$SYNC"
  check "without an error" synced second "$since"
}

part_mail() {
  local ben since name
  platform "$h" "$image" 11 8192
  check "community mode" felis feature mode=community
  check "a player account" felis mkuser ben user
  ben="$(sed -n 's/.* id //p' "$OUT/last.txt")"

  say "a mail relay"
  check "lab: the relay listens" sink_up
  since="$(date +%s)"
  check "the relay is saved" img smtp "$NET.1" 2525 felis@lab.test
  check "saving sends a test message to the sender" img mail "$BOX" felis@lab.test "$since" "" 60
  check "the Owner proves an address" img verify main owner@lab.test "$BOX"
  check "the player proves an address" img verify ben ben@lab.test "$BOX"

  say "signing in by mail"
  check "the Owner signs in with a mailed code" img mailsignin mailowner owner@lab.test "$BOX" owner
  check "the player signs in with a mailed code" img mailsignin mailben ben@lab.test "$BOX" ben
  check "a used code is refused" img answers 400 invalid_code stranger POST /api/v1/auth/email/verify "{\"email\":\"ben@lab.test\",\"code\":\"$(img recall mailben code)\"}"
  check "after the refusal nobody is signed in" img answers 401 "" stranger GET /api/v1/me
  since="$(date +%s)"
  check "an unknown address gets the same answer" img answers 202 '"sent"' stranger POST /api/v1/auth/email/start '{"email":"nobody@lab.test"}'
  sleep 20
  check "and no message" img mails "$BOX" nobody@lab.test "$since" "" 0

  say "two servers crash while the relay is down for 10 minutes"
  check "a server without an owner" felis mksrv plain
  check "a server of the player" img server bens paper "$ben"
  for name in plain bens; do
    check "$name does not hibernate" never_idle "$name"
    check "$name runs" awake "$name" 600
  done
  since="$(date +%s)"
  check "lab: the relay is down" sink_down
  for name in plain bens; do check "the game process of $name is killed" kill_game "$h" "$name"; done
  while (($(date +%s) < since + 600)); do sleep 5; done
  for name in plain bens; do check "$name runs again" felis wait "$name" Running 60; done
  check "lab: the relay is back" sink_up
  check "the Owner still hears of the crash of plain" img mail "$BOX" owner@lab.test "$since" "Server plain" 480
  check "the player still hears of the crash of bens" img mail "$BOX" ben@lab.test "$since" "Server bens" 480
  sleep 240
  check "the Owner gets one crash notice" img mails "$BOX" owner@lab.test "$since" "exited unexpectedly (exit code 137)" 1
  check "the player gets one crash notice" img mails "$BOX" ben@lab.test "$since" "exited unexpectedly (exit code 137)" 1
  check "signing in by mail works again" img mailsignin mailagain owner@lab.test "$BOX" owner
  sink_down || true
}

image="$1"
image2="${3:-$1}"
case "$2" in
  build|server|storage|offsite|mail) "part_$2" ;;
  *) check "a part named build, server, storage, offsite or mail" false ;;
esac
