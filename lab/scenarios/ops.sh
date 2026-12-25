# shellcheck shell=bash
# ops IMAGE PART: platform tasks and work on the host; PART is credentials, database, platform or disk.
. "$HERE/cluster.sh"
part="${2:-}"
h=host1
NONE='{}'
MARKER="written before the work on the host"

case "$part" in
  credentials|database|platform) machine "$h" "$1" 11 6144 4 60G ;;
  disk) machine "$h" "$1" 11 6144 4 60G 40G ;;
  *) echo "ops needs a part: credentials, database, platform or disk"; exit 2 ;;
esac
prepare_host "$h"
use_host "$h"
check "install" install_felis "$h" install-1
check "panel answers" panel_up 300
check "first run" first_run install-1
check "community mode" felis feature mode=community
check "an admin with an authenticator" felis mkuser anna admin
check "a server" felis mksrv alpha
never_idle alpha
check "it runs" awake alpha
check "write a marker file" felis put alpha marker.txt "$MARKER"

# body ACTION [PARAMS] prints a platform task.
body() { printf '{"action":"%s","params":%s,"secrets":{},"confirmMaintenance":true}' "$1" "${2:-$NONE}"; }

# alive WHEN looks at the panel, the workloads, the running server and the players' entry.
alive() {
  check "$1: the Owner signs in" signed_in 420
  check "$1: every workload is ready" settled "$h" 420
  check "$1: the server runs" felis wait alpha Running 420
  check "$1: players get an answer" ping_mc "$(ip_of "$h")"
}

game_pod() { root "$h" 'k3s kubectl -n minecraft get pod alpha-0 -o jsonpath="{.metadata.uid} {.status.containerStatuses[*].restartCount}"'; }

host_view() { felis api main GET /api/v1/platform/host | head -1; }

# in_view FILTER passes when the host page of the panel satisfies the jq filter.
in_view() {
  local view
  view="$(host_view)"
  jq -c '{settings, databaseBackups}' <<< "$view"
  jq -e "$1" <<< "$view" >/dev/null
}

# copies_of SECRET prints a hash of the Secret for each namespace that holds it.
copies_of() {
  local space data
  root "$h" 'k3s kubectl get secrets -A -o json' |
    jq -r --arg name "$1" '.items[] | select(.metadata.name == $name) | "\(.metadata.namespace) \(.data | tojson | @base64)"' |
    while read -r space data; do
      echo "$space $(sha256sum <<< "$data" | cut -c1-16)"
    done
}

# replaced SECRET BEFORE wants the same copies as before, every one with a new value.
replaced() {
  local now
  now="$(copies_of "$1")"
  printf 'before:\n%s\nnow:\n%s\n' "$2" "$now"
  [ -n "$2" ] && [ "$(cut -d' ' -f1 <<< "$now")" = "$(cut -d' ' -f1 <<< "$2")" ] && ! grep -xF "$2" <<< "$now"
}

credentials() {
  local pair kind secret before all=()
  for pair in velocity:felis-service-token limbo:felis-limbo-token build:felis-build-token ops:felis-ops-token \
    registry:felis-registry-auth forwarding:felis-forwarding-secret db:felis-db-password; do
    kind="${pair%%:*}" secret="${pair#*:}"
    say "rotate $kind"
    before="$(copies_of "$secret")"
    check "rotate $kind" node_task "$(body rotate-token "{\"kind\":\"$kind\"}")"
    [ "$kind" = forwarding ] || check "after $kind: the panel restarts and the Owner signs in" api_back "$h"
    check "after $kind: every copy of $secret is new" replaced "$secret" "$before"
    alive "after $kind"
    all+=("$secret")
  done
  check "an unknown kind is refused with the known ones" node_refuses "$(body rotate-token '{"kind":"nonsense"}')" 'velocity|forwarding'
  check "the admin's authenticator works with the new credentials" felis login anna
  check "the console works with the new credentials" felis api main POST /api/v1/servers/alpha/command '{"command":"list"}'
  check "a backup works with the new credentials" felis api main POST /api/v1/servers/alpha/backup
  check "the backup is listed" within 180 world_saved
  check "doctor" doctor "$h"

  say "the installer keeps the rotated credentials"
  before="$(for secret in "${all[@]}"; do copies_of "$secret"; done)"
  check "rerun the installer" install_felis "$h" install-2
  check "panel answers" panel_up 420
  check "all credentials are the rotated ones" test "$(for secret in "${all[@]}"; do copies_of "$secret"; done)" = "${before:-none}"
  alive "after the rerun"
  check "the world is whole" felis expect alpha marker.txt "$MARKER"
}

world_saved() { backups_of alpha | jq -e 'any(.[]; .status == "present")'; }

