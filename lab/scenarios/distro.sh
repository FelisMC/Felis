# distro IMAGE [bare]: a whole life on one system. bare skips the preparation the docs ask for.
image="$1"
h=host1

say "boot $image"
machine "$h" "$image" 11 6144 4 60G
[ "${2:-}" = bare ] || prepare_host "$h"
picture "$h" 1-before
use_host "$h"

say "install with the documented command"
check "install ($image)" install_felis "$h" install-1
if [ "$(grep -c 'setup#token=' "$OUT/install-1.log")" = 0 ]; then
  note "no setup link, stopping here"
  tail -n 40 "$OUT/install-1.log"
  return 0
fi
check "panel answers" panel_up 120
check "sudo felis status" on "$h" 'sudo felis status'
check "sudo felis version" on "$h" 'sudo felis version'
check "all pods healthy within 5 minutes" settled "$h" 300
check "sudo felis doctor" on "$h" 'sudo felis doctor'
check "doctor on a pipe and as an ordinary user" on "$h" 'sudo felis doctor | cat >/dev/null; felis version'
check "first run through the setup link" first_run install-1
check "server list entry before any server exists" ping_mc "$(ip_of "$h")"

say "first server"
check "create a server" felis mksrv alpha
check "start it" felis api main POST /api/v1/servers/alpha/wake
check "running" felis wait alpha Running 420
check "write a marker file" felis put alpha marker.txt "before the reboot"
check "players see it" ping_mc "$(ip_of "$h")"
check "console command" felis api main POST /api/v1/servers/alpha/command '{"command":"setblock 0 200 0 diamond_block"}'
check "save" felis api main POST /api/v1/servers/alpha/command '{"command":"save-all flush"}'
free_line="$(root "$h" 'free -m | sed -n 2,3p | tr -s " " | tr "\n" ";"')"
note "memory with one server: $free_line"

say "clean reboot"
reboot_vm "$h"
check "panel back after a reboot" panel_up 420
check "pods healthy after a reboot" settled "$h" 420
check "server running again after a reboot" felis wait alpha Running 420
check "players see it after a reboot" ping_mc "$(ip_of "$h")"
check "marker survived the reboot" felis expect alpha marker.txt "before the reboot"

say "power cut while the server runs"
check "write another marker" felis put alpha power.txt "before the power cut"
sleep 5
power_off "$h"
power_on "$h"
wait_ssh "$h" 300
check "panel back after a power cut" panel_up 420
check "pods healthy after a power cut" settled "$h" 420
check "server running again after a power cut" felis wait alpha Running 420
check "marker survived the power cut" felis expect alpha power.txt "before the power cut"
check "doctor after a power cut" on "$h" 'sudo felis doctor'

say "same command again (upgrade path)"
check "rerun the installer" install_felis "$h" install-2
check "panel answers" panel_up 420
check "server untouched by the rerun" felis wait alpha Running 60
check "rerun prints no new setup link for an owned install" bash -c "! grep -q 'setup#token=' '$OUT/install-2.log'"

say "uninstall, keep the data"
check "uninstall --yes" on "$h" "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --yes"
cp "$OUT/last.txt" "$OUT/uninstall-1.log"
check "the panel is gone" bash -c "! curl -sk -m 5 -o /dev/null $FELIS_BASE/"
check "the felis command is gone" on "$h" '! command -v felis'
check "reinstall" install_felis "$h" install-3
check "panel answers" panel_up 420
check "the old Owner password works" felis owner
check "the server is back" felis api main GET /api/v1/servers/alpha
felis api main POST /api/v1/servers/alpha/wake
check "it runs" felis wait alpha Running 420
check "the world is the old one" felis expect alpha power.txt "before the power cut"

say "uninstall with --purge, typing the confirmation"
check "purge" typed "$h" purge "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --purge"
cp "$OUT/last.txt" "$OUT/uninstall-2.log"
tail -n 15 "$OUT/uninstall-2.log"
check "k3s is gone" on "$h" '! command -v k3s && ! systemctl is-active k3s'
picture "$h" 2-after
diff "$OUT/picture-$h-1-before.txt" "$OUT/picture-$h-2-after.txt" > "$OUT/leftovers.diff"
say "what the uninstaller left behind"
head -n 120 "$OUT/leftovers.diff"

say "install again on the used machine"
check "install after a purge" install_felis "$h" install-4
check "panel answers" panel_up 420
check "a fresh platform asks for a new Owner" first_run install-4
