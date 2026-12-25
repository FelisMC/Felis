# Steps from "多机部署与高可用", shared by the multi-machine scenarios.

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

node_state() { python3 "$HERE/felis.py" api main GET /api/v1/nodes | head -1 | jq -r --arg n "$1" '.nodes[] | select(.name == $n) | "ready=\(.ready) approved=\(.approved) fenced=\(.fenced)"'; }

node_task() {
  local body id state end=$((SECONDS + 300))
  body="$1"
  id="$(python3 "$HERE/felis.py" api main POST /api/v1/settings/node-control/tasks "$body" | tee /dev/stderr | head -1 | jq -r .id)"
  while ((SECONDS < end)); do
    state="$(python3 "$HERE/felis.py" api main GET "/api/v1/settings/node-control/tasks/$id" | head -1)"
    case "$(jq -r .state <<< "$state" 2>/dev/null)" in
      succeeded) return 0 ;;
      failed) echo "$state"; return 1 ;;
    esac
    sleep 3
  done
  echo "$state"
  return 1
}

approve() { node_task "{\"action\":\"approve\",\"name\":\"$1\",\"confirmMaintenance\":true}"; }

node_of() { python3 "$HERE/felis.py" api main GET "/api/v1/servers/$1" | head -1 | jq -r .nodeName; }

on_node() { [ "$(node_of "$1")" = "$2" ] || { echo "$1 is on $(node_of "$1"), expected $2"; return 1; }; }

# migration_ends SERVER STATE [SECONDS]
migration_ends() {
  local state end=$((SECONDS + ${3:-420}))
  while ((SECONDS < end)); do
    state="$(python3 "$HERE/felis.py" api main GET "/api/v1/servers/$1/migrations" | head -1)"
    case "$(jq -r .state <<< "$state" 2>/dev/null)" in
      "$2") return 0 ;;
      succeeded|failed|aborted) echo "$state"; return 1 ;;
    esac
    sleep 4
  done
  echo "$state"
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