# bundle [LABEL] prints the newest database backup on the host.
bundle() { root "$h" "ls /var/lib/rancher/k3s/storage/*_felis_felis-backups/ | grep '${1:-}\.tar\$' | sort | tail -n 1"; }

accounts() { felis api main GET /api/v1/users | head -1 | jq -r '.users[].username'; }

# accounts_have PRESENT [ABSENT]
accounts_have() {
  local all
  all="$(accounts)"
  echo "$all"
  grep -qx "$1" <<< "$all" && { [ -z "${2:-}" ] || ! grep -qx "$2" <<< "$all"; }
}

# shut_out NAME wants the sign-in refused because the panel is for staff only.
shut_out() {
  local answer
  answer="$(felis login "$1" 2>&1)" && return 1
  echo "$answer"
  grep -q team_mode_staff_only <<< "$answer"
}

# break_glass takes the documented path through the emergency console and types what a person types.
break_glass() {
  LAB="$LAB" IP="$(ip_of "$h")" timeout 200 expect -f - <<'EOF'
set timeout 60
spawn ssh -tt -i $env(LAB)/key -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR tester@$env(IP) "TERM=xterm sudo felis break-glass"
expect "Provision"
sleep 1
send "\r"
expect "Admin username"
sleep 1
send "owner\r"
expect "Root override"
sleep 2
send "OVERRIDE\r"
expect "Owner username"
sleep 1
send "\r"
expect "Owner email"
sleep 1
send "\r"
expect "setup URL"
sleep 2
send "\r"
expect eof
EOF
}

audited() { on "$h" 'sudo felis db audit-export' | jq -c 'select(.source == "break-glass") | {created_at, actor, action}' | grep .; }

database() {
  local manual undo newest pod link
  say "back up, check and restore the database"
  check "a user from before the backup" felis mkuser before user
  check "back up now" node_task "$(body db-backup)"
  manual="$(bundle manual)"
  check "the backup lies on the host" test -n "$manual"
  check "the panel lists it" in_view "any(.databaseBackups[]; .name == \"$manual\")"
  check "it passes the check" node_task "$(body db-verify "{\"bundle\":\"$manual\"}")"
  check "a user from after the backup" felis mkuser after user
  pod="$(game_pod)"
  check "restore it" node_task "$(body db-restore "{\"bundle\":\"$manual\"}")" 900
  alive "after the restore"
  check "the user from before is there and the one from after is gone" accounts_have before after
  check "the running server was left alone" test "$(game_pod)" = "${pod:-none}"
  check "the admin's authenticator still works" felis login anna

  say "undo the restore"
  undo="$(bundle pre-restore)"
  check "the state before the restore was kept" test -n "$undo"
  check "restore that one" node_task "$(body db-restore "{\"bundle\":\"$undo\"}")" 900
  alive "after the undo"
  check "the user from after is back" accounts_have after
  check "the world is whole" felis expect alpha marker.txt "$MARKER"

  say "delete backups"
  newest="$(bundle)"
  check "the newest backup cannot be deleted" node_refuses "$(body db-delete "{\"bundle\":\"$newest\"}")" 'latest restore point'
  check "it is still there" test "$(bundle)" = "${newest:-none}"
  check "an older one can be deleted" node_task "$(body db-delete "{\"bundle\":\"$manual\"}")"
  check "it is gone from the host" test "$(bundle manual)" != "$manual"
  check "it is gone from the panel" in_view "any(.databaseBackups[]; .name == \"$newest\") and all(.databaseBackups[]; .name != \"$manual\")"
  check "doctor" doctor "$h"

  say "both modes"
  check "stop the server" stopped alpha
  check "team mode" felis feature mode=team
  check "a plain user is shut out in team mode" shut_out before
  check "the admin still gets in" felis login anna
  check "community mode again" felis feature mode=community
  check "the plain user is back" felis login before
  check "the server starts again" awake alpha

  say "the Owner lost every way to sign in"
  sudo apt-get install -yq expect >/dev/null
  break_glass > "$OUT/break-glass.txt" 2>&1
  link="$(tr -d '\r' < "$OUT/break-glass.txt" | grep -oE 'setup#token=[A-Za-z0-9_-]+' | tail -1)"
  link="${link#setup#token=}"
  check "break-glass prints a sign-in link" test -n "$link"
  check "the old password no longer works" felis refusal main POST /api/v1/auth/password/login '{"email":"owner","password":"Tr0ub4dor&Horse#2026"}' 403 password_login_disabled
  check "the Owner's old session is over" felis refusal main GET /api/v1/users "" 401 .
  check "the link signs the Owner in, who sets a new password" felis setup "$link"
  check "the used link is refused" felis refusal anna POST /api/v1/auth/setup/redeem "{\"token\":\"$link\"}" 400 setup_token_invalid
  check "the exported audit log names the run" audited
  check "the platform is as before" felis wait alpha Running 60
}

