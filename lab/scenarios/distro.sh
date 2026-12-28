# shellcheck shell=bash
# distro IMAGE [bare]: a whole life on one system; bare starts on a Red Hat 10 relative without the package the installer asks for.
image="$1"
h=host1

say "boot $image"
machine "$h" "$image" 11 6144 4 60G
if [ "${2:-}" = bare ]; then
  check "the installer refuses a system without the netfilter modules" refused install_felis "$h" install-0
  check "it names the package and the reboot" grep -F 'sudo dnf install -y kernel-modules-extra && sudo reboot' "$OUT/install-0.log"
  check "it installed no k3s" root "$h" '! command -v k3s'
  root "$h" 'dnf install -y -q kernel-modules-extra'
  reboot_vm "$h"
else
  prepare_host "$h"
fi
picture "$h" 1-before
use_host "$h"

say "install with the documented command"
check "install ($image)" install_felis "$h" install-1
check "the installer prints a setup link" grep -q 'setup#token=' "$OUT/install-1.log"
if ! grep -q 'setup#token=' "$OUT/install-1.log"; then
  dump "$h" install-1
  return 0
fi
check "panel answers" panel_up 300
check "sudo felis status" on "$h" 'sudo felis status'
check "sudo felis version" on "$h" 'sudo felis version'
check "all pods healthy within 5 minutes" settled "$h" 300
check "doctor" doctor "$h"
check "doctor on a pipe gives the whole report" on "$h" 'sudo felis doctor | grep -E "^(no problems found|checks finished: [0-9]+ problem)"'
check "first run through the setup link" first_run install-1
check "server list entry before any server exists" ping_mc "$(ip_of "$h")"

say "first server"
check "create a server" felis mksrv alpha
never_idle alpha
check "start it" awake alpha
check "write a marker file" felis put alpha marker.txt "before the reboot"
check "players see it" ping_mc "$(ip_of "$h")"
check "console command" felis api main POST /api/v1/servers/alpha/command '{"command":"setblock 0 200 0 diamond_block"}'
check "save" felis api main POST /api/v1/servers/alpha/command '{"command":"save-all flush"}'
note "memory with one server: $(root "$h" 'free -m | sed -n 2,3p | tr -s " " | tr "\n" ";"')"

# back_after WHAT runs the checks after the machine went down.
back_after() {
  check "panel back after $1" panel_up 420
  dump "$h" "after-${1// /-}"
  check "pods healthy after $1" settled "$h" 420
  check "server running again after $1" felis wait alpha Running 420
  check "players see it after $1" ping_mc "$(ip_of "$h")"
}

say "clean reboot"
reboot_vm "$h"
back_after "a reboot"
check "marker survived the reboot" felis expect alpha marker.txt "before the reboot"

say "power cut while the server runs"
check "write another marker" felis put alpha power.txt "before the power cut"
sleep 5
power_off "$h"
power_on "$h"
wait_ssh "$h" 300
back_after "a power cut"
check "marker survived the power cut" felis expect alpha power.txt "before the power cut"
check "doctor after a power cut" within 420 doctor "$h"

say "same command again (upgrade path)"
game_pod() { root "$h" 'k3s kubectl -n minecraft get pod alpha-0 -o jsonpath="{.metadata.uid} {.status.containerStatuses[*].restartCount}"'; }
before="$(game_pod)"
check "rerun the installer" install_felis "$h" install-2
check "panel answers" panel_up 420
check "the running server was left alone by the rerun" test "$(game_pod)" = "${before:-no pod}"
check "rerun prints no new setup link for an owned install" refused grep 'setup#token=' "$OUT/install-2.log"

say "uninstall, keep the data"
check "uninstall --yes" uninstall_felis "$h" uninstall-1 --yes
check "the panel is gone" refused curl -sk -m 5 -o /dev/null "$FELIS_BASE/"
check "the felis command is gone" on "$h" '! command -v felis'
check "reinstall" install_felis "$h" install-3
check "panel answers" panel_up 420
check "the old Owner password works" signed_in 120
check "the server is back and runs" awake alpha
check "the world is the old one" felis expect alpha power.txt "before the power cut"

say "uninstall with --purge, typing the confirmation"
check "purge" typed "$h" purge "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --purge"
cp "$OUT/last.txt" "$OUT/uninstall-2.log"
tail -n 25 "$OUT/uninstall-2.log"
check "k3s, which held only Felis, is gone" root "$h" '! command -v k3s && ! systemctl is-active k3s'
picture "$h" 2-after
diff "$OUT/picture-$h-1-before.txt" "$OUT/picture-$h-2-after.txt" > "$OUT/leftovers.diff"
say "what the uninstaller left behind"
head -n 120 "$OUT/leftovers.diff"
check "no data, command, unit or listening port of Felis is left" root "$h" '! ls -d /var/lib/felis /var/lib/rancher/k3s /etc/rancher/k3s /etc/systemd/system/k3s* /usr/bin/felis 2>/dev/null | grep . && ! ss -Hltn "sport = :30443 or sport = :25565 or sport = :6443" | grep .'

say "install again on the used machine"
check "install after a purge" install_felis "$h" install-4
check "panel answers" panel_up 420
check "a fresh platform asks for a new Owner" first_run install-4
