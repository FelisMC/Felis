# shellcheck shell=bash
# worlds IMAGE: three servers on one host and the rough treatment their worlds have to survive.
h=host1
api=/api/v1/servers
servers=(alpha beta gamma)
reported=0
declare -A scores

worlds() { python3 "$HERE/worlds.py" "$@"; }
helper() { root "$h" "python3 /root/worlds.py $*"; }
kube() { root "$h" "k3s kubectl -n minecraft $*"; }
uid() { kube "get pod $1-0 -o jsonpath='{.metadata.uid}'" 2>/dev/null; }
vol() { root "$h" "ls -d /var/lib/rancher/k3s/storage/*_minecraft_world-$1-0"; }
boot_id() { root "$h" 'cat /proc/sys/kernel/random/boot_id' 2>/dev/null; }
patch() { felis api main PATCH "$api/$1" "$2"; }

# evidence PART records the state of the platform when a check of this part failed.
evidence() {
  note "$1 ended after $((SECONDS / 60)) minutes"
  ((FAIL > reported)) || return 0
  reported=$FAIL
  dump "$h"
  mv "$OUT/dump-$h.txt" "$OUT/dump-$h-$1.txt"
  worlds show "${servers[@]}" > "$OUT/servers-$1.txt" 2>&1
}

# mark SERVER VALUE puts a random file and a scoreboard value into the world and saves it.
mark() {
  local dir
  dir="$(vol "$1")/world"
  root "$h" "head -c 1048576 /dev/urandom > $dir/lab-marker.bin && chown --reference=$dir $dir/lab-marker.bin && sha256sum < $dir/lab-marker.bin" > "$OUT/marker-$1.txt" || return
  scores[$1]=$2
  worlds run "$1" "scoreboard players set lab lab $2" "$2" && worlds run "$1" "save-all flush" saved
}

# kept SERVER compares the world with the last mark.
kept() {
  local want got
  want="$(cat "$OUT/marker-$1.txt")"
  got="$(root "$h" "sha256sum < $(vol "$1")/world/lab-marker.bin")"
  echo "marker file: expected ${want:-nothing}, found ${got:-nothing}"
  [ -n "$want" ] && [ "$got" = "$want" ] && worlds run "$1" "scoreboard players get lab lab" "has ${scores[$1]-no mark} "
}

same() {
  local now
  now="$(uid "$1")"
  echo "pod ${2:-unknown}, now ${now:-none}"
  [ -n "$now" ] && [ "$now" = "$2" ]
}

# renewed SERVER OLD_UID SECONDS waits until another pod serves the world.
renewed() {
  local now='' end=$((SECONDS + $3))
  while ((SECONDS < end)); do
    now="$(uid "$1")"
    [ -n "$now" ] && [ "$now" != "$2" ] && break
    sleep 3
  done
  echo "pod ${2:-unknown}, now ${now:-none}"
  [ -n "$2" ] && [ -n "$now" ] && [ "$now" != "$2" ] && worlds running "$1" $((end - SECONDS))
}

gone() { [ "$(root "$h" "[ -d /proc/${1:-1} ] && echo alive || echo gone")" = gone ]; }

# appears FILE TEXT SECONDS waits for a line of a background command.
appears() {
  local end=$((SECONDS + $3))
  until grep -q "$2" "$1" 2>/dev/null; do
    if ((SECONDS > end)); then
      cat "$1"
      return 1
    fi
    sleep 0.2
  done
}

# watch_job VERB SECONDS [VOLUME] starts to look for a world job, which caught then waits for.
watch_job() {
  helper catch "$@" > "$OUT/catch.txt" 2>&1 &
  catcher=$!
  appears "$OUT/catch.txt" watching 30
}

caught() {
  local rc
  wait "$catcher"
  rc=$?
  cat "$OUT/catch.txt"
  return $rc
}

job_pid() { grep -xE '[0-9]+' "$OUT/catch.txt" | tail -1; }

# fill SERVER BYTES brings the whole volume to this size.
fill() {
  root "$h" "cd $(vol "$1") && rm -f lab-fill.bin && used=\$(du -xsB1 . | cut -f1) && fallocate -l \$(($2 - used)) lab-fill.bin && chown --reference=. lab-fill.bin && du -xsB1 ."
}

