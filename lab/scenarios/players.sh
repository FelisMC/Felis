# shellcheck shell=bash
# players IMAGE PART: what the panel does to players, judged by the screens of several real clients that play at the same time.
# PART is lists, power, entry or rights, or: tasks [TYPE VERSION], or: starts TYPE VERSION TIMES, or: kinds TYPE VERSION [TYPE VERSION]...
image="$1" part="$2"
h=host1
loader=fabric
background=()
people=(anna boris cleo)
declare -A called=([anna]=LabAnna [boris]=LabBoris [cleo]=LabCleo) version=([anna]=26.3 [boris]=1.21.11 [cleo]=1.16.5) ids=()
export LAB_HOST="$NET.11" LAB_MINECRAFT="$LAB/minecraft" LAB_HEAP=1400M LP_NUM_THREADS=1

stopping='This server stops in 30 seconds'
restarting='This server restarts in 30 seconds'
moved_later="moved back in once it's up"

client() { python3 "$HERE/software.py" "$@"; }

# must TITLE COMMAND... is a check that tells its caller how it ended.
must() {
  local failed=$FAIL
  check "$@"
  [ "$FAIL" -eq "$failed" ]
}

# about SERVER makes this the server that the functions below speak of.
about() { srv="$1" a="/api/v1/servers/$1"; }
about alpha

# game PLAYER COMMAND... drives the client of that player.
game() { LAB_CLIENT="$LAB/$1" python3 "$HERE/modded.py" "${@:2}"; }

joins() { game "$1" join "$loader" "${version[$1]}" "${2:-$srv}.play.test"; }
arrives() { game "$1" inside "${called[$1]}" "${2:-$srv}" "${3:-120}" "${4:-5}"; }
enters() { joins "$1" "${3:-${2:-$srv}}" && arrives "$1" "${2:-$srv}"; }
stays() { game "$1" inside "${called[$1]}" "${2:-$srv}" 5 "${3:-8}"; }
is_out() { game "$1" turned_away "$2" "${3:-60}"; }
is_refused() { joins "$1" "${3:-$srv}" && is_out "$1" "$2"; }
hears() { game "$1" hears "${@:2}"; }
hears_nothing() { game "$1" hears_nothing "$2"; }
marks() { game "$1" mark; }
main_menu() { game "$1" begin "$loader" "${version[$1]}"; }

# each "PLAYER..." COMMAND [ARG]... runs the command for these players at once and wants it to succeed for all of them.
each() {
  local i rc=0 jobs=() players
  read -ra players <<< "$1"
  for i in "${players[@]}"; do
    "$2" "$i" "${@:3}" > "$OUT/each-$i.txt" 2>&1 &
    jobs+=("$!")
    sleep 1
  done
  for i in "${!jobs[@]}"; do
    wait "${jobs[i]}" || { rc=1; echo "${players[i]}: failed"; }
    tail -n 30 "$OUT/each-${players[i]}.txt"
  done
  return $rc
}

# both COMMAND1 COMMAND2 runs two command lines at once.
both() {
  local first rc=0
  eval "$1" & first=$!
  eval "$2" || rc=1
  wait "$first" || rc=1
  return $rc
}

mark_all() { each "${people[*]}" marks > /dev/null; }

# answer USER URL prints the JSON that the panel gives this user.
answer() { felis api "$1" GET "$2" | head -1; }

# uuid_of USER LIST PLAYER prints the id that the list has for the player.
uuid_of() { answer "$1" "$a/access/$2" | jq -re --arg n "$3" '.players[] | select(.name == $n) | .uuid'; }

# listing USER whitelist|ban add|remove|ban|pardon PLAYER changes a list the way the page does.
listing() {
  local id body="{\"action\":\"$3\",\"player\":\"$4\",\"joined\":true}"
  case "$3" in
    remove|pardon)
      id="$(uuid_of "$1" "$2" "$4")" || { echo "$4 is not on the list"; return 1; }
      body="{\"action\":\"$3\",\"uuid\":\"$id\"}"
      ;;
  esac
  [ "$2" = ban ] || { patiently felis api "$1" POST "$a/access/$2" "$body"; return; }
  felis api "$1" POST "$a/access/$2" "$body"
}

# patiently COMMAND... repeats what is refused while a backup copies the world.
patiently() {
  local out end=$((SECONDS + 120))
  until out="$("$@")"; do
    [[ "$out" == *maintenance_in_progress* ]] && ((SECONDS < end)) || { echo "$out"; return 1; }
    sleep 3
  done
  echo "$out"
}

on_list() { uuid_of olga "$1" "$2"; }
kicks() { felis api "$1" POST "$a/access/kick" "{\"player\":\"$2\"}"; }
kicks_nobody() { kicks "$1" "$2" | head -1 | jq -e '.changed == false'; }
whitelist() { patiently felis api "$1" PUT "$a/access/whitelist" "{\"enabled\":$2}"; }
whitelist_is_off_and_empty() { answer olga "$a/access/whitelist" | jq -e '.enabled == false and (.players | length) == 0'; }
types() { felis api "$1" POST "$a/command" "$(jq -nc --arg c "$2" '{command: $c}')"; }
forbidden() { felis refusal "$1" "$2" "$3" "${4:-}" 403 "${5:-forbidden|not allowed|permission}"; }

# fill_world adds so many files that a backup needs a while to copy them.
fill_world() {
  root "$h" "cd /var/lib/rancher/k3s/storage/*_minecraft_world-$srv-0 && mkdir lab-filler && head -c 240000000 /dev/urandom | split -a 4 -b 4000 - lab-filler/f- && chown -R --reference=. lab-filler && ls lab-filler | wc -l"
}

# copying: a backup copies the world right now, which is the only time when saving it is refused.
copying() { felis refusal olga POST "$a/command" '{"command":"save-all"}' 409 maintenance_in_progress; }

