# shellcheck shell=bash
# signals IMAGE: what the panel records about restarts, a full Java heap and the whitelist of a real server.
h=host1
api=/api/v1/servers

client() { python3 "$HERE/software.py" "$@"; }
state_of() { felis api main GET "$api/$1/status" | head -1; }
latest_event() { state_of "$1" | jq '[.events[]?.seq] | max // 0'; }
events_since() { state_of "$1" | jq -r --argjson since "$2" '[.events[]? | select(.seq > $since) | .type + (if .reason then ":" + .reason else "" end)] | join(" ")'; }
happened() { [ "$(events_since "$1" "$2" | tee /dev/stderr)" = "$3" ]; }
whitelist_is() { [ "$(felis api main GET "$api/$1/access/whitelist" | head -1 | tee /dev/stderr | jq .enabled)" = "$2" ]; }

# planned SERVER STEP runs a scheduled task with that one step now.
planned() {
  local url="$api/$1/schedules" id
  id="$(felis api main POST "$url" "{\"label\":\"lab\",\"steps\":[$2],\"every_minutes\":0,\"minute_of_day\":0,\"weekdays\":127,\"timezone\":\"UTC\"}" | head -1 | jq .id)"
  felis api main POST "$url/$id/run"
}

heap_jar() {
  mkdir -p "$LAB/heap"
  cat > "$LAB/heap/Main.java" <<'JAVA'
import java.util.ArrayList;

public class Main {
    public static void main(String[] args) throws Exception {
        System.out.println("filling the heap");
        var kept = new ArrayList<byte[]>();
        while (true) {
            kept.add(new byte[1 << 20]);
            Thread.sleep(5);
        }
    }
}
JAVA
  printf 'Main-Class: Main\n' > "$LAB/heap/manifest"
  javac --release 17 -d "$LAB/heap/classes" "$LAB/heap/Main.java" && jar cfm "$LAB/heap/heap.jar" "$LAB/heap/manifest" -C "$LAB/heap/classes" .
}

heap_crash() { state_of heap | jq -e '.lastCrash | debug | .reason == "HeapExhausted" and .exitCode == 3'; }

machine "$h" "$1" 11 10240 4 60G
prepare_host "$h"
use_host "$h"
check "install" install_felis "$h" install-1
check "the panel answers" panel_up 300
check "first run" first_run install-1

say "three ways to restart"
check "create a server" felis mksrv alpha paper 26.3 2Gi
never_idle alpha
check "start it" awake alpha 600
since="$(latest_event alpha)"
check "restart from the panel" felis api main POST "$api/alpha/restart"
check "it is recorded as one restart" within 420 happened alpha "$since" "Restarted Started:Restarted"
since="$(latest_event alpha)"
check "a scheduled restart" planned alpha '{"type":"restart"}'
check "it is recorded as one restart" within 420 happened alpha "$since" "Restarted Started:Restarted"
since="$(latest_event alpha)"
check "restart typed in the console" client typed alpha restart
check "it is recorded as one restart" within 420 happened alpha "$since" "Restarted Started:Restarted"

say "the whitelist switch"
check "a new server has it off" whitelist_is alpha false
check "turn it on in the console" client run alpha "whitelist on"
check "the panel shows it on" within 30 whitelist_is alpha true
check "turn it off in the console" client run alpha "whitelist off"
check "the panel shows it off" within 30 whitelist_is alpha false

say "a full Java heap"
check "build a program that fills its heap" heap_jar
check "create a server with it" client make heap custom - jar=heap.jar java=21 memory=1Gi storage=2Gi
check "upload it" client upload heap heap.jar "$LAB/heap/heap.jar"
felis api main POST "$api/heap/wake"
check "the crash is recorded as a full heap" within 420 heap_crash
state_of heap | jq -c '.events, .lastCrash'
check "the other server keeps running" client running alpha 30
check "the crashing server can be stopped" stopped heap
check "all other pods healthy" settled "$h" 120