# proxy_has HEAP looks at the running proxy process.
proxy_has() {
  root "$h" "k3s kubectl -n felis exec deploy/felis-velocity -- sh -c 'cat /proc/[0-9]*/cmdline 2>/dev/null; true'" | tr '\0' '\n' | grep -x -- "-Xmx$1"
}

login_ready() { root "$h" 'k3s kubectl -n minecraft get pod login-0 -o jsonpath="{.status.phase} {.status.containerStatuses[*].ready}"' | grep -E '^Running true( true)*$'; }

backup_schedule() { root "$h" 'k3s kubectl -n felis get cronjob felis-db-backup -o jsonpath="{.spec.schedule}"'; }

settings_hold() {
  check "$1: the proxy runs with 768M" within 180 proxy_has 768M
  check "$1: the database backup runs at 04:30" test "$(backup_schedule)" = "30 4 * * *"
  check "$1: the panel shows the settings" within 60 in_view '.settings == {"dbBackupTime": "04:30", "dbBackupKeep": 5, "velocityXmx": "768M"}'
}

# bundle_is_clean ID downloads the support bundle of the task and looks for the platform's own credentials in it.
bundle_is_clean() {
  local dir="$LAB/bundle"
  rm -rf "$dir" && mkdir -p "$dir/files"
  curl -sfk -b "$HUNT_ROOT/jars/main.jar" -o "$dir/bundle.tar.gz" "$FELIS_BASE/api/v1/settings/node-control/tasks/$1/artifact" || { echo "no download"; return 1; }
  tar -xzf "$dir/bundle.tar.gz" -C "$dir/files" || return 1
  find "$dir/files" -name MANIFEST.txt | grep . || return 1
  root "$h" 'k3s kubectl -n felis get secrets -o json' |
    jq -r '.items[] | select(.type != "helm.sh/release.v1") | .data[]? | @base64d | select(test("^[A-Za-z0-9+/=_-]{24,}$"))' | sort -u > "$dir/credentials"
  [ -s "$dir/credentials" ] || { echo "no credentials to look for"; return 1; }
  echo "looking for $(wc -l < "$dir/credentials") credentials"
  ! grep -rlF -f "$dir/credentials" "$dir/files"
}

platform() {
  local id revision
  say "host settings"
  check "proxy memory and the backup plan" node_task "$(body host-settings '{"velocityXmx":"768M","dbBackupTime":"04:30","dbBackupKeep":"5"}')"
  settings_hold "after saving"
  alive "after saving"
  check "too much memory is refused with the limits" node_refuses "$(body host-settings '{"velocityXmx":"99999G"}')" '256M to 4G'
  check "a time that does not exist is refused" node_refuses "$(body host-settings '{"dbBackupTime":"25:00"}')" 'HH:MM'
  settings_hold "after the refusals"

  say "an update by the documented command keeps them"
  check "rerun the installer" install_felis "$h" install-2
  check "panel answers" panel_up 420
  alive "after the rerun"
  settings_hold "after the rerun"

  say "worlds, support bundle, doctor, convergence"
  check "back up every world while they run" node_task "$(body backup-now '{"all":"true"}')" 600
  check "the backup is listed" within 60 world_saved
  check "the server kept running" felis wait alpha Running 10
  check "collect a support bundle" node_task "$(body support-bundle '{"serverLogs":"true"}')" 420
  id="$(grep -oE '"id":"k8s-[0-9a-f]+"' "$OUT/last.txt" | tail -1 | cut -d'"' -f4)"
  check "the bundle downloads and holds none of the platform's credentials" bundle_is_clean "$id"
  check "doctor from the panel" node_task "$(body doctor)"
  check "the login space is removed by hand" root "$h" 'k3s kubectl -n minecraft delete minecraftserver login --wait=true --timeout=120s'
  check "converge from the panel" node_task "$(body converge)" 420
  alive "after converge"
  check "converge brought the login space back" within 300 login_ready
  check "the same on the command line" on "$h" 'sudo felis converge'

  say "roll back a revision by the docs"
  on "$h" 'sudo KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm history felis -n felis' | tail -6
  revision="$(root "$h" 'KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm history felis -n felis -o json' | jq -r '.[-2].revision')"
  check "helm rollback" on "$h" "sudo KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm rollback felis $revision -n felis"
  check "sudo felis status" on "$h" 'sudo felis status'
  alive "after the rollback"
  check "save the backup plan again, as the documentation says" node_task "$(body host-settings '{"velocityXmx":"768M","dbBackupTime":"04:30","dbBackupKeep":"5"}')"
  settings_hold "after the rollback"
  check "the installer returns to the new version" install_felis "$h" install-3
  check "panel answers" panel_up 420
  alive "after the return"
  settings_hold "after the return"
  check "the world is whole" felis expect alpha marker.txt "$MARKER"
  check "doctor" doctor "$h"
}

