# shellcheck shell=bash
# coverage IMAGE [community|team]: every operation of the API contract as every role in both platform modes, every setting and every felis command.
h=host1
modes=(community team)
[ -z "${2:-}" ] || modes=("$2")

coverage() { python3 "$HERE/coverage.py" "$@" 2>&1 | tee -a "$OUT/coverage.log"; }

# take REF fetches the contract, the table of commands and the game stack of a commit or branch.
take() {
  local file
  for file in api/openapi.yaml cmd/felis/run.go deploy/game-stack.lock; do
    curl -fsSL --retry 3 -o "$HUNT_ROOT/${file##*/}" "https://raw.githubusercontent.com/FelisMC/Felis/$1/$file" || return 1
  done
}

# contract_of_version reads the contract of the version that is installed.
contract_of_version() {
  local version ref refs
  version="$(on "$h" 'sudo felis version')" || return 1
  printf '%s\n' "$version"
  refs="$(sed -nE 's/^ *revision: *([0-9a-f]{40}).*/\1/p; s/^felis .*(\+g|dev-)([0-9a-f]{7,40}).*/\2/p' <<< "$version")"
  if [ -e "$LAB/source/version" ]; then
    refs+=" $(sed -nE 's/^source: *([^ ]+) *$/\1/p' "$HERE/run.txt")"
  else
    refs+=" main"
  fi
  for ref in $refs; do
    if take "$ref"; then
      note "contract and commands: $ref"
      coverage contract "$HUNT_ROOT/openapi.yaml" && coverage names "$HUNT_ROOT/run.go"
      return
    fi
  done
  echo "the contract of the installed version is at none of: $refs"
  return 1
}

# watch_pods keeps every state of every Pod, because Jobs and their Pods are deleted soon after their end.
watch_pods() {
  while :; do
    root "$h" 'k3s kubectl get pods -A --watch -o json' < /dev/null >> "$HUNT_ROOT/pods.json" 2>/dev/null
    printf '\n' >> "$HUNT_ROOT/pods.json"
    sleep 2
  done
}

end_background() {
  kill "$watcher" "$services"
  pkill -f 'kubectl get pods -A --watch -o json'
  wait "$watcher" "$services"
} 2>/dev/null

# by_hand NAMESPACE CRONJOB starts a scheduled task now and waits for its good end.
by_hand() {
  root "$h" "k3s kubectl -n $1 create job coverage-$2 --from=cronjob/felis-$2 && k3s kubectl -n $1 wait job/coverage-$2 --for=condition=complete --timeout=420s" && return 0
  root "$h" "k3s kubectl -n $1 logs job/coverage-$2 --all-containers --tail=20"
  return 1
}

# command_works NAME CODES PATTERN COMMAND... runs a felis command on the machine; its exit status and one printed line have to fit.
command_works() {
  local name="$1" codes="$2" pattern="$3" said rc
  shift 3
  said="$(on "$h" "$*" < /dev/null 2>&1)"
  rc=$?
  printf '%s\n' "$said"
  [[ "|$codes|" == *"|$rc|"* ]] || { echo "exit status $rc, documented: $codes"; return 1; }
  grep -qE -- "$pattern" <<< "$said" || { echo "no line fits: $pattern"; return 1; }
  printf '%s\n' "$name" >> "$OUT/coverage-commands.txt"
}

administrator='setup-link|break-glass|update|doctor|converge|domain|server-migrate'