failed_scans() {
  local count=0 end=$((SECONDS + $3))
  while ((SECONDS < end)); do
    count="$(kube "get minecraftserver $1 -o json" | jq -r '.metadata.annotations["felis.lolicon.best/disk-usage"] | fromjson | .failedScans // 0')"
    ((${count:-0} >= $2)) && break
    sleep 10
  done
  echo "${count:-0} measurements in a row failed"
  ((${count:-0} >= $2))
}

# quiet_quarter leaves the clean-up job, which runs every 15 minutes, no request that is about to be cancelled.
quiet_quarter() { root "$h" 'while m=$((10#$(date +%M) % 15)); [ $m = 14 ] || [ $m = 0 ]; do sleep 5; done'; }

back() {
  local end=$((SECONDS + 420))
  while ((SECONDS < end)); do
    felis owner && return 0
    sleep 4
  done
  return 1
}

rebooted() {
  local now='' end=$((SECONDS + 300))
  while ((SECONDS < end)); do
    now="$(boot_id)"
    [ -n "$1" ] && [ -n "$now" ] && [ "$now" != "$1" ] && return 0
    sleep 3
  done
  echo "boot ${1:-unknown}, now ${now:-no answer}"
  return 1
}

# all_back EVENT DEADLINE checks every server without starting one.
all_back() {
  local server
  for server in "${servers[@]}"; do
    check "$1: $server runs again by itself and answers within 10 minutes" worlds run "$server" list "players online" $(($2 - SECONDS))
    check "$1: $server has its saved world" kept "$server"
  done
  check "$1: the panel signs in" back
}

mark_all() {
  local server
  for server in "${servers[@]}"; do check "$server: saved mark" mark "$server" "$1"; done
  sleep 60
}

machine "$h" "$1" 11 12288 4 50G
prepare_host "$h"
use_host "$h"
check "install" install_felis "$h" install-1
check "panel answers" panel_up 300
check "first run" first_run install-1
check "community mode with every feature" felis feature mode=community customImages=true allowSubmissions=true
check "the host has the swap that hibernation needs" root "$h" 'swapon --noheadings --show=NAME | grep .'
root "$h" 'cat > /root/worlds.py' < "$HERE/worlds.py"
check "a second admin" felis mkuser mate admin
mate="$(awk '/^user mate/ { print $NF }' "$OUT/last.txt")"
check "the second admin has a linked player" felis api main POST "/api/v1/users/$mate/links" '{"mc_uuid":"7d1b6a52-3c4e-4f7a-9b21-0a1b2c3d4e5f"}'
check "alpha is created" felis mksrv alpha paper 1.21.1 1Gi 4Gi
check "beta is created" felis mksrv beta paper 26.3 1Gi 4Gi
check "gamma is created" felis mksrv gamma paper 26.3 1Gi 2Gi
for server in "${servers[@]}"; do
  check "$server hibernates only after a day" patch "$server" '{"idleStopSeconds":86400,"idleAction":"hibernate"}'
  felis api main POST "$api/$server/wake"
done
for server in "${servers[@]}"; do
  check "$server runs" worlds up "$server" 900
  check "$server has a scoreboard" worlds run "$server" "scoreboard objectives add lab dummy" lab
done
evidence setup

say "files are edited"
check "two people save one file at the same moment: one save wins, the other gets a clear 409" worlds race alpha lab-notes.txt main mate
check "server.properties is saved" worlds properties alpha max-players=7 "motd=lab edit" server-port=12345
before="$(uid alpha)"
check "a restart is accepted" felis api main POST "$api/alpha/restart"
check "the restart brings a new process" renewed alpha "$before" 420
check "an edited max-players applies after the restart" worlds run alpha list "max of 7 "
check "the edits stay in the file and the platform keeps its own port" worlds has-properties alpha max-players=7 "motd=lab edit" server-port=25565
check "alpha stops" worlds down alpha
check "lab: a power failure leaves the settings empty and the ban list cut off" root "$h" "cd $(vol alpha) && : > server.properties && printf '[{\"uuid\":' > banned-players.json"
check "alpha starts with damaged settings" worlds up alpha
check "its settings are those of the last start" worlds has-properties alpha max-players=7 "motd=lab edit" server-port=25565
check "the cut off ban list is kept aside" root "$h" "ls -l $(vol alpha)/banned-players.json.invalid"
evidence files

