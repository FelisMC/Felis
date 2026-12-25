# ops IMAGE: every platform task, the command line, owner recovery and moving the data to another disk.
. "$HERE/cluster.sh"
h=host1
sudo mkdir -p "$LAB/s3/felis" && sudo chmod -R 777 "$LAB/s3"
docker run -d --name s3 -p "$NET.1:7070:7070" -v "$LAB/s3:/data" docker.io/versity/versitygw:v1.12.0 --access lab-access --secret lab-secret-key posix /data
machine "$h" "$1" 11 6144 4 60G 40G
prepare_host "$h"
use_host "$h"
check "install" install_felis "$h" install-1
check "panel answers" panel_up 300
check "first run" first_run install-1
check "community mode with every feature" felis feature mode=community customImages=true allowSubmissions=true
check "an admin" felis mkuser anna admin
check "a server" felis mksrv alpha
felis api main POST /api/v1/servers/alpha/wake
check "running" felis wait alpha Running 420
check "marker" felis put alpha marker.txt "kept"

kube() { root "$h" "k3s kubectl $*"; }
NONE='{}'
task() { node_task "{\"action\":\"$1\",\"params\":${2:-$NONE},\"secrets\":${3:-$NONE},\"confirmMaintenance\":true}"; }
alive() {
  check "$1: panel" panel_up 420
  check "$1: sign-in" felis owner
  check "$1: pods" settled "$h" 420
  check "$1: server" felis wait alpha Running 420
  check "$1: players" ping_mc "$(ip_of "$h")"
}

say "credentials, one kind after the other"
for kind in velocity limbo build ops registry forwarding db; do
  check "rotate $kind" task rotate-token "{\"kind\":\"$kind\"}"
  alive "after $kind"
done
check "an unknown kind is refused" refused task rotate-token '{"kind":"nonsense"}'

say "database backup, check, restore"
check "a user from before the backup" felis mkuser before user
check "back up now" task db-backup
bundle="$(root "$h" 'ls -t /var/lib/rancher/k3s/storage/*_felis_felis-backups/ | grep -m1 "manual.tar$"')"
note "bundle ${bundle:-none}"
check "verify it" task db-verify "{\"bundle\":\"$bundle\"}"
check "a user from after the backup" felis mkuser after user
felis api main POST /api/v1/settings/node-control/tasks "{\"action\":\"db-restore\",\"params\":{\"bundle\":\"$bundle\"},\"confirmMaintenance\":true}"
sleep 60
back() { local end=$((SECONDS + 600)); while ((SECONDS < end)); do python3 "$HERE/felis.py" owner && return 0; sleep 5; done; return 1; }
check "sign-in after the restore" back
sleep 20
alive "after the restore"
check "the user from before is there" bash -c "python3 '$HERE/felis.py' api main GET '/api/v1/users' | grep -q '\"before\"'"
check "the user from after is gone" bash -c "! python3 '$HERE/felis.py' api main GET '/api/v1/users' | grep -q '\"after\"'"
check "a second restore, to undo the first" bash -c true
undo="$(root "$h" 'ls -t /var/lib/rancher/k3s/storage/*_felis_felis-backups/ | grep -m1 "pre-restore.tar$"')"
felis api main POST /api/v1/settings/node-control/tasks "{\"action\":\"db-restore\",\"params\":{\"bundle\":\"$undo\"},\"confirmMaintenance\":true}"
sleep 60
check "sign-in after the undo" back
check "the user from after is back" bash -c "python3 '$HERE/felis.py' api main GET '/api/v1/users' | grep -q '\"after\"'"
latest="$(root "$h" 'ls -t /var/lib/rancher/k3s/storage/*_felis_felis-backups/ | grep -m1 "\.tar$"')"
check "the newest bundle cannot be deleted" refused task db-delete "{\"bundle\":\"$latest\"}"
check "an older one can" task db-delete "{\"bundle\":\"$bundle\"}"

say "host settings"
check "proxy memory and backup plan" task host-settings '{"velocityXmx":"768M","dbBackupTime":"04:30","dbBackupKeep":"5"}'
alive "after the settings"
check "the proxy has the memory" bash -c "ssh -i $LAB/key -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR root@$(ip_of $h) 'k3s kubectl -n felis get deploy felis-velocity -o yaml' | grep -q 768M"
check "nonsense memory is refused" refused task host-settings '{"velocityXmx":"99999G"}'
check "a rerun of the installer keeps them" install_felis "$h" install-2
check "still 768M" bash -c "ssh -i $LAB/key -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR root@$(ip_of $h) 'k3s kubectl -n felis get deploy felis-velocity -o yaml' | grep -q 768M"
check "still 04:30" bash -c "ssh -i $LAB/key -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR root@$(ip_of $h) 'k3s kubectl -n felis get cronjob felis-db-backup -o jsonpath={.spec.schedule}' | grep -q '^30 4 '"
alive "after the rerun"