disk() {
  local extra
  say "move the data to another disk by the docs"
  check "back up the world first" felis api main POST /api/v1/servers/alpha/backup
  check "the backup is listed" within 180 world_saved
  extra="$(root "$h" "lsblk -dnbo NAME,SIZE | awk '\$2 == 42949672960 {print \$1}'")"
  check "lab: the second disk is there" test -n "$extra"
  check "xfsprogs and rsync" on "$h" 'if command -v dnf; then sudo dnf install -y -q xfsprogs rsync; else sudo apt-get install -yq xfsprogs rsync; fi'
  check "stop the server" stopped alpha
  check "the documented steps" on "$h" "set -e
sudo mkfs.xfs /dev/$extra
U=\$(sudo blkid -s UUID -o value /dev/$extra)
sudo k3s kubectl -n felis patch cronjob felis-watchdog -p '{\"spec\":{\"suspend\":true}}'
sudo systemctl stop k3s
sudo /usr/local/bin/k3s-killall.sh
sudo mkdir -p /mnt/felis-data
sudo mount UUID=\$U /mnt/felis-data
sudo rsync -aHAX --numeric-ids /var/lib/rancher/k3s/ /mnt/felis-data/
sudo umount /mnt/felis-data
sudo mv /var/lib/rancher/k3s /var/lib/rancher/k3s.old
sudo mkdir /var/lib/rancher/k3s
echo \"UUID=\$U /var/lib/rancher/k3s xfs defaults,nofail 0 0\" | sudo tee -a /etc/fstab
sudo mkdir -p /etc/systemd/system/k3s.service.d
printf '[Unit]\nRequiresMountsFor=/var/lib/rancher/k3s\n' | sudo tee /etc/systemd/system/k3s.service.d/data-disk.conf
sudo systemctl daemon-reload
sudo mount /var/lib/rancher/k3s
sudo systemctl start k3s
findmnt /var/lib/rancher/k3s"
  check "the panel is back" panel_up 600
  check "sudo felis status" on "$h" 'sudo felis status'
  check "alerts on again" on "$h" "sudo k3s kubectl -n felis patch cronjob felis-watchdog -p '{\"spec\":{\"suspend\":false}}'"
  check "the Owner signs in" signed_in 300
  check "the server starts from the new disk" awake alpha
  alive "after the move"
  check "the world moved along" felis expect alpha marker.txt "$MARKER"
  check "the backup moved along" world_saved

  say "a reboot on the new disk"
  reboot_vm "$h"
  check "the panel is back" panel_up 420
  alive "after a reboot"
  check "delete the old copy" on "$h" 'sudo rm -rf /var/lib/rancher/k3s.old'

  say "the machine starts without the disk"
  power_off "$h"
  sudo mv "$LAB/$h.extra.qcow2" "$LAB/aside.qcow2"
  power_on "$h"
  wait_ssh "$h" 420
  check "k3s does not start without its disk" within 240 root "$h" 'journalctl -b --no-pager | grep -E "Dependency failed for .*(k3s|Lightweight Kubernetes)"'
  check "no empty platform was created" root "$h" '! systemctl is-active k3s && [ -z "$(ls -A /var/lib/rancher/k3s)" ]'
  power_off "$h"
  sudo mv "$LAB/aside.qcow2" "$LAB/$h.extra.qcow2"
  power_on "$h"
  wait_ssh "$h" 300
  check "the panel is back with the disk" panel_up 420
  alive "with the disk"
  check "the world is whole" felis expect alpha marker.txt "$MARKER"

  say "update and uninstall with the data on its own disk"
  check "rerun the installer" install_felis "$h" install-2
  check "panel answers" panel_up 420
  alive "after the rerun"
  check "uninstall --remove-k3s --yes" uninstall_felis "$h" uninstall "--remove-k3s --yes"
  check "k3s is gone" root "$h" '! command -v k3s && ! systemctl is-active k3s'
  check "the world is kept for copying by hand" root "$h" 'find /var/lib/felis/retained -name marker.txt | grep .'
  root "$h" 'df -h / /var/lib/rancher/k3s; ls -la /var/lib/felis/retained; du -sh /var/lib/felis/retained'
  check "install again" install_felis "$h" install-3
  check "panel answers" panel_up 420
  check "the new platform is empty and asks for an Owner" first_run install-3
  check "the kept world is still there" root "$h" 'find /var/lib/felis/retained -name marker.txt | grep .'
}

"$part"
