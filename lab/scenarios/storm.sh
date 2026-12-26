# shellcheck shell=bash
# storm IMAGE team|community SEED [MINUTES]: the crowd works while one part of the installation after the other fails.
h=host1
mode="${2:-team}"
seed="felis-storm-${3:-1}"
minutes="${4:-75}"

crowd() { CROWD_IP="$(ip_of "$h")" CROWD_KEY="$LAB/key" CROWD_OUT="$OUT" CROWD_SEED="$seed" CROWD_RAW="$RAW" python3 "$HERE/crowd.py" "$@"; }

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

say "$minutes minutes of everybody at once while things break"
check "everybody works for $minutes minutes while one part after the other fails" crowd storm "$minutes" trouble
note "$(cat "$OUT/crowd-trouble.txt" 2>/dev/null)"
note "$(crowd report 2>&1)"
during "every kind of work and every kind of trouble happened" real scenario
during "everything is well again in the time it may take" recovery
during "outside of trouble no answer is a 5xx, except a 503 that says when to try again" errors
during "a console command is only called uncertain while its server or the platform was failing" uncertain
during "outside of trouble no ordinary answer takes longer than 30 seconds" slow
during "no well-formed request is called malformed or unknown" wellformed
during "nobody is refused what their role allows" rights
during "nobody is signed out except by the Owner" sessions
during "no platform pod dies without being hit" pods
during "no game ends without being stopped or hit" games
during "the game proxy answers unless it was hit itself" proxy
during "nobody gets at anything their role forbids" leaks
during "a former collaborator, owner, session or API key is refused within 5 seconds" revocation
during "an open console ends within 75 seconds after the access is withdrawn" streams
during "what is read is the last accepted change, never a refused or an overwritten one" updates
during "every accepted file operation and export is carried out" jobs
during "a server whose creation got no answer can be created again" "half made"

say "after the storm"
check "everything settles within 15 minutes: each server runs or is stopped as last asked, no job is left over" crowd settle 900
check "a backup, restore or export that failed says why" crowd silent_failures
check "no lock is left on any server" crowd locks
check "read back afterwards, everything is what the last accepted change made it" crowd readback
check "the audit log names every accepted change with its author and calls no refused one done" crowd audit_log
if [ "$FAIL" -gt 0 ]; then
  dump "$h" storm
fi
check "deleted servers are gone with their volumes, the new ones start" crowd came_and_went
check "every server starts, lets a player in, stops and takes a file afterwards" crowd cycle
check "every backup marked complete can be restored with the files of its time, and the servers start again" crowd restores
check "platform pods are healthy" settled "$h" 600
check "doctor" within 600 doctor "$h"