# amid_copy COMMAND... runs the command while a backup copies the world, and wants the copy to outlast it.
amid_copy() {
  local end=$((SECONDS + 150))
  patiently felis api main POST "$a/backup" || return
  until copying > /dev/null; do
    ((SECONDS < end)) || { echo "no backup copied the world"; return 1; }
  done
  "$@" && copying
}

moderates() {
  kicks otto LabAnna && listing otto ban ban LabCleo && on_list ban LabCleo && types otto 'say the world is being copied'
}

# online PLAYER... wants the panel to list exactly these players on the server.
online() {
  local want got
  want="$(printf '%s\n' "$@" | sort | paste -sd' ')"
  got="$(answer olga "$a/access/players" | jq -r '.players[]' | sort | paste -sd' ')"
  echo "online: $got"
  [ "$got" = "$want" ]
}

never_left() {
  local times
  times="$(client latest_log "$srv" | grep -ac "${called[$1]} left the game")"
  echo "$times"
  [ "$times" = 0 ]
}

phase() { answer main "$a/status" | jq -r .phase; }
still_stopped() {
  local end=$((SECONDS + 20))
  while ((SECONDS < end)); do
    [ "$(phase)" = Stopped ] || { phase; return 1; }
    sleep 3
  done
}

all_back() { each "${people[*]}" arrives "$srv" "$1" 10; }

# accounts_of creates the people who use the panel: olga owns the server, otto and mira help, stan has nothing to do with it.
accounts_of() {
  local one
  check "community mode, in which every account may sign in" felis feature mode=community
  for one in olga otto mira stan; do
    must "an account $one" felis mkuser "$one" user || return
    ids[$one]="$(sed -n 's/.* id //p' "$OUT/last.txt")"
  done
}

hand_over() {
  must "$srv belongs to olga" felis api main POST "$a/assignment" "{\"user_id\":\"${ids[olga]}\",\"allow_over_quota\":true}" || return
  check "otto is its operator" felis api main PUT "$a/collaborators/${ids[otto]}" '{"role":"operator"}'
  check "mira is its manager" felis api main PUT "$a/collaborators/${ids[mira]}" '{"role":"manager"}'
}

clients_installed() {
  local who
  mkdir -p "$LAB/none"
  for who in "${people[@]}"; do
    game "$who" install "$loader" "${version[$who]}" "${called[$who]}" "$LAB/none" || return
  done
}

clients_ready() {
  wait "$fetching" || { tail -n 30 "$OUT/clients-install.txt"; return 1; }
  each "${people[*]}" main_menu
}

platform() {
  local host names="play.test"
  for host in console op.console alpha beta nothing "${kinds[@]}"; do names+=" $host.play.test"; done
  sudo tee -a /etc/hosts > /dev/null <<< "$LAB_HOST $names"
  machine "$h" "$image" 11 "${memory:-6144}" 4 60G
  client accounts 8000 > "$OUT/accounts.log" 2>&1 &
  background+=("$!")
  sleep 2
  clients_installed > "$OUT/clients-install.txt" 2>&1 &
  fetching=$!
  prepare_host "$h"
  use_host "$h"
  must "install" install_felis "$h" install-1 || return
  check "panel answers" panel_up 300
  must "first run" first_run install-1 || return
  check "set the domain" on "$h" 'sudo felis domain set -yes play.test || [ $? = 137 ]'  # the command says that the restart can end it
  export FELIS_BASE=https://op.console.play.test:30443 FELIS_USER_BASE=https://console.play.test:30443
  check "panel at the new address" panel_up 420
  must "sign in at the new address" felis owner || return
  must "players of the lab's account server may enter by server name" client policy || return
  accounts_of || return
  must "three clients reach their main menu" clients_ready
}

# world TYPE VERSION [MEMORY] creates the server, gives it to olga and starts it.
world() {
  must "create $srv with $1 $2" client make "$srv" "$1" "$2" "memory=${3:-1536Mi}" || return
  hand_over || return
  must "$srv starts" client up "$srv" 900
}

