# shellcheck shell=bash
# approved IMAGE: world seed, idle timer, backups of scheduled tasks, mail about failed tasks and the download of archives.
image="$1"
h=host1
BOX="$OUT/mail.jsonl"
kept_file=lab-marker.txt

lab() { python3 "$HERE/approved.py" "$@"; }
img() { python3 "$HERE/images.py" "$@"; }

# reap starts the clean-up that runs every 15 minutes and waits for its good end.
reap() {
  local job
  job="lab-reaper-$(date +%s)"
  root "$h" "k3s kubectl -n minecraft create job $job --from=cronjob/felis-reaper && k3s kubectl -n minecraft wait job/$job --for=condition=complete --timeout=420s" && return 0
  root "$h" "k3s kubectl -n minecraft logs job/$job --all-containers --tail=20"
  return 1
}

phase_is() {
  local now
  now="$(felis api main GET "/api/v1/servers/$1/status" | head -1 | jq -r .phase)"
  echo "$1 is $now"
  [ "$now" = "$2" ]
}

# worked_on SERVER SECONDS saves a file or sends a command as the server owner every 45 seconds.
worked_on() {
  local end=$((SECONDS + $2)) n=0
  while ((SECONDS < end)); do
    n=$((n + 1))
    if ((n % 2)); then
      felis put "$1" lab-notes.txt "note $n" || return 1
    else
      felis api olga POST "/api/v1/servers/$1/command" '{"command":"list"}' || return 1
    fi
    sleep 45
  done
}

# only_read SERVER SECONDS opens pages of a server until it stops, and wants that to take at least two minutes and at most SECONDS.
only_read() {
  local start=$SECONDS
  until phase_is "$1" Stopped || phase_is "$1" Hibernated; do
    ((SECONDS < start + $2)) || return 1
    felis api olga GET "/api/v1/servers/$1/usage" > /dev/null
    felis api olga GET "/api/v1/servers/$1/files?path=" > /dev/null
    sleep 5
  done
  echo "stopped after $((SECONDS - start))s"
  ((SECONDS - start >= 120))
}

# fails_frozen SERVER TASK runs the task while the game hangs, until the platform restarts the game.
fails_frozen() { signal_game "$h" "$1" STOP && lab ran olga "$1" "$2" failed 330; }

archived() {
  local end=$((SECONDS + 1200))
  while ((SECONDS < end)); do
    reap || return 1
    lab archive main "$1" && return 0
    sleep 20
  done
  return 1
}

say "a fresh platform on $image"
machine "$h" "$image" 11 8192 4 60G
prepare_host "$h"
use_host "$h"
check "install" install_felis "$h" "install-$h"
check "the panel answers" panel_up 300
check "first run" first_run "install-$h"
check "community mode" felis feature mode=community
check "an administrator" felis mkuser anna admin
check "a player who owns servers" felis mkuser olga user
olga="$(sed -n 's/.* id //p' "$OUT/last.txt")"
check "a player without servers" felis mkuser stan user
check "lab: the mail relay listens" sink_up
check "the relay is saved" img smtp "$NET.1" 2525 felis@lab.test
check "the platform owner proves an address" img verify main owner@lab.test "$BOX"
check "olga proves an address" img verify olga olga@lab.test "$BOX"

say "world seed"
check "alpha is created with a number as its seed" lab server main alpha "$olga" -8675309
check "beta is created with a text as its seed" lab server main beta "$olga" "Cherry Grove 樱"
((FAIL == 0)) || return 0
check "a seed that is too long is refused" felis refusal anna POST /api/v1/servers \
  "{\"name\":\"gamma\",\"subdomain\":\"gamma\",\"memory\":\"1Gi\",\"storage\":\"2Gi\",\"acceptEula\":true,\"seed\":\"$(printf 'x%.0s' {1..65})\",\"software\":{\"type\":\"paper\",\"minecraftVersion\":\"26.3\"}}" 400 seed
check "alpha runs" awake alpha 600
check "alpha has the world of that number" lab grown_from olga alpha -8675309
check "beta runs" awake beta 600
check "beta has the world of that text" lab grown_from olga beta "Cherry Grove 樱"
check "beta stops" stopped beta

