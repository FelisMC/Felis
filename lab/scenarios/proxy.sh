# shellcheck shell=bash
# proxy IMAGE: a machine that reaches the outside only through a proxy, then another proxy, one on the machine itself and none.
h=host1
first="http://felis:p%23ss@$NET.1:7890" second="http://$NET.1:7891" own="http://127.0.0.1:7892"
env_file=/etc/systemd/system/k3s.service.env

# through NAME PROXY LOG runs the documented command with https_proxy=PROXY; NAME "-" leaves the variable out.
through() {
  local given="https_proxy='$1'" curl_proxy=()
  [ "$1" != - ] || given=""
  [ -z "$1" ] || [ "$1" = - ] || curl_proxy=(-x "'$1'")
  on "$h" "set -o pipefail; curl ${curl_proxy[*]} -fsSL $RAW/install.sh | sudo $given bash -s -- --dev" > "$OUT/$2.log" 2>&1
  local rc=$?
  tail -n 15 "$OUT/$2.log"
  return $rc
}

# closed and opened shut and open every way out of the machine but the proxies.
closed() { ways_out -I; }
opened() { ways_out -D; }
ways_out() {
  sudo iptables "$1" FORWARD -i br-lab -p tcp -m multiport --dports 80,443 -j REJECT --reject-with tcp-reset
  sudo iptables "$1" INPUT -i br-lab -p tcp --dport 443 -j REJECT --reject-with tcp-reset
}

proxies_of_k3s() { root "$h" "grep -i proxy $env_file; stat -c '%a %U' $env_file"; }
k3s_uses() { proxies_of_k3s | tee /dev/stderr | grep -qiE "^https_proxy=[\"']?$1[\"']?\$"; }
private_file() { [ "$(root "$h" "stat -c '%a %U' $env_file")" = "600 root" ]; }
direct_kept() { proxies_of_k3s | grep -iE '^no_proxy=' | tee /dev/stderr | grep -F 10.0.0.0/8 | grep -qF "$(ip_of "$h")"; }
no_proxy_left() { ! root "$h" "grep -iE '^(containerd_)?https_proxy=' $env_file"; }
pods_use() { [ "$(root "$h" 'k3s kubectl -n felis get secret felis-download-proxy -o jsonpath="{.data.https}" 2>/dev/null | base64 -d')" = "$1" ]; }
started_at() { root "$h" 'systemctl show -p ActiveEnterTimestampMonotonic k3s'; }
game_pod() { root "$h" 'k3s kubectl -n minecraft get pod alpha-0 -o jsonpath="{.metadata.uid} {.status.containerStatuses[*].restartCount}"'; }
asked_for() { sort "$OUT/$1" | uniq -c; grep -qx "$2" "$OUT/$1"; }
# answered LOG: every host that was first asked without the password was then reached with it.
answered() { ! sed -n 's/^DENIED \(.*\):[0-9]*$/\1/p' "$OUT/$1" | sort -u | grep -vxF -f <(grep -v ' ' "$OUT/$1"); }
client() { python3 "$HERE/software.py" "$@"; }

# runs_with NAME TYPE VERSION [OPTION]... creates a server, sees it run and stops it.
runs_with() {
  check "create $2 $3" client make "$1" "$2" "$3" memory=2Gi "${@:4}"
  check "$2 $3 runs" client up "$1" 900
  check "$2 $3 stops" client down "$1"
}

# asked_since LINE HOST: the first proxy was asked for the host after that line of its log.
asked_since() { tail -n "+$(($1 + 1))" "$OUT/proxy-first.log" | sort | uniq -c; tail -n "+$(($1 + 1))" "$OUT/proxy-first.log" | grep -qx "$2"; }
servers_know_nothing() { ! root "$h" 'k3s kubectl -n minecraft get pod,statefulset,configmap,secret -o yaml' | grep -aE '7890|p%23ss|p#ss|cCNzcw'; }

machine "$h" "$1" 11 8192 4 60G
prepare_host "$h"
use_host "$h"
picture "$h" 1-before
python3 "$HERE/proxy.py" 7890 "$OUT/proxy-first.log" 'felis:p#ss' &
python3 "$HERE/proxy.py" 7891 "$OUT/proxy-second.log" &
second_proxy=$!