part_lists() {
  local barred
  world paper 1.21.11 || return

  say "three players on one server"
  must "the three enter" each "anna boris cleo" enters || return
  check "olga sees the three online" online LabAnna LabBoris LabCleo
  mark_all
  check "otto speaks through the console" types otto 'say good evening'
  check "the three hear it" each "anna boris cleo" hears 'good evening'
  check "boris can talk" game boris say LabBoris alpha "hello everyone"
  check "the others hear him" each "anna cleo" hears 'LabBoris.*hello everyone'

  say "who may do it"
  check "stan cannot see who plays" forbidden stan GET "$a/access/players"
  check "stan cannot kick" forbidden stan POST "$a/access/kick" '{"player":"LabCleo"}'
  check "stan cannot ban" forbidden stan POST "$a/access/ban" '{"action":"ban","player":"LabCleo","joined":true}'
  check "stan cannot switch the whitelist" forbidden stan PUT "$a/access/whitelist" '{"enabled":true}'
  check "stan cannot use the console" forbidden stan POST "$a/command" '{"command":"kick LabCleo"}'
  check "nobody noticed" each "anna boris cleo" stays

  say "kick"
  check "otto kicks cleo" kicks otto LabCleo
  check "cleo's game says who ended it and why" is_out cleo 'alpha.*disconnected.you.*[Kk]icked'
  check "anna and boris play on" each "anna boris" stays
  check "olga sees two online" online LabAnna LabBoris
  check "cleo may come back" enters cleo
  check "olga and mira each kick one player at the same moment" both "kicks olga LabAnna" "kicks mira LabCleo"
  check "both are out" each "anna cleo" is_out '[Kk]icked'
  check "boris plays on" stays boris
  check "both come back" each "anna cleo" enters
  check "kicking somebody who is not here changes nothing" kicks_nobody otto LabNobody

  say "ban"
  check "otto bans cleo" listing otto ban ban LabCleo
  check "cleo's game says so" is_out cleo 'alpha.*disconnected.you.*banned'
  check "banned cleo is refused" is_refused cleo banned
  check "anna and boris play on" each "anna boris" stays
  check "olga pardons cleo" listing olga ban pardon LabCleo
  check "cleo may come back" enters cleo
  check "mira bans cleo in the console, with a reason" types mira 'ban LabCleo broke the bridge'
  check "cleo is out" is_out cleo 'alpha.*disconnected.you.*banned'
  check "at the next try cleo's game shows the reason" is_refused cleo 'broke.the.bridge'
  check "the page lists this ban" on_list ban LabCleo
  check "otto pardons cleo on the page" listing otto ban pardon LabCleo
  check "cleo may come back" enters cleo
  game cleo leave
  sleep 5
  check "olga bans cleo, who is not online" listing olga ban ban LabCleo
  must "cleo's client starts again" main_menu cleo || return
  check "cleo is refused" is_refused cleo banned
  check "olga pardons cleo" listing olga ban pardon LabCleo
  check "cleo may come back" enters cleo

  say "while a backup copies the world"
  check "the world gets many files" fill_world
  mark_all
  check "otto kicks anna, bans cleo and speaks through the console" amid_copy moderates
  check "anna is out" is_out anna '[Kk]icked'
  check "cleo is out" is_out cleo 'alpha.*disconnected.you.*banned'
  check "boris hears otto" hears boris 'the world is being copied'
  check "boris plays on" stays boris
  check "cleo is refused" is_refused cleo banned
  check "otto pardons cleo" listing otto ban pardon LabCleo
  check "both come back" each "anna cleo" enters
  root "$h" "rm -r /var/lib/rancher/k3s/storage/*_minecraft_world-$srv-0/lab-filler"

  say "whitelist"
  check "otto lists boris while the whitelist is off" listing otto whitelist add LabBoris
  check "that turns nobody away" each "anna boris cleo" stays
  check "otto turns the whitelist on" whitelist otto true
  check "nobody is thrown out by that" each "anna boris cleo" stays alpha 12
  check "cleo, who is not listed, cannot come back" is_refused cleo 'white-?listed'
  check "otto lists cleo" listing otto whitelist add LabCleo
  check "cleo comes in at once" enters cleo
  check "olga takes cleo off the list" listing olga whitelist remove LabCleo
  check "cleo, still online, plays on" stays cleo alpha 12
  check "otto kicks cleo" kicks otto LabCleo
  check "cleo is out" is_out cleo '[Kk]icked'
  check "and stays out" is_refused cleo 'white-?listed'
  check "boris, who is listed, plays on" stays boris

  say "OP"
  check "otto, an operator, may not make anyone OP" forbidden otto POST "$a/command" '{"command":"op LabAnna"}' permission_command_needs_manager
  mark_all
  game anna command "time set 1000"
  sleep 5
  check "anna cannot use an OP command yet" hears_nothing anna '[Ss]et the time'
  check "mira, a manager, may" types mira 'op LabAnna'
  sleep 2
  game anna command "time set 1000"
  check "now anna can" hears anna '[Ss]et the time'
  check "anna, OP and not listed, may leave and come back" enters anna
  check "olga takes OP from anna" types olga 'deop LabAnna'
  check "now the whitelist holds for anna too" is_refused anna 'white-?listed'
  check "olga turns the whitelist off" whitelist olga false
  check "anna and cleo come in" each "anna cleo" enters

  say "the blacklist of the platform"
  check "olga cannot bar anyone from the platform" forbidden olga POST /api/v1/settings/player-blacklist '{"source":"lab","player":"LabCleo","reason":"lab"}'
  check "the Owner bars cleo" felis api main POST /api/v1/settings/player-blacklist '{"source":"lab","player":"LabCleo","reason":"lab"}'
  check "cleo, still online, plays on" stays cleo
  check "cleo cannot come back" is_refused cleo 'did.not.accept.your|barred'
  barred="$(answer main /api/v1/settings/player-blacklist | jq -r '.entries[] | select(.username == "LabCleo") | .mc_uuid')"
  check "the Owner lifts it" felis api main DELETE "/api/v1/settings/player-blacklist/$barred"
  check "cleo may come back" enters cleo

  say "rights that end while somebody uses them"
  check "otto is no longer a collaborator" felis api main DELETE "$a/collaborators/${ids[otto]}"
  check "otto cannot kick any more" forbidden otto POST "$a/access/kick" '{"player":"LabCleo"}'
  check "mira becomes an operator" felis api main PUT "$a/collaborators/${ids[mira]}" '{"role":"operator"}'
  check "mira cannot make anyone OP any more" forbidden mira POST "$a/command" '{"command":"op LabCleo"}' permission_command_needs_manager
  check "mira can still kick" kicks mira LabCleo
  check "cleo is out" is_out cleo '[Kk]icked'
  check "anna and boris play on" each "anna boris" stays
  check "in all this time boris never left the server" never_left boris
}