say "a frozen server is stopped by force"
check "alpha: saved mark" mark alpha 101
frozen="$(helper freeze alpha)"
sleep 5
check "the force stop of a frozen server is accepted" felis api main POST "$api/alpha/kill"
check "the frozen server is stopped within two minutes" felis wait alpha Stopped 120
check "its process is gone" gone "$frozen"
check "it starts again after the force stop" worlds up alpha
check "it has its saved world after the force stop" kept alpha
evidence frozen

say "alpha falls asleep for the next half hour"
check "a player of another sign-in service goes to alpha" worlds entry alpha "http://$NET.1:8099/lab/sessionserver/session/minecraft/hasJoined"
check "the shortest idle time is accepted" patch alpha '{"autostartPolicy":"public","idleStopSeconds":60}'
asleep="$(uid alpha)"
sleeping=$SECONDS

say "gamma's disk usage can no longer be measured"
check "gamma: saved mark" mark gamma 301
check "gamma is filled to 93% of its quota" fill gamma 1997159792
check "the panel shows the usage above 90%" worlds usage gamma 1932735283 300
# A measurement goes no deeper than 2048 folders.
root "$h" "cd $(vol gamma) && python3 -c 'import os; [(os.mkdir(\"lab-deep\"), os.chdir(\"lab-deep\")) for _ in range(2100)]'"
unmeasured="$(uid gamma)"

say "a backup of a running server is interrupted by a force stop"
root "$h" "cd $(vol beta) && mkdir lab-filler && head -c 48000000 /dev/urandom | split -a 4 -b 16000 - lab-filler/f- && head -c 300000000 /dev/urandom > lab-filler/large && chown -R --reference=. lab-filler"
check "beta: saved mark" mark beta 201
check "the test watches for the copy of the world" watch_job stage-world 180
check "a backup of the running server is accepted" felis api main POST "$api/beta/backup"
check "the backup is held while it copies the world" caught
held="$(job_pid)"
check "a force stop during the backup is accepted" felis api main POST "$api/beta/kill"
check "the server is stopped within three minutes" felis wait beta Stopped 180
[ -z "$held" ] || root "$h" "kill -CONT $held" 2>/dev/null
check "the interrupted backup is shown as failed because the server was stopped" worlds job beta backup failed "server stopped"
check "the interrupted backup is not listed as a copy" worlds archive-count beta 0
# The first three minutes after a start never count as idle.
check "alpha hibernates with nobody online" felis wait alpha Hibernated 300
check "beta starts again after the interrupted backup" worlds up beta
check "beta has its saved world after the interrupted backup" kept beta
check "the backup can be repeated" worlds backup beta
first="$(tail -1 "$OUT/last.txt")"
sleep 20
check "automatic saving is on again after a backup" worlds run beta save-on already
check "beta: another saved mark" mark beta 202
check "a second backup succeeds" worlds backup beta
second="$(tail -1 "$OUT/last.txt")"
check "beta stops" worlds down beta
evidence backup

say "a restore is killed halfway"
check "the test watches for the restore" watch_job restore 240 "$(vol beta)"
check "the restore of the first backup starts" worlds restore beta "$first"
check "the restore is held while it writes the world" caught
held="$(job_pid)"
kube "delete pod -l job-name=restore-beta --grace-period=0 --force --wait=false"
[ -z "$held" ] || root "$h" "kill -9 $held" 2>/dev/null
check "the killed restore is shown as failed" worlds job beta restore failed
check "a half-restored server refuses to start and names the unfinished restore" worlds unstartable beta "restore.*(before it finished|did not finish)"
check "beta stops trying" worlds down beta
check "a half-restored world is never recorded as a good backup" worlds no-backup beta "did not finish"
check "a failed restore is not taken for the current copy, and the repeated restore succeeds" worlds restore-latest beta "$second"
check "beta starts after the repeated restore" worlds up beta
check "beta has the world of the restored backup" kept beta
evidence restore