# documented_help asks the administrator's commands for their flags on the machine.
documented_help() {
  local name said rc bad=0
  for name in ${administrator//|/ } 'db audit-export'; do
    said="$(on "$h" "sudo felis $name -h" < /dev/null 2>&1)"
    rc=$?
    if [ "$rc" != 0 ] || ! grep -qi usage <<< "$said"; then
      echo "felis $name -h ends with status $rc and prints: ${said:0:200}"
      bad=1
    fi
  done
  return $bad
}

# internal_help asks every other command of the binary for its flags inside felis-api.
internal_help() {
  local names
  names="$(grep -vxE "$administrator" "$HUNT_ROOT/commands.txt")" || return 1
  root "$h" "
    bad=0
    for name in ${names//$'\n'/ }; do
      said=\$(timeout 30 k3s kubectl -n felis exec deploy/felis-api -c api -- /usr/local/bin/felis \$name -h < /dev/null 2>&1)
      rc=\$?
      said=\$(grep -v '^command terminated with exit code' <<< \"\$said\")
      case \$rc in 0|2) fits=1 ;; *) fits=0 ;; esac
      if [ -z \"\$said\" ] || grep -qE 'unknown command|^panic:' <<< \"\$said\"; then fits=0; fi
      if [ \$fits = 0 ]; then echo \"felis \$name -h ends with status \$rc and prints: \${said:0:200}\"; bad=1; fi
    done
    exit \$bad"
}

# applied creates a stopped server from a form on standard input and removes it.
applied() {
  local form='{"name":"cov-applied","subdomain":"cov-applied","displayName":"Coverage","image":"docker.io/library/busybox:1.36","memory":"1Gi","storage":"1Gi"}' state
  command_works apply 0 'created MinecraftServer minecraft/cov-applied' "echo '$form' | sudo felis apply -f -" || return 1
  state="$(root "$h" 'k3s kubectl -n minecraft get minecraftserver cov-applied -o jsonpath="{.spec.desiredState}"; k3s kubectl -n minecraft delete minecraftserver cov-applied --timeout=120s >/dev/null')"
  echo "desired state: $state"
  [ "$state" = Stopped ]
}

# emergency_console opens the break-glass console, waits for its menu and leaves it with Ctrl+C.
emergency_console() {
  local screen="$OUT/coverage-console.txt" menu='Provision or reset the Owner' rc
  : > "$screen"
  { within 60 grep -q "$menu" "$screen"; sleep 2; printf '\003'; sleep 10; } |
    timeout 100 "${SSH[@]}" -tt "tester@$(ip_of "$h")" 'stty rows 40 cols 120; TERM=xterm sudo felis break-glass' > "$screen" 2>&1
  rc=$?
  tail -c 1500 "$screen" | tr -d '\033'
  [ "$rc" = 0 ] || { echo "the console ends with status $rc"; return 1; }
  grep -q "$menu" "$screen" || { echo "the console shows no menu"; return 1; }
  grep -q 'no changes made' "$screen" || { echo "the console does not say that nothing was changed"; return 1; }
  echo break-glass >> "$OUT/coverage-commands.txt"
}

# join_token creates, lists and revokes a join token without printing it.
join_token() {
  local said id
  said="$(on "$h" 'sudo felis node token 5m --out /root/coverage-token' 2>&1)" || { echo "no token was written"; return 1; }
  id="$(sed -nE 's/^Join token written to .*\(ID ([a-z0-9]{6}),.*/\1/p' <<< "$said")"
  [ -n "$id" ] || { echo "the command names no token"; return 1; }
  said="$(on "$h" 'sudo felis node token list')" || return 1
  grep -q "^$id" <<< "$said" || { echo "the new token is not listed"; return 1; }
  on "$h" 'sudo felis node token 5m --out /root/coverage-token' >/dev/null 2>&1 && { echo "an existing token file was overwritten"; return 1; }
  on "$h" "sudo felis node token revoke $id && sudo rm /root/coverage-token" || { echo "the token cannot be revoked"; return 1; }
  said="$(on "$h" 'sudo felis node token list')" || return 1
  refused grep -q "^$id" <<< "$said"
}

# worker_rule opens and closes the firewall for a worker where firewalld runs; elsewhere the command names the ports to open.
worker_rule() {
  local rules
  if ! root "$h" 'systemctl is-active --quiet firewalld'; then
    command_works node 1 'firewalld is not active; configure .*6443/tcp' "sudo felis node allow-peer $NET.77"
    return
  fi
  command_works node 0 '^Allowed ' "sudo felis node allow-peer $NET.77" || return 1
  rules="$(root "$h" 'firewall-cmd --list-rich-rules')" || return 1
  grep -q "$NET.77.*6443" <<< "$rules" || { echo "no rule for the worker: $rules"; return 1; }
  command_works node 0 '^Revoked ' "sudo felis node revoke-peer $NET.77" || return 1
  rules="$(root "$h" 'firewall-cmd --list-rich-rules')" || return 1
  refused grep "$NET.77" <<< "$rules"
}

for mode in "${modes[@]}"; do
  [[ "$mode" =~ ^(community|team)$ ]] || { echo "coverage IMAGE [community|team]"; exit 2; }
done
sudo tee -a /etc/hosts >/dev/null <<< "$NET.11 console.play.test op.console.play.test"
machine "$h" "$1" 11 12288 4 60G
prepare_host "$h"
use_host "$h"
COVERAGE_ADDR="$(ip_of "$h")"
export COVERAGE_ADDR COVERAGE_OUT="$OUT" COVERAGE_SSH="${SSH[*]}" COVERAGE_RUNNER="$NET.1"

check "install" install_felis "$h" install-1
check "panel answers" panel_up 300
watch_pods > /dev/null 2>&1 &
watcher=$!
check "first run" first_run install-1
check "set the domain" on "$h" 'sudo felis domain set -yes play.test || [ $? = 137 ]'  # the command says that the restart can end it
export FELIS_BASE=https://op.console.play.test:30443
check "the panel answers under the domain" panel_up 420
check "the Owner signs in under the domain" signed_in 420
check "the contract and the list of commands of the installed version can be read" contract_of_version

python3 "$HERE/coverage.py" serve > "$OUT/coverage-services.log" 2>&1 &
services=$!
before=$FAIL
check "3 administrators, 9 ordinary users and 7 servers with an owner, a manager and an operator" coverage world
if [ "$FAIL" -gt "$before" ]; then
  note "nothing to call without the people and the servers"
  end_background
  return 0
fi

for mode in "${modes[@]}"; do
  before=$FAIL
  say "$mode mode: every operation as every role"
  check "the platform changes to $mode mode" coverage mode "$mode"
  check "$mode mode: every operation is called without a session, with every role and with API keys" coverage matrix "$mode"
  check "$mode mode: everybody is let in and refused as the contract and the permission table say" coverage verdict access "$mode"

  say "$mode mode: every operation at work"
  check "$mode mode: the work of every operation is done to the end" coverage exercise "$mode"
  while IFS=$'\t' read -r group title; do
    check "$mode mode: $title" coverage verdict exercise "$mode" "$group"
  done < <(coverage groups)
  check "$mode mode: no answer is a server error" coverage verdict 5xx "$mode"
  check "$mode mode: every answer has a status the contract lists for its operation" coverage verdict undocumented "$mode"
  check "$mode mode: every answer has the fields and types of the contract" coverage verdict schema "$mode"
  check "$mode mode: every operation succeeds for somebody, or is refused because the mode or a single machine does not have it" coverage missing "$mode"
  python3 "$HERE/coverage.py" report "${modes[@]}" > "$OUT/coverage.txt"
  [ "$FAIL" -eq "$before" ] || dump "$h" "$mode"
done

say "every felis command"
before=$FAIL
check "the scheduled health check runs by hand" by_hand felis watchdog
check "the scheduled clean-up runs by hand" by_hand minecraft reaper
check "the scheduled update check runs by hand" by_hand felis update-check
check "the scheduled database backup runs by hand" by_hand felis db-backup
check "felis -h lists the commands" command_works help 0 'felis setup-link' 'felis -h'
check "the administrator's commands print their flags with -h and end with status 0" documented_help
check "every internal command prints its flags with -h" internal_help
check "an unknown command ends with status 2" command_works unknown 2 'unknown command' 'sudo felis coverage'
check "felis version names the running version" command_works version 0 '^felis [^ ]+$' 'sudo felis version'
check "felis status lists the platform" command_works status 0 'felis-api' 'sudo felis status'
check "felis logs follows a component" command_works logs 124 '[^ ]' 'sudo timeout 15 felis logs velocity --tail=5'
check "felis logs refuses an unknown component with status 2" command_works logs 2 'unknown component' 'sudo felis logs coverage'
check "felis update compares the versions and names the install command" command_works update 0 'deploy/install\.sh \| sudo bash -s -- --dev$' 'sudo felis update'
check "felis doctor reaches its last line" command_works doctor '0|1' '^(no problems found|checks finished: [0-9]+ problem\(s\): )' 'sudo felis doctor'
check "felis db audit-export prints the log since yesterday" command_works db 0 '^\{.*"action"' 'set -o pipefail; sudo felis db audit-export -since "$(date -u -d yesterday +%F)" | tail -n 3'
check "felis db audit-export refuses a wrong date with status 2" command_works db 2 'since' 'sudo felis db audit-export -since yesterday'
check "felis migrate up finds the database up to date" command_works migrate 0 'already up to date' 'sudo felis migrate up'
check "felis offsite keygen prints a key" command_works offsite 0 '^[^ ]{20,}$' 'sudo felis offsite keygen'
check "felis setup-link gives no new link while there is an Owner" command_works setup-link 0 'already configured' 'sudo felis setup-link'
check "felis setup does the same" command_works setup 0 'already configured' 'sudo felis setup'
check "felis apply creates a stopped server from a form" applied
check "felis apply refuses a broken form with status 1" command_works apply 1 'invalid JSON' "echo '{' | sudo felis apply -f -"
check "felis domain set changes nothing without -yes" command_works domain 0 'Nothing was changed' 'sudo felis domain set other.test'
check "felis domain check still finds the old domain" command_works domain '0|1' 'root play\.test' 'sudo felis domain check'
check "felis node list names the machine" command_works node 0 ' Ready ' 'sudo felis node list'
check "felis node token writes, lists and revokes a token" join_token
check "felis node allow-peer and revoke-peer open and close the firewall for one address" worker_rule
check "felis node approve wants a name" command_works node 2 'name one node' 'sudo felis node approve'
check "felis node fence changes nothing without -yes" command_works node 0 'Nothing was changed' 'sudo felis node fence -name coverage'
check "felis server-migrate says that one machine cannot move servers" command_works server-migrate 1 'needs multi-node mode' 'sudo felis server-migrate status -name cov-run'
check "felis mirror-build-tools starts a copy" command_works mirror-build-tools 0 'job.batch/felis-build-tools-[0-9]+ created' 'sudo felis mirror-build-tools'
check "felis break-glass opens the emergency console" emergency_console
check "felis converge repairs the player entry" command_works converge 0 'felis-api runs this as task' 'sudo felis converge'
check "the platform is healthy after all of it" settled "$h" 420
end_background
check "every felis command ran for real, by hand or in a Pod, or prints its help where one machine cannot run it" coverage commands
[ "$FAIL" -eq "$before" ] || dump "$h" commands

say "operations and their best answer in each mode"
cat "$OUT/coverage.txt"