part_power() {
  local copy
  world paper 1.21.11 || return
  must "the three enter" each "anna boris cleo" enters || return

  say "a stop that is called off"
  mark_all
  check "stan cannot stop alpha" forbidden stan POST "$a/stop"
  check "olga stops alpha" felis api olga POST "$a/stop"
  check "the three are warned" each "anna boris cleo" hears "$stopping"
  check "stan cannot call it off" forbidden stan DELETE "$a/stop"
  check "otto calls it off" felis api otto DELETE "$a/stop"
  check "the three are told" each "anna boris cleo" hears 'stop was called off'
  check "they play on well past the 30 seconds" each "anna boris cleo" stays alpha 40

  say "a restart with notice"
  mark_all
  check "otto restarts with notice" felis api otto POST "$a/restart" '{"notice":true}'
  check "the three are warned" each "anna boris cleo" hears "$restarting"
  check "olga calls it off" felis api olga DELETE "$a/restart"
  check "the three are told" each "anna boris cleo" hears 'restart was called off'
  check "they play on well past the 30 seconds" each "anna boris cleo" stays alpha 40
  mark_all
  check "olga restarts with notice" felis api olga POST "$a/restart" '{"notice":true}'
  check "the three are warned" each "anna boris cleo" hears "$restarting"
  check "they are told that they will be moved back" each "anna boris cleo" hears "$moved_later" 90
  check "all of them are back by themselves" all_back 300

  say "a restart at once"
  mark_all
  check "mira restarts" felis api mira POST "$a/restart"
  check "the three are told that they will be moved back" each "anna boris cleo" hears "$moved_later" 60
  check "without a warning before" each "anna boris cleo" hears_nothing "$restarting"
  check "all of them are back by themselves" all_back 300
  mark_all
  check "otto types restart in the console" types otto restart
  check "the three are told that they will be moved back" each "anna boris cleo" hears "$moved_later" 60
  check "all of them are back by themselves" all_back 300

  say "a backup while they play"
  check "otto takes a backup" felis api otto POST "$a/backup"
  check "nobody is thrown out" each "anna boris cleo" stays alpha 20
  check "the backup is stored" backed_up alpha manual
  copy="$(backups_of alpha | jq -r '[.[] | select(.status == "present")][0].id')"
  check "a restore is refused while alpha runs" felis refusal olga POST "$a/restore-backup" "{\"backup_id\":\"$copy\"}" 409 'stop'
  check "and nobody is thrown out" each "anna boris cleo" stays

  say "a new owner while they play"
  check "the Owner gives alpha to stan" felis api main POST "$a/assignment" "{\"user_id\":\"${ids[stan]}\",\"allow_over_quota\":true}"
  check "nobody is thrown out" each "anna boris cleo" stays
  check "olga cannot kick any more" forbidden olga POST "$a/access/kick" '{"player":"LabCleo"}'
  check "stan can kick" kicks stan LabCleo
  check "cleo is out" is_out cleo '[Kk]icked'
  check "cleo may come back" enters cleo
  hand_over

  say "a stop"
  mark_all
  check "otto types stop in the console" types otto stop
  check "the three are warned" each "anna boris cleo" hears "$stopping"
  check "the three learn that alpha has stopped" each "anna boris cleo" is_out 'alpha.*(has.stopped|disconnected.you)' 120
  check "alpha is stopped" felis wait alpha Stopped 120

  say "changes while it is stopped"
  check "olga lists boris" listing olga whitelist add LabBoris
  check "olga turns the whitelist on" whitelist olga true
  check "olga bans cleo" listing olga ban ban LabCleo
  check "the backup is restored" client restore alpha "$copy"
  check "with it the lists of its time: the whitelist is off and empty" whitelist_is_off_and_empty
  check "olga lists boris" listing olga whitelist add LabBoris
  check "olga turns the whitelist on" whitelist olga true
  check "olga bans cleo" listing olga ban ban LabCleo

  say "everyone comes at once while it starts"
  check "olga starts alpha" felis api olga POST "$a/wake"
  each "anna boris cleo" joins > /dev/null
  check "boris, who is listed, gets in once it runs" arrives boris alpha 300
  check "anna, who is not listed, is told why" is_out anna 'white-?listed' 120
  check "banned cleo is told why" is_out cleo banned 120
  check "olga turns the whitelist off" whitelist olga false
  check "olga pardons cleo" listing olga ban pardon LabCleo
  check "both come in" each "anna cleo" enters

  say "stopped at once by the Owner"
  check "olga may not use the emergency stop" forbidden olga POST "$a/emergency-stop" '{"confirm":"alpha"}'
  check "the Owner uses it" felis api main POST "$a/emergency-stop" '{"confirm":"alpha"}'
  check "the three learn that alpha has stopped" each "anna boris cleo" is_out 'alpha.*(has.stopped|disconnected.you)|offline|closed' 120
  check "alpha is stopped" felis wait alpha Stopped 180
}

policy() { game anna entry false "$@"; }

# wake_right PLAYER true|false gives or takes the right to start the server, as olga.
wake_right() {
  local id
  id="$(answer olga "$a/allowlist" | tee /dev/stderr | jq -re --arg n "$1" '.entries[] | select(.player_name == $n) | .mc_uuid')" || return
  felis api olga PUT "$a/allowlist/$id" "{\"can_wake\":$2}"
}

# linked USER PLAYER takes the code that the player's game shows into the account of the user.
linked() {
  local code
  code="$(game "$2" code)" || { echo "$code"; return 1; }
  felis api "$1" POST /api/v1/account/link/verify "{\"code\":\"$code\"}"
}

