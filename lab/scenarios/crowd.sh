# shellcheck shell=bash
# crowd IMAGE team|community: eleven people with different rights work for 20 minutes, half of the time on the same server.
h=host1
mode="${2:-team}"
seed="${CROWD_SEED:-felis-crowd-1}"

crowd() { CROWD_IP="$(ip_of "$h")" CROWD_KEY="$LAB/key" CROWD_OUT="$OUT" CROWD_SEED="$seed" python3 "$HERE/crowd.py" "$@"; }

# during TITLE TOPIC... checks that the storm left no finding under these topics.
during() {
  local title="$1"
  shift
  check "during the storm: $title" crowd verdict "$@"
}

note "random seed: $seed, mode: $mode"
machine "$h" "$1" 11 12288 4 60G
prepare_host "$h"
use_host "$h"
check "install" install_felis "$h" install-1
check "panel answers" panel_up 300
check "first run" first_run install-1
check "$mode mode with 2 administrators, 8 ordinary users who may only do what their role allows, and 9 servers" crowd setup "$mode"
check "six servers have their first start, three keep running" crowd ready
if [ "$FAIL" -gt 0 ]; then
  note "no storm without its people and servers"
  return 0
fi

say "20 minutes of everybody at once"
check "everybody works at the same time for 20 minutes" crowd storm 20
note "$(crowd report 2>&1)"
during "every kind of work was accepted at least once and about half of it went to one server" real scenario
during "no answer is a 5xx, except a 503 that says when to try again" errors
during "a console command is only called uncertain while its server was being shut down" uncertain
during "no ordinary answer takes longer than 30 seconds" slow
during "no well-formed request is called malformed or unknown" wellformed
during "nobody is refused what their role allows" rights
during "nobody is signed out except by the Owner" sessions
during "no platform pod restarts, is replaced or runs out of memory" pods
during "no game server runs out of its memory" games
during "the game proxy never leaves the server list unanswered for 15 seconds" proxy
during "nobody gets at anything their role forbids" leaks
during "a former collaborator, owner, session or API key is refused within 5 seconds" revocation
during "an open console ends within 75 seconds after the access is withdrawn" streams
during "what is read is the last accepted change, never a refused or an overwritten one" updates
during "every accepted file operation and export is carried out" jobs

say "after the storm"
check "everything settles within 10 minutes: each server runs or is stopped as last asked, no job is left over" crowd settle 600
check "a backup, restore or export that failed says why" crowd silent_failures
check "no lock is left on any server" crowd locks
check "read back afterwards, everything is what the last accepted change made it" crowd readback
check "the audit log names every accepted change with its author and calls no refused one done" crowd audit_log
if [ "$FAIL" -gt 0 ]; then
  dump "$h" storm
fi
check "every server starts, lets a player in, stops and takes a file afterwards" crowd cycle
check "every backup marked complete can be restored with the files of its time, and the servers start again" crowd restores
check "platform pods are healthy" settled "$h" 300