say "deletion, giving up and protection"
quiet_quarter
check "a deletion with the wrong name is refused" worlds refusal main PUT "$api/beta/retirement" '{"confirm":"alpha","delete":true}' 400 confirm_mismatch
check "a deletion is accepted" felis api main PUT "$api/beta/retirement" '{"confirm":"beta","delete":true}'
check "the server is shown as being removed" worlds retiring beta true
check "a server that is being removed does not start" worlds refusal main POST "$api/beta/wake" - 409 server_retiring
check "the deletion is cancelled" felis api main DELETE "$api/beta/retirement"
check "the server is no longer being removed" worlds retiring beta false
check "a cancelled deletion leaves the server stopped" felis wait beta Stopped 240
check "beta is protected" felis api main PUT "$api/beta/protection" '{"protected":true}'
check "a protected server cannot be claimed" worlds refusal mate POST "$api/beta/claim" - 409 server_protected
check "the protection is turned off" felis api main PUT "$api/beta/protection" '{"protected":false}'
check "an unprotected server can be claimed" felis api mate POST "$api/beta/claim"
check "the claimed server belongs to the claimer" worlds owned mate beta true
check "beta is protected again" felis api main PUT "$api/beta/protection" '{"protected":true}'
check "a protected server cannot be given up" worlds refusal main PUT "$api/beta/retirement" '{"confirm":"beta"}' 409 server_protected
check "the owner of a protected server cannot give it up and reads why" worlds refusal mate PUT "$api/beta/retirement" '{"confirm":"beta"}' 409 server_protected
check "the protected server is not being removed" worlds retiring beta false
check "the protection is turned off again" felis api main PUT "$api/beta/protection" '{"protected":false}'
quiet_quarter
check "giving up is accepted" felis api mate PUT "$api/beta/retirement" '{"confirm":"beta"}'
check "the given up server is shown as being removed" worlds retiring beta true
check "giving up is cancelled" felis api mate DELETE "$api/beta/retirement"
check "a server whose removal was cancelled keeps its owner" worlds owned mate beta true
check "the given up server is no longer being removed" worlds retiring beta false
check "beta starts after both cancellations" worlds up beta
check "beta has its saved world after both cancellations" kept beta
evidence removal

say "restart and stop commands"
before="$(uid beta)"
check "a scheduled command restart ends well" worlds schedule beta restart
check "a scheduled command restart restarts the server" renewed beta "$before" 420
check "stop typed in the console is accepted" worlds run beta stop
check "stop typed in the console stops the server" felis wait beta Stopped 240
check "the server stays stopped after a typed stop" worlds stays beta Stopped 60
check "beta starts after a typed stop" worlds up beta
since="$(worlds seq beta)"
worlds end-process beta
check "a game that ends itself cleanly is stopped and shown as such" worlds auto-stopped beta Exited
check "a clean exit is no crash" worlds quiet beta "$since" Crashed
check "the server stays stopped after a clean exit" worlds stays beta Stopped 45
evidence commands

say "gamma's disk reaches its quota"
check "the measurement of gamma keeps failing" failed_scans gamma 4 600
check "failed measurements do not stop a running server" felis wait gamma Running 5
check "failed measurements do not restart a running server" same gamma "$unmeasured"
root "$h" "rm -rf $(vol gamma)/lab-deep"
check "gamma is filled beyond its quota" fill gamma 3300000000
check "a server beyond its quota is stopped for that reason" worlds auto-stopped gamma DiskFull 480
check "the panel shows the real usage" worlds usage gamma 3221225472 60
check "the refused start names the real usage" worlds refusal main POST "$api/gamma/wake" - 409 disk_full 'last measured usage: 3[0-9]{9} of 2147483648 bytes'
root "$h" "rm -f $(vol gamma)/lab-fill.bin"
check "gamma starts once there is room again" worlds up gamma 600
check "gamma has its saved world after the full disk" kept gamma
check "beta starts after a clean exit" worlds up beta
check "beta has its saved world after a clean exit" kept beta
evidence quota