part_entry() {
  world paper 1.21.11 || return
  must "create beta" client make beta vanilla 1.21.11 memory=1Gi || return
  must "beta starts" client up beta 900 || return

  say "by the name of the server"
  must "anna enters alpha and boris enters beta" both "enters anna alpha" "sleep 1; enters boris beta" || return
  check "an address without a server turns cleo away and says why" is_refused cleo 'leads.to.no.server' nothing
  check "a default server for such addresses" policy defaultServer=beta
  check "now cleo lands on beta" enters cleo beta nothing
  check "everything leads to beta" policy mode=direct defaultServer=beta
  check "anna and boris stay where they are" both "stays anna alpha" "stays boris beta"
  check "cleo asks for alpha and lands on beta" enters cleo beta alpha
  check "by the name again" policy mode=domain defaultServer=

  say "from one server to another"
  mark_all
  game cleo command "felis server"
  check "cleo sees both servers" hears cleo alpha
  game cleo command "felis go alpha"
  check "cleo goes to alpha" arrives cleo alpha 60
  mark_all
  game cleo command "invite LabBoris"
  check "boris hears of the invitation" hears boris 'LabCleo.*alpha|alpha.*LabCleo'
  game boris command "invite accept"
  check "boris accepts and lands on alpha" arrives boris alpha 60
  check "olga sees the three on alpha" online LabAnna LabBoris LabCleo

  say "a server that does not run"
  check "alpha for everyone" felis api olga PATCH /api/v1/me/servers/alpha '{"autostartPolicy":"public"}'
  check "alpha stops" client down alpha 240
  check "no start by players" policy offlineAction=disconnect
  check "anna is told that alpha is offline" is_refused anna 'offline'
  check "alpha is still stopped" still_stopped
  check "beta instead" policy offlineAction=fallback fallbackServer=beta
  check "boris asks for alpha and lands on beta" enters boris beta alpha
  check "started by players" policy offlineAction=wake fallbackServer=
  joins anna
  check "anna starts alpha, waits and gets in" arrives anna alpha 300

  say "the wake list"
  check "olga chooses the wake list" felis api olga PATCH /api/v1/me/servers/alpha '{"autostartPolicy":"allowlist"}'
  check "boris and cleo enter while alpha runs" each "boris cleo" enters
  sleep 10
  check "olga takes the right to wake from cleo" wake_right LabCleo false
  check "cleo plays on" stays cleo
  check "alpha stops" client down alpha 240
  check "cleo cannot start it and is told why" is_refused cleo 'wake.list'
  check "alpha is still stopped" still_stopped
  joins boris
  check "boris can" arrives boris alpha 300
  check "cleo may enter while it runs" enters cleo
  check "olga gives the right back" wake_right LabCleo true
  check "alpha stops" client down alpha 240
  joins cleo
  check "now cleo can start it" arrives cleo alpha 300

  say "only the owner"
  check "olga keeps the start to herself" felis api olga PATCH /api/v1/me/servers/alpha '{"autostartPolicy":"ownerOnly"}'
  check "boris enters beta" enters boris beta
  mark_all
  game boris command link
  check "olga links boris to her account with the code from the game" linked olga boris
  check "alpha stops" client down alpha 240
  check "cleo cannot start it and is told why" is_refused cleo 'only.its.owner'
  check "alpha is still stopped" still_stopped
  joins boris
  check "boris, the owner's player, can" arrives boris alpha 300
  check "cleo may enter while it runs" enters cleo

  say "players must link their account"
  check "the account link is wanted" game anna entry true
  check "those who are in the game stay" each "boris cleo" stays
  mark_all
  joins cleo
  sleep 20
  check "olga does not see cleo on alpha" online LabBoris
  check "stan links cleo with the code from the login space" linked stan cleo
  check "cleo is let in by itself" arrives cleo alpha 120
  check "boris, linked before, comes back without a code" enters boris
  check "the Owner disables stan" felis api main POST "/api/v1/users/${ids[stan]}/disable" '{"disabled":true}'
  check "cleo plays on" stays cleo
  joins cleo
  sleep 20
  note "after stan was disabled, cleo sees: $(game cleo looks | tr '\n' ' ' | cut -c1-400)"
  check "the Owner enables stan" felis api main POST "/api/v1/users/${ids[stan]}/disable" '{"disabled":false}'
  check "no link needed" policy
  check "cleo enters" enters cleo

  say "the lobby"
  check "the Owner turns the lobby on" policy useLobby=true acceptLobbyEula=true mode=lobby
  must "the lobby runs" felis wait lobby Running 600 || return
  check "boris, who came in before, plays on" stays boris
  check "boris comes in again at alpha's own address and lands in the lobby" enters boris lobby alpha
  game boris command "felis go alpha"
  check "boris goes to alpha" arrives boris alpha 60
  check "anna and cleo land in the lobby" both "enters anna lobby nothing" "sleep 1; enters cleo lobby nothing"
  game cleo command menu
  check "cleo's menu lists alpha" is_out cleo alpha 20
  game cleo command "felis go alpha"
  check "cleo goes to alpha" arrives cleo alpha 60
  mark_all
  check "olga kicks cleo" kicks olga LabCleo
  check "cleo is back in the lobby" arrives cleo lobby 60
  check "and is told why" hears cleo 'back in the lobby.*[Kk]icked'
  game cleo command "felis go alpha"
  check "cleo may go back" arrives cleo alpha 60
  mark_all
  check "olga bans cleo" listing olga ban ban LabCleo
  check "cleo is back in the lobby" arrives cleo lobby 60
  check "and is told why" hears cleo 'back in the lobby.*banned'
  mark_all
  game cleo command "felis go alpha"
  check "banned cleo is refused and told why" hears cleo banned
  check "and stays in the lobby" stays cleo lobby
  check "olga pardons cleo" listing olga ban pardon LabCleo
  game cleo command "felis go alpha"
  check "cleo gets in" arrives cleo alpha 60
  mark_all
  check "olga restarts alpha" felis api olga POST "$a/restart"
  check "boris and cleo are told that they will be moved back" each "boris cleo" hears "$moved_later" 60
  check "both are back by themselves" each "boris cleo" arrives alpha 300 10
  mark_all
  check "alpha stops" client down alpha 240
  check "boris and cleo are back in the lobby" each "boris cleo" arrives lobby 60
  check "and are told why" each "boris cleo" hears 'alpha.*has stopped.*back in the lobby'
  client latest_log lobby > "$OUT/lobby.txt" 2>&1
  mark_all
  check "the Owner turns the lobby off" policy useLobby=false mode=domain
  check "the three in the lobby are warned" each "anna boris cleo" hears '30 seconds' 40
  check "then they are out" each "anna boris cleo" is_out '[Dd]isconnect|[Ll]obby.*stopped|closed' 90
}