say "idle timer"
check "alpha stops after three minutes without use" felis api main PATCH /api/v1/servers/alpha '{"idleStopSeconds":180}'
check "olga works on alpha in the panel for seven minutes" worked_on alpha 420
check "alpha still runs" phase_is alpha Running
check "alpha stops while its pages are only looked at" only_read alpha 330
check "alpha no longer stops by itself" never_idle alpha
check "alpha runs again" awake alpha 420
check "alpha still has the world of that number" lab grown_from olga alpha -8675309

say "backups of scheduled tasks"
check "the platform owner keeps two backups of tasks" lab keep_tasks 2
check "olga saves a task that backs up alpha" lab task olga alpha nightly backup
check "olga backs up alpha by hand" felis api olga POST /api/v1/servers/alpha/backup
check "that backup is stored" backed_up alpha manual
for n in 1 2 3 4; do check "the task runs for the ${n}. time" lab ran olga alpha nightly ok 420; done
check "the clean-up runs" reap
check "two backups of the task are left" lab kept alpha task 2
check "the backup made by hand is left" lab kept alpha manual 1

say "mail about failed tasks"
check "olga saves a task with a command that no server knows" lab task olga alpha greeting lab-no-such-command
since="$(date +%s)"
check "the task fails" lab ran olga alpha greeting failed
check "olga gets a mail about it" img mail "$BOX" olga@lab.test "$since" 'scheduled task "greeting" failed' 90
check "the task fails once more" lab ran olga alpha greeting failed
sleep 45
check "olga still has one mail" img mails "$BOX" olga@lab.test "$since" 'scheduled task "greeting" failed' 1
check "the platform owner got none" img mails "$BOX" owner@lab.test "$since" 'greeting' 0
check "olga turns the problem mails of alpha off" felis api olga PATCH /api/v1/me/servers/alpha '{"notify":{"problems":false}}'
check "olga saves another such task" lab task olga alpha farewell lab-no-such-command
check "the other task fails" lab ran olga alpha farewell failed
sleep 45
check "olga gets no mail about it" img mails "$BOX" olga@lab.test "$since" 'farewell' 0

say "a task while the game hangs"
check "olga turns the problem mails on again" felis api olga PATCH /api/v1/me/servers/alpha '{"notify":{"problems":true}}'
check "olga saves a task that sends a command" lab task olga alpha hourly "say hello"
check "the task succeeds" lab ran olga alpha hourly ok
since="$(date +%s)"
check "the task fails while the game hangs" fails_frozen alpha hourly
check "olga gets a mail about that" img mail "$BOX" olga@lab.test "$since" 'scheduled task "hourly" failed' 90
check "alpha answers again after that" within 420 felis api olga POST /api/v1/servers/alpha/command '{"command":"list"}'
check "alpha is running" felis wait alpha Running 420
check "the task succeeds again" lab ran olga alpha hourly ok

say "a task on a stopped server"
check "alpha stops" stopped alpha
since="$(date +%s)"
check "a command for a stopped server is skipped" lab ran olga alpha greeting skipped
sleep 45
check "a skipped task sends no mail" img mails "$BOX" olga@lab.test "$since" 'greeting' 0

say "download of an archive"
check "olga leaves a file on alpha" felis put alpha "$kept_file" "kept by olga"
check "alpha is deleted" felis api main PUT /api/v1/servers/alpha/retirement '{"confirm":"alpha","delete":true}'
check "alpha is archived" archived alpha
check "the platform owner downloads the archive" lab download main alpha level.dat "$kept_file"
check "the administrator downloads the archive" lab download anna alpha level.dat "$kept_file"
check "its former owner sees the archive" lab archive olga alpha
check "its former owner downloads it" lab download olga alpha level.dat "$kept_file"
check "another player does not see it" lab no_archive stan alpha
check "another player cannot download it" lab barred stan alpha
check "beta still starts" awake beta 420
check "nothing on the platform is failing" settled "$h"
sink_down || true
