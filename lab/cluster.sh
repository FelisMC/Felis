# shellcheck shell=bash
# Steps from "多机部署与高可用" and platform tasks, shared by the scenarios.

copy_file() { root "$1" "cat $2" | root "$3" "umask 077; cat > $2"; }

uses_ufw() { root "$1" 'command -v ufw >/dev/null && ufw status | grep -q active'; }

# open_ports CONTROLLER WORKER follows step 1 of adding a worker.
open_ports() {
  local ctl="$1" w="$2" ci wi
  ci="$(ip_of "$ctl")" wi="$(ip_of "$w")"
  if uses_ufw "$ctl"; then
    on "$ctl" "sudo ufw allow from $wi to any port 6443 proto tcp; sudo ufw allow from $wi to any port 8472 proto udp" || return 1
  else
    on "$ctl" "sudo felis node allow-peer $wi" || return 1
  fi
  if uses_ufw "$w"; then
    on "$w" "sudo ufw allow from $ci to any port 8472 proto udp; sudo ufw allow from 10.42.0.0/16; sudo ufw allow from 10.43.0.0/16"
  fi
}

# add_worker CONTROLLER WORKER [WORKER ARGS] follows steps 1 to 5.
add_worker() {
  local ctl="$1" w="$2" extra="${3:-}"
  check "open the ports for $w" open_ports "$ctl" "$w"
  check "create a join token" on "$ctl" 'sudo rm -f /root/worker.token; sudo felis node token --ttl 30m --out /root/worker.token'
  copy_file "$ctl" /root/worker.token "$w"
  check "install the worker software on $w" install_felis "$w" "install-$w" "--worker $extra"
  check "$w joins" on "$w" "sudo felis node join --server https://$(ip_of "$ctl"):6443 --token-file /root/worker.token"
  root "$w" 'rm -f /root/worker.token'
  root "$ctl" 'rm -f /root/worker.token'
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