say "without the proxy"
root "$h" "curl -fsSL $RAW/install.sh > /root/install.sh"
closed
check "the installer refuses a machine that reaches nothing" refused root "$h" 'bash /root/install.sh --dev > /root/refused.log 2>&1'
root "$h" 'cat /root/refused.log' | tee "$OUT/refused.log"
check "it names the way through a proxy and changed nothing" bash -c "grep -q 'guide/deployment#proxy' '$OUT/refused.log' && grep -q 'Nothing was changed' '$OUT/refused.log'"
check "it installed no k3s" root "$h" '! command -v k3s'
check "a malformed proxy address is refused" refused root "$h" 'https_proxy="http://us#er:pw@10.77.0.1:7890" bash /root/install.sh --dev'

say "the first installation through a proxy with a password"
check "install" through "$first" install-1
cat "$OUT/install-1.log"
check "the output shows the proxy without its password" bash -c "grep -qF '$NET.1:7890' '$OUT/install-1.log' && ! grep -qF 'p%23ss' '$OUT/install-1.log'"
check "k3s keeps the proxy" k3s_uses "$first"
check "only root reads the file with the password" private_file
check "k3s reaches private networks and itself directly" direct_kept
check "the downloads of Pods get the proxy" pods_use "$first"
check "the images came through the proxy" asked_for proxy-first.log registry-1.docker.io
check "every host was reached with the password" answered proxy-first.log
check "the panel answers" panel_up 300
check "all pods healthy" settled "$h" 420
check "first run" first_run install-1

say "every kind of server while only the proxy leads outside"
asked="$(wc -l < "$OUT/proxy-first.log")"
runs_with p-vanilla vanilla 26.4.1
runs_with p-fabric fabric 1.21.11
runs_with p-quilt quilt 1.21.11
runs_with p-forge-old forge 1.12.2 build=14.23.5.2847
runs_with p-forge forge 1.20.1
runs_with p-neoforge neoforge 1.21.1
check "create a server" felis mksrv alpha
never_idle alpha
check "start it" awake alpha
for host in fill.papermc.io meta.fabricmc.net meta.quiltmc.org api.modrinth.com cdn.modrinth.com maven.minecraftforge.net maven.neoforged.net piston-data.mojang.com; do
  check "$host was reached through the proxy" asked_since "$asked" "$host"
done
check "every host was reached with the password" answered proxy-first.log
check "nothing about the proxy reaches the servers" servers_know_nothing
opened

say "again without naming a proxy"
before="$(started_at)" pod="$(game_pod)"
check "rerun" through - install-2
check "it says that the earlier proxy stays" grep -F 'stays in use for k3s' "$OUT/install-2.log"
check "k3s still has it" k3s_uses "$first"
check "k3s was not restarted" test "$(started_at)" = "$before"
check "the downloads still have it" pods_use "$first"

say "another proxy"
check "rerun" through "$second" install-3
check "k3s has the new one" k3s_uses "$second"
check "k3s was restarted for it" refused test "$(started_at)" = "$before"
check "the downloads have the new one" pods_use "$second"
check "the panel answers" panel_up 420
check "the running server was left alone" test "$(game_pod)" = "$pod"

say "that proxy is switched off"
kill "$second_proxy"
runs_with p-direct fabric 1.20.1
runs_with p-direct-neo neoforge 26.4.1

say "a proxy on the machine itself"
root "$h" 'cat > /root/proxy.py' < "$HERE/proxy.py"
root "$h" 'nohup python3 -I /root/proxy.py 7892 /root/proxy.log > /dev/null 2>&1 &'
check "rerun" through "$own" install-4
check "it warns that Pods cannot use it" grep -F 'Pods cannot reach a proxy on a loopback address' "$OUT/install-4.log"
check "k3s has it" k3s_uses "$own"
check "the downloads go without a proxy" refused root "$h" 'k3s kubectl -n felis get secret felis-download-proxy'

say "no proxy any more"
check "rerun with an empty https_proxy" through "" install-5
check "k3s has none" no_proxy_left
check "the panel answers" panel_up 420
check "all pods healthy" settled "$h" 420
check "the running server was left alone through all of it" test "$(game_pod)" = "$pod"
check "doctor" within 300 doctor "$h"

say "uninstall"
check "purge" uninstall_felis "$h" uninstall-1 '--purge --yes'
check "no proxy setting stays behind" root "$h" "! ls $env_file /etc/systemd/system/k3s.service.d 2>/dev/null | grep ."