# grants USER permission NODE set|unset PLAYER [true|false], or: grants USER group NAME add|remove PLAYER, the way the page does it.
grants() {
  local target=node
  [ "$2" = permission ] || target=group
  felis api "$1" POST "$a/access/$2" "{\"action\":\"$4\",\"player\":\"$5\",\"$target\":\"$3\"${6:+,\"value\":$6}}" | tee /dev/stderr | head -1 | jq -e '.result == "changed"'
}

# told PLAYER COMMAND ANSWER: the player types the command and the game answers so.
told() {
  marks "$1"
  game "$1" command "$2" > /dev/null
  hears "$1" "$3"
}

unlinks() { felis api "$1" DELETE "$2/links/$3"; }

part_rights() {
  local denied='[Uu]nknown or incomplete|[Uu]nknown command|permission' link
  must "create alpha with paper 1.21.11" client make alpha paper 1.21.11 memory=1536Mi || return
  hand_over || return
  check "make the folder plugins" client folder alpha plugins
  must "download LuckPerms" curl -fsSL -m 300 --retry 3 -A lab-check/1 -o "$LAB/luckperms.jar" https://cdn.modrinth.com/data/Vebnzrzj/versions/kDV5uNjT/LuckPerms-Bukkit-5.5.95.jar || return
  check "upload LuckPerms" client upload alpha plugins/LuckPerms.jar "$LAB/luckperms.jar"
  must "alpha starts" client up alpha 900 || return
  must "create beta" client make beta vanilla 1.21.11 memory=1Gi || return
  must "beta starts" client up beta 900 || return
  must "the three enter" each "anna boris cleo" enters || return

  say "rights of single players"
  check "boris cannot change his game mode" told boris "gamemode creative" "$denied"
  check "otto, an operator, may not give rights" forbidden otto POST "$a/access/permission" '{"action":"set","player":"LabBoris","node":"minecraft.command.gamemode","value":true}'
  check "olga lets boris change it" grants olga permission minecraft.command.gamemode set LabBoris true
  check "now boris can" told boris "gamemode creative" 'Creative Mode'
  check "anna still cannot" told anna "gamemode creative" "$denied"
  check "olga and mira give anna and cleo the right at the same moment" both \
    "grants olga permission minecraft.command.gamemode set LabAnna true" "grants mira permission minecraft.command.gamemode set LabCleo true"
  check "anna can" told anna "gamemode creative" 'Creative Mode'
  check "cleo can" told cleo "gamemode creative" 'Creative Mode'
  check "olga denies it to anna" grants olga permission minecraft.command.gamemode set LabAnna false
  check "anna cannot any more" told anna "gamemode survival" "$denied"
  check "olga takes it from cleo" grants olga permission minecraft.command.gamemode unset LabCleo
  check "cleo cannot any more" told cleo "gamemode survival" "$denied"

  say "rights of a group"
  check "olga makes a group" types olga 'lp creategroup builders'
  check "the group may ask for the time" types olga 'lp group builders permission set minecraft.command.time true'
  check "cleo cannot ask yet" told cleo "time query daytime" "$denied"
  check "olga puts cleo into the group" grants olga group builders add LabCleo
  check "cleo can ask" told cleo "time query daytime" '[Tt]ime is'
  check "boris, who is not in the group, cannot" told boris "time query daytime" "$denied"
  mark_all
  check "olga restarts alpha" felis api olga POST "$a/restart"
  check "all of them are back by themselves" all_back 400
  check "cleo is still in the group" told cleo "time query daytime" '[Tt]ime is'
  check "boris still has his right" told boris "gamemode survival" 'Survival Mode'
  check "mira takes cleo out of the group" grants mira group builders remove LabCleo
  check "cleo cannot ask any more" told cleo "time query daytime" "$denied"

  say "the game breaks off"
  mark_all
  check "alpha's process dies" signal_game "$h" alpha KILL
  check "the three are told that they will be moved back" each "anna boris cleo" hears "$moved_later" 60
  check "all of them are back by themselves" all_back 400
  check "beta takes over from a server that breaks off" policy offlineAction=fallback fallbackServer=beta
  check "the three enter again" each "anna boris cleo" enters
  mark_all
  check "alpha's process dies" signal_game "$h" alpha KILL
  check "the three are on beta" each "anna boris cleo" arrives beta 60
  check "and are told why" each "anna boris cleo" hears 'alpha.*fallback server'
  check "alpha runs again" client running alpha 400
  check "nobody waits" policy offlineAction=disconnect fallbackServer=
  check "the three enter alpha again" each "anna boris cleo" enters
  check "alpha's process dies" signal_game "$h" alpha KILL
  check "the three are out and see why" each "anna boris cleo" is_out 'alpha.*disconnected.you' 60
  check "alpha runs again" client running alpha 400
  check "players wait again" policy offlineAction=wake

  say "an account link that is taken back"
  check "the account link is wanted" game anna entry true
  mark_all
  joins cleo
  check "stan links cleo" linked stan cleo
  check "cleo is let in" arrives cleo alpha 120
  link="$(answer stan /api/v1/account/links | jq -re '.links[0].mc_uuid')"
  check "stan takes the link back" unlinks stan /api/v1/account "$link"
  check "cleo plays on" stays cleo
  mark_all
  joins cleo
  check "at the next entry cleo needs a code again, and stan links cleo once more" linked stan cleo
  check "cleo is let in" arrives cleo alpha 120
  check "olga may not take the link from stan" felis refusal olga DELETE "/api/v1/users/${ids[stan]}/links/$link" "" 403 'forbidden|not allowed|permission'
  check "the Owner takes it" unlinks main "/api/v1/users/${ids[stan]}" "$link"
  check "cleo plays on" stays cleo
  mark_all
  joins cleo
  check "cleo needs a code again" game cleo code
  check "no link needed" policy
}