say "a player wakes alpha"
check "alpha still sleeps" felis wait alpha Hibernated 5
note "alpha slept for up to $(((SECONDS - sleeping) / 60)) minutes"
python3 "$HERE/worlds.py" join "$(ip_of "$h")" LabJoiner 900 > "$OUT/join.txt" 2>&1 &
joiner=$!
check "a joining player wakes the hibernated server and gets in" worlds seen alpha LabJoiner 300
check "the wake continues the old process" same alpha "$asleep"
sleep 30
check "the player stays connected" kill -0 "$joiner"
check "automatic saving is on again after the wake" worlds run alpha save-on already
check "alpha has its saved world after the long sleep" kept alpha
cat "$OUT/join.txt"
check "alpha hibernates only after a day again" patch alpha '{"idleStopSeconds":86400}'
kill "$joiner" 2>/dev/null
check "gamma may fall asleep" patch gamma '{"idleStopSeconds":60}'
evidence sleep

say "alpha hangs"
check "alpha: another saved mark" mark alpha 102
since="$(worlds seq alpha)"
before="$(uid alpha)"
frozen="$(helper freeze alpha)"
check "a server without an answer for 90 seconds counts as crashed" worlds event alpha Crashed Unresponsive "$since" 240
check "the hung server is restarted" renewed alpha "$before" 600
check "the hung process is gone" gone "$frozen"
check "alpha has its saved world after the hang" kept alpha
since="$(worlds seq alpha)"
before="$(uid alpha)"
helper slow-save alpha 100 > "$OUT/slow-save.txt" 2>&1 &
check "the test waits for the save of a backup" appears "$OUT/slow-save.txt" listening 30
check "a backup whose save takes 100 seconds succeeds" worlds backup alpha 600
check "the save was held for 100 seconds" appears "$OUT/slow-save.txt" "resumed after" 5
check "a slow save during a backup does not restart the server" same alpha "$before"
check "a slow save during a backup is no crash" worlds quiet alpha "$since" Crashed
evidence hang

say "a sleeping server is stopped by force"
check "gamma hibernates" felis wait gamma Hibernated 420
check "the force stop of a sleeping server is accepted" felis api main POST "$api/gamma/kill"
check "the sleeping server is stopped within two minutes" felis wait gamma Stopped 120
check "gamma stays awake" patch gamma '{"idleStopSeconds":86400}'
check "gamma starts again" worlds up gamma
check "gamma has its saved world after the force stop in its sleep" kept gamma
evidence asleep

say "the host reboots"
mark_all 401
boot="$(boot_id)"
deadline=$((SECONDS + 600))
root "$h" 'systemctl reboot' || true
check "the host is up again" rebooted "$boot"
all_back "after the reboot" "$deadline"
evidence reboot

say "the power fails"
mark_all 501
boot="$(boot_id)"
power_off "$h"
sleep 10
deadline=$((SECONDS + 600))
power_on "$h"
check "the host starts after the power cut" rebooted "$boot"
all_back "after the power cut" "$deadline"
evidence power

say "a protected server is deleted"
check "gamma: another saved mark" mark gamma 601
check "gamma is protected" felis api main PUT "$api/gamma/protection" '{"protected":true}'
check "another administrator cannot delete it" worlds refusal mate PUT "$api/gamma/retirement" '{"confirm":"gamma","delete":true}' 409 server_protected
check "the platform Owner deletes it" felis api main PUT "$api/gamma/retirement" '{"confirm":"gamma","delete":true}'
check "it is archived and removed" worlds removed gamma 2400
archive="$(tail -1 "$OUT/last.txt")"
check "another administrator does not see its archives" worlds unlisted mate gamma
check "another administrator cannot delete its archive" worlds refusal mate DELETE "/api/v1/backups/$archive" - 404 no_backup
check "beta is stopped for the restore" worlds down beta
check "another administrator cannot restore its archive" worlds refusal mate POST "$api/beta/restore-backup" "{\"backup_id\":\"$archive\"}" 403 forbidden
check "the platform Owner restores its archive into beta" worlds restore-archive beta "$archive"
cp "$OUT/marker-gamma.txt" "$OUT/marker-beta.txt"
scores[beta]=601
check "beta starts with the restored world" worlds up beta
check "beta has the world of the deleted server" kept beta
evidence guarded