say "uploads in a bucket"
check "a wrong secret is refused" refused task storage-configure "{\"mode\":\"s3\",\"endpoint\":\"http://$NET.1:7070\",\"bucket\":\"felis\",\"region\":\"us-east-1\"}" '{"accessKey":"lab-access","secretKey":"wrong"}'
check "a missing bucket is refused" refused task storage-configure "{\"mode\":\"s3\",\"endpoint\":\"http://$NET.1:7070\",\"bucket\":\"nothere\",\"region\":\"us-east-1\"}" '{"accessKey":"lab-access","secretKey":"lab-secret-key"}'
check "the bucket" task storage-configure "{\"mode\":\"s3\",\"endpoint\":\"http://$NET.1:7070\",\"bucket\":\"felis\",\"region\":\"us-east-1\"}" '{"accessKey":"lab-access","secretKey":"lab-secret-key"}'
alive "after the bucket"
check "back to the disk" task storage-configure '{"mode":"local"}'
alive "back on the disk"

say "worlds, bundle, doctor, convergence"
check "back up every world while running" task backup-now
check "one backup exists" bash -c "python3 '$HERE/felis.py' api main GET /api/v1/servers/alpha/backups | grep -q '\"id\"'"
check "support bundle" task support-bundle '{"serverLogs":"true"}'
check "doctor task" task doctor
check "converge" task converge
alive "after converge"
on "$h" 'sudo felis support-bundle --help; sudo felis backup-now --help; sudo felis --help' | head -80

say "update from the panel"
commit="$(curl -fsSL https://api.github.com/repos/FelisMC/Felis/commits/main | jq -r .sha)"
felis api main POST /api/v1/settings/node-control/tasks "{\"action\":\"update\",\"params\":{\"commit\":\"$commit\",\"now\":\"true\"},\"confirmMaintenance\":true}"
sleep 90
check "sign-in after the update" back
felis api main GET /api/v1/settings/node-control | head -1 | jq -c '.tasks[0] | {action, state, error}'
alive "after the update"

say "roll back a revision"
root "$h" 'KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm history felis -n felis' | tail -6
prev="$(root "$h" 'KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm history felis -n felis -o json' | jq -r '.[-2].revision')"
check "helm rollback" on "$h" "sudo KUBECONFIG=/etc/rancher/k3s/k3s.yaml helm rollback felis $prev -n felis"
alive "after the rollback"

say "both modes"
felis api main POST /api/v1/servers/alpha/stop
check "team mode" felis feature mode=team
check "a plain user is shut out in team mode" refused felis login before
check "the admin still gets in" felis login anna
check "community mode again" felis feature mode=community
check "the plain user is back" felis login before
felis api main POST /api/v1/servers/alpha/wake
check "server" felis wait alpha Running 420

say "owner recovery on the host"
cat > "$LAB/break.exp" <<'EOF'
set timeout 120
spawn ssh -tt -i $env(LAB)/key -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR tester@$env(IP) "TERM=xterm sudo felis break-glass"
expect "Provision"
sleep 1
send "\r"
expect "Admin username"
sleep 1
send "owner\r"
sleep 4
send "OVERRIDE\r"
expect "Owner username"
sleep 1
send "\r"
sleep 1
send "\r"
sleep 6
send "\r"
sleep 3
send "\033"
sleep 2
send "\033"
sleep 2
send "q"
expect eof
EOF
sudo apt-get install -yq expect >/dev/null
LAB="$LAB" IP="$(ip_of "$h")" timeout 200 expect "$LAB/break.exp" > "$OUT/break-glass.txt" 2>&1
link="$(tr -d '\r' < "$OUT/break-glass.txt" | grep -oE 'setup#token=[A-Za-z0-9_-]+' | tail -1)"
check "break-glass prints a sign-in link" test -n "$link"
check "the old password no longer works" refused felis owner
check "the link signs the Owner in and sets a new password" felis setup "${link#setup#token=}"
check "a used link is refused" refused felis setup "${link#setup#token=}"

say "move the data to another disk by the docs"
felis api main POST /api/v1/servers/alpha/stop
check "stopped" felis wait alpha Stopped 180
disk="$(root "$h" "lsblk -dnbo NAME,SIZE | awk '\$2 == 42949672960 {print \$1}'")"
note "second disk $disk"
on "$h" 'command -v dnf >/dev/null && sudo dnf install -y -q xfsprogs rsync || sudo apt-get install -yq xfsprogs rsync' >/dev/null
check "the documented steps" on "$h" "set -e
sudo mkfs.xfs /dev/$disk
U=\$(sudo blkid -s UUID -o value /dev/$disk)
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
check "panel after the move" panel_up 600
check "sign-in after the move" back
kube "-n felis patch cronjob felis-watchdog -p '{\"spec\":{\"suspend\":false}}'"
felis api main POST /api/v1/servers/alpha/wake
alive "after the move"
check "the world moved along" felis expect alpha marker.txt "kept"
reboot_vm "$h"
alive "after a reboot on the new disk"
check "installer on the moved data" install_felis "$h" install-3
alive "after the installer"

say "uninstall, k3s included, with the data on its own disk"
check "uninstall --remove-k3s --yes" on "$h" "curl -fsSL $RAW/uninstall.sh | sudo bash -s -- --remove-k3s --yes"
tail -n 20 "$OUT/last.txt"
root "$h" 'df -h / /var/lib/rancher/k3s; ls -la /var/lib/felis/retained/* | head; du -sh /var/lib/felis/retained'