# plans USER TASK STEPS [WARN] [SECONDS] saves a task that is due once in so many seconds, or in twelve hours so that it runs only by hand.
plans() {
  local due=null
  [ -z "${5:-}" ] || due="\"$(date -u -d "+$5 seconds" +%FT%TZ)\""
  jq -nc --arg label "$2" --argjson steps "$3" --argjson warn "${4:-0}" --argjson due "$due" --argjson minute $((($(date -u +%s) / 60 + 720) % 1440)) \
    '{label: $label, steps: $steps, warn_minutes: $warn, weekdays: 127, timezone: "UTC", enabled: true}
      + if $due then {run_once_at: $due} else {minute_of_day: $minute} end' > "$OUT/plan-$2.json"
  felis api "$1" POST "$a/schedules" "$(cat "$OUT/plan-$2.json")" | tee /dev/stderr | head -1 > "$OUT/task-$2.json"
  jq -e .id "$OUT/task-$2.json"
}
task_url() { echo "$a/schedules/$(jq .id "$OUT/task-$1.json")"; }
runs_now() { felis api "$1" POST "$(task_url "$2")/run"; }
switches_off() { felis api "$1" PUT "$(task_url "$2")" "$(jq -c '.enabled = false' "$OUT/plan-$2.json")"; }
deletes() { felis api "$1" DELETE "$(task_url "$2")"; }

# ended TASK RESULT [SECONDS] waits until the task's last run ended this way.
ended() {
  local now end=$((SECONDS + ${3:-300}))
  while ((SECONDS < end)); do
    now="$(answer olga "$a/schedules" | jq -c --arg l "$1" '.schedules[] | select(.label == $l) | {run_state, last_result, last_detail, enabled}')"
    [ "$(jq -r '.run_state + .last_result' <<< "$now")" != "$2" ] || { echo "$now"; return 0; }
    sleep 3
  done
  echo "$now"
  return 1
}

part_tasks() {
  local restart='[{"type":"restart"}]' stop='[{"type":"stop"}]'
  world "${1:-paper}" "${2:-1.21.11}" || return
  must "the three enter" each "anna boris cleo" enters || return
  check "otto, an operator, may not plan tasks" forbidden otto POST "$a/schedules" "{\"steps\":$stop,\"minute_of_day\":0,\"weekdays\":127,\"timezone\":\"UTC\"}"

  say "a restart at its time"
  mark_all
  check "mira plans an announcement and a restart" plans mira break '[{"type":"command","command":"say time for a break"},{"type":"delay","seconds":5},{"type":"restart"}]' 1 130
  check "the three are told a minute before" each "anna boris cleo" hears '服务器将在 1 分钟后重启 / Server restarts in 1 min' 100
  check "they hear the announcement" each "anna boris cleo" hears 'time for a break' 90
  check "they are warned once more" each "anna boris cleo" hears "服务器将在 30 秒后重启.*$restarting" 60
  check "no notice names the console" each "anna boris cleo" hears_nothing '\[Rcon\] \[Felis\]'
  check "they are told that they will be moved back" each "anna boris cleo" hears "$moved_later" 90
  check "all of them are back by themselves" all_back 300
  check "the task is done" ended break ok

  say "a task that is switched off or deleted after its warning"
  mark_all
  check "mira plans a stop" plans mira curfew "$stop" 1 130
  check "the three are told a minute before" each "anna boris cleo" hears 'stops in 1 min' 100
  check "mira switches it off" switches_off mira curfew
  check "the three are told" each "anna boris cleo" hears 'stop was called off' 20
  check "they play on past its time" each "anna boris cleo" stays alpha 90
  mark_all
  check "mira plans a restart" plans mira noon "$restart" 1 130
  check "the three are told a minute before" each "anna boris cleo" hears 'restarts in 1 min' 100
  check "mira deletes it" deletes mira noon
  check "the three are told" each "anna boris cleo" hears 'restart was called off' 20
  check "they play on past its time" each "anna boris cleo" stays alpha 90

  say "a task that is called off in its last 30 seconds"
  mark_all
  check "mira plans a restart for later" plans mira nightly "$restart"
  check "mira runs it now" runs_now mira nightly
  check "the three are warned" each "anna boris cleo" hears "$restarting"
  check "mira switches it off" switches_off mira nightly
  check "the three are told" each "anna boris cleo" hears 'restart was called off' 20
  check "they play on well past the 30 seconds" each "anna boris cleo" stays alpha 40
  check "the run counts as skipped" ended nightly skipped
  mark_all
  check "mira plans a stop for later" plans mira evening "$stop"
  check "mira runs it now" runs_now mira evening
  check "the three are warned" each "anna boris cleo" hears "$stopping"
  check "otto calls the stop off" felis api otto DELETE "$a/stop"
  check "the three are told" each "anna boris cleo" hears 'stop was called off'
  check "they play on well past the 30 seconds" each "anna boris cleo" stays alpha 40

  say "a backup by a task while they play"
  mark_all
  check "mira plans a backup" plans mira copy '[{"type":"backup"}]' 1 130
  check "the three are told a minute before" each "anna boris cleo" hears 'backup runs in 1 min' 100
  check "nobody is thrown out by it" each "anna boris cleo" stays alpha 90
  check "the task is done" ended copy ok 420

  say "a stop and a start by tasks"
  mark_all
  check "mira runs the stop" runs_now mira evening
  check "the three are warned" each "anna boris cleo" hears "$stopping"
  check "the three learn that alpha has stopped" each "anna boris cleo" is_out 'alpha.*(has.stopped|disconnected.you)' 120
  check "alpha is stopped" felis wait alpha Stopped 120
  check "mira plans a start" plans mira morning '[{"type":"start"}]'
  check "mira runs it now" runs_now mira morning
  check "alpha runs" client running alpha 400
  check "the task is done" ended morning ok
  check "the three enter" each "anna boris cleo" enters

  say "a backup for which a task stops the server"
  mark_all
  check "mira plans a stop, a backup and a start" plans mira weekly '[{"type":"stop"},{"type":"backup"},{"type":"start"}]'
  check "mira runs it now" runs_now mira weekly
  check "the three are warned" each "anna boris cleo" hears "$stopping" 60
  check "the three are out and see why" each "anna boris cleo" is_out 'alpha.*(has.stopped|disconnected.you)' 120
  check "the task is done" ended weekly ok 600
  check "the three enter" each "anna boris cleo" enters

  say "a force stop by a task"
  mark_all
  check "mira plans a force stop" plans mira axe '[{"type":"kill"}]'
  check "mira runs it now" runs_now mira axe
  check "the three are out at once and see why" each "anna boris cleo" is_out 'alpha.*(has.stopped|disconnected.you)' 60
  check "alpha is stopped" felis wait alpha Stopped 120
}

