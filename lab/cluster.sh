# shellcheck shell=bash
# Steps from "多机部署与高可用" and platform tasks, shared by the scenarios.

copy_file() { root "$1" "cat $2" | root "$3" "umask 077; cat > $2"; }

# firewall_of MACHINE prints its rules, to see in the log what Felis opened.
firewall_of() { root "$1" 'if command -v ufw >/dev/null; then ufw show added; else firewall-cmd --list-all; fi'; }

# firewall_names MACHINE OTHER [PORT] wants a rule for the address of the other machine.
firewall_names() { firewall_of "$1" | tee /dev/stderr | grep -F "$(ip_of "$2")" | grep -F "${3:-}"; }

# shows_usage SERVER wants the panel to have figures for the processor and the memory of a running server.
shows_usage() {
  local usage
  usage="$(felis api main GET "/api/v1/servers/$1/usage" | head -1)"
  echo "$usage" | cut -c1-300
  jq -e '.current != null' <<< "$usage" > /dev/null
}

# add_worker CONTROLLER WORKER [WORKER ARGS] follows steps 1 to 5.
add_worker() {
  local ctl="$1" w="$2" extra="${3:-}"
  check "open the ports for $w" on "$ctl" "sudo felis node allow-peer $(ip_of "$w")"
  check "create a join token" on "$ctl" 'sudo rm -f /root/worker.token; sudo felis node token --ttl 30m --out /root/worker.token'
  copy_file "$ctl" /root/worker.token "$w"
  check "install the worker software on $w" install_felis "$w" "install-$w" "--worker --dev $extra"
  check "$w joins" on "$w" "sudo felis node join --server https://$(ip_of "$ctl"):6443 --token-file /root/worker.token"
  root "$w" 'rm -f /root/worker.token'
  root "$ctl" 'rm -f /root/worker.token'
  firewall_of "$ctl"
  firewall_of "$w"
  check "felis node list shows $w" on "$ctl" "sudo felis node list | grep $w"
}

node_state() { felis api main GET /api/v1/nodes | head -1 | jq -r --arg n "$1" '.nodes[] | select(.name == $n) | "ready=\(.ready) approved=\(.approved) fenced=\(.fenced)"'; }

# node_task BODY [SECONDS] runs a platform task to its end.
node_task() { felis task "$@"; }

# node_refuses BODY PATTERN [SECONDS] wants the task refused or failed with a message that matches.
node_refuses() { felis task_refused "$@"; }

# api_back MACHINE waits for the restart of felis-api that ends some tasks and signs the Owner in again.
api_back() {
  sleep 10
  root "$1" 'k3s kubectl -n felis rollout status deploy/felis-api --timeout=300s' && panel_up 120 && signed_in 120
}

approve() { node_task "{\"action\":\"approve\",\"name\":\"$1\",\"confirmMaintenance\":true}"; }

# status_of SERVER prints the server's status as one line of JSON.
status_of() { felis api main GET "/api/v1/servers/$1/status" | head -1; }

node_of() { status_of "$1" | jq -r .nodeName; }

on_node() { [ "$(node_of "$1")" = "$2" ] || { echo "$1 is on $(node_of "$1"), expected $2"; return 1; }; }

# migrate SERVER NODE starts a move; a server that has just stopped or moved, or is being backed up, gets three minutes.
migrate() {
  local answer end=$((SECONDS + 180))
  until answer="$(felis api main POST "/api/v1/servers/$1/migrations" "{\"targetNode\":\"$2\"}")"; do
    echo "$answer"
    grep -qE 'migration_busy|not_stopped|maintenance_in_progress|"conflict"' <<< "$answer" && ((SECONDS < end)) || return 1
    sleep 5
  done
  echo "$answer"
}

# migration_ends SERVER STATE [SECONDS] waits for the operation after the last one that succeeded here.
migration_ends() {
  local answer="" state id seen="$HUNT_ROOT/migration-$1" end=$((SECONDS + ${3:-420}))
  while ((SECONDS < end)); do
    answer="$(felis api main GET "/api/v1/servers/$1/migrations" | head -1)"
    id="$(jq -r '.id // empty' <<< "$answer" 2>/dev/null)"
    state="$(jq -r '.state // empty' <<< "$answer" 2>/dev/null)"
    if [ -n "$id" ] && [ "$id" != "$(cat "$seen" 2>/dev/null)" ]; then
      [ "$state" != succeeded ] || printf '%s\n' "$id" > "$seen"
      case "$state" in
        "$2") return 0 ;;
        succeeded|failed|aborted) echo "$answer"; return 1 ;;
      esac
    fi
    sleep 4
  done
  echo "$answer"
  return 1
}

node_lost() {
  local end=$((SECONDS + 240))
  while ((SECONDS < end)); do
    [[ "$(node_state "$1")" == ready=false* ]] && return 0
    sleep 4
  done
  node_state "$1"
  return 1
}