# kind TYPE VERSION runs the panel's player operations once on this software with three players.
kind() {
  local title="$1 $2"
  about "${1}${2//./}"
  say "$title"
  world "$1" "$2" 2Gi || return
  must "$title: the three enter" each "anna boris cleo" enters || return
  check "$title: olga sees the three online" online LabAnna LabBoris LabCleo
  mark_all
  check "$title: otto speaks through the console" types otto 'say good evening'
  check "$title: the three hear it" each "anna boris cleo" hears 'good evening'
  check "$title: otto kicks cleo" kicks otto LabCleo
  check "$title: cleo is out and sees why" is_out cleo "$srv.*disconnected.you.*[Kk]icked"
  check "$title: cleo may come back" enters cleo
  check "$title: otto bans cleo" listing otto ban ban LabCleo
  check "$title: cleo is out and sees why" is_out cleo banned
  check "$title: banned cleo is refused" is_refused cleo banned
  check "$title: olga pardons cleo" listing olga ban pardon LabCleo
  check "$title: cleo may come back" enters cleo
  check "$title: olga lists boris" listing olga whitelist add LabBoris
  check "$title: olga turns the whitelist on" whitelist olga true
  check "$title: nobody is thrown out by that" each "anna boris cleo" stays
  check "$title: cleo, who is not listed, cannot come back" is_refused cleo 'white-?listed'
  check "$title: olga lists cleo" listing olga whitelist add LabCleo
  check "$title: cleo comes in" enters cleo
  check "$title: olga takes cleo off the list" listing olga whitelist remove LabCleo
  check "$title: cleo cannot come back" is_refused cleo 'white-?listed'
  check "$title: olga turns the whitelist off" whitelist olga false
  check "$title: cleo comes in" enters cleo
  mark_all
  check "$title: olga restarts with notice" felis api olga POST "$a/restart" '{"notice":true}'
  check "$title: the three are warned" each "anna boris cleo" hears "$restarting"
  check "$title: they are told that they will be moved back" each "anna boris cleo" hears "$moved_later" 90
  check "$title: all of them are back by themselves" all_back 400
  mark_all
  check "$title: otto stops it" felis api otto POST "$a/stop"
  check "$title: the three are warned" each "anna boris cleo" hears "$stopping"
  check "$title: the three are out" each "anna boris cleo" is_out "$srv.*(has.stopped|disconnected.you)" 120
  check "$title: it is stopped" felis wait "$srv" Stopped 240
}

part_kinds() {
  while [ $# -ge 2 ]; do
    kind "$1" "$2"
    client latest_log "$srv" > "$OUT/$srv.txt" 2>&1
    client down "$srv" 240 > /dev/null 2>&1
    shift 2
  done
}

# soon_back NUMBER wants alpha to run again soon, or keeps what its process says and does meanwhile as hang-NUMBER.txt.
soon_back() {
  local pid
  sleep 10
  client running alpha 100 && return
  pid="$(game_process "$h" alpha)"
  root "$h" "
    k3s kubectl -n minecraft get minecraftserver alpha -o jsonpath='{.status}'
    nsenter -t ${pid:-1} -n ss -ltnp
    ${pid:+kill -QUIT $pid}
    sleep 3
    k3s kubectl -n minecraft logs alpha-0 -c minecraft --tail=500" > "$OUT/hang-$1.txt" 2>&1
  client running alpha 500
  return 1
}

# starts TYPE VERSION TIMES restarts the server so many times beside three clients that draw.
part_starts() {
  local i
  world "$1" "$2" || return
  must "the game runs with the agent that repairs its RCON" root "$h" "pgrep -af 'java .*-javaagent:/felis/bin/rcon-start.jar'" || return
  must "the three enter" each "anna boris cleo" enters || return
  for ((i = 1; i <= $3; i++)); do
    check "restart $i" felis api olga POST "$a/restart"
    check "alpha is soon back" soon_back "$i"
  done
}

kinds=()
case "$part" in
  lists|power|tasks|starts) ;;
  entry|rights) memory=7680 ;;
  kinds)
    memory=6656
    for ((i = 3; i < $#; i += 2)); do
      next=$((i + 1))
      kinds+=("${!i}$(tr -d . <<< "${!next}")")
    done
    if [ "$3" = forge ] || [ "$3" = neoforge ]; then
      loader="$3"
      for who in "${people[@]}"; do version[$who]="$4"; done
    fi
    ;;
  *) check "a part named $part" false ;;
esac
if [ "$(type -t "part_$part")" = function ]; then
  ! platform || "part_$part" "${@:3}"
fi
for who in "${people[@]}"; do
  game "$who" leave
  [ ! -e "$LAB/$who/out/client.txt" ] || cp "$LAB/$who/out/client.txt" "$OUT/client-$who.txt"
done
root "$h" "k3s kubectl -n felis logs deploy/felis-velocity --tail=4000" > "$OUT/velocity.txt" 2>&1
[ "$part" = kinds ] || client latest_log alpha > "$OUT/alpha.txt" 2>&1
kill "${background[@]}" 2>/dev/null
true
