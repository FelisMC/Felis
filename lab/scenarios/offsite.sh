# shellcheck shell=bash
# offsite IMAGE1 IMAGE2: copies to a bucket, then the platform moves to another machine.
. "$HERE/cluster.sh"
sudo mkdir -p "$LAB/s3/felis" && sudo chmod -R 777 "$LAB/s3"
docker run -d --name s3 -p "$NET.1:7070:7070" -v "$LAB/s3:/data" docker.io/versity/versitygw:v1.12.0 --access lab-access --secret lab-secret-key posix /data
machine old "$1" 11 5632 3 60G
machine new "$2" 12 5632 3 60G
prepare_host old & prepare_host new & wait

# configure SECRET [ENCRYPTION KEY] prints the task that sets the bucket.
configure() { echo "{\"action\":\"offsite-configure\",\"params\":{\"endpoint\":\"http://$NET.1:7070\",\"bucket\":\"felis\",\"region\":\"us-east-1\"},\"secrets\":{\"accessKey\":\"lab-access\",\"secretKey\":\"$1\"${2:+,\"key\":\"$2\"}},\"confirmMaintenance\":false}"; }
offsite_status() { felis api main GET /api/v1/platform/host | head -1 | jq -c .offsite.status; }
# offsite_is FILTER waits for a sync that started after $since and whose status passes the filter.
offsite_is() {
  local status
  status="$(offsite_status)"
  echo "$status"
  jq -e --arg since "$since" ".last_attempt >= \$since and ($1)" <<< "$status" >/dev/null
}
sync_now() {
  since="$(date -u -d '-5 seconds' +%FT%TZ)"
  node_task '{"action":"offsite-sync","params":{},"confirmMaintenance":false}'
}
synced() { sync_now && within 420 offsite_is '(.last_error // "") == "" and .last_success >= $since'; }
readable_objects() { sudo find "$LAB/s3/felis" -type f -exec file {} + | grep -E ': +(POSIX tar|gzip|Zstandard|XZ|PostgreSQL|SQLite)'; }

say "the old host"
use_host old
check "install" install_felis old install-old
check "panel" panel_up 300
check "first run" first_run install-old
check "community mode" felis feature mode=community customImages=true allowSubmissions=true
check "an admin" felis mkuser anna admin
check "a player" felis mkuser ben user
check "a server" felis mksrv alpha
never_idle alpha
check "a server that never ran" felis mksrv never
check "running" awake alpha
check "marker" felis put alpha marker.txt "from the old host"
check "a wrong secret is refused" node_refuses "$(configure wrong)" 'secret|signature|credential|access|403' 120
check "configure the bucket" node_task "$(configure lab-secret-key)"
key="$(felis api main POST /api/v1/platform/offsite/key | head -1 | jq -r .key)"
check "the encryption key can be read" test "${#key}" -gt 20
check "stop and back up every world" node_task '{"action":"backup-now","params":{"all":"true","stop":"true"},"confirmMaintenance":true}' 600
check "the server is stopped" felis wait alpha Stopped 60
world_saved() { backups_of alpha | jq -e 'any(.[]; .status == "present")'; }
check "the backup of its world is listed" within 120 world_saved
check "copy everything to the bucket" synced
find "$LAB/s3/felis" -type f -printf '%P %s\n' | head -n 30
check "the bucket holds objects" bash -c "[ \"\$(sudo find '$LAB/s3/felis' -type f | wc -l)\" -gt 3 ]"
check "no object can be read without the key" refused readable_objects

say "the new host takes over"
use_host new
check "install" install_felis new install-new
check "panel" panel_up 300
check "first run" first_run install-new
check "a wrong encryption key is refused" node_refuses "$(configure lab-secret-key "$(openssl rand -base64 32)")" 'sealed with another key' 120
check "configure the bucket with the old key" node_task "$(configure lab-secret-key "$key")"
check "the rebuild ends well" node_task '{"action":"restore-host","params":{"takeOver":"true","force":"false"},"confirmMaintenance":true}' 1500
cp "$OUT/last.txt" "$OUT/rebuild.txt"
check "the rebuild says which server had no backup" grep 'never: no backup of its present owner was recorded' "$OUT/rebuild.txt"
check "the old Owner signs in" signed_in 300
check "the server is there and stopped" felis wait alpha Stopped 60
check "the server that never ran is there" felis api main GET /api/v1/servers/never/status
check "the admin's authenticator works" felis login anna
check "the player's authenticator works" felis login ben
check "the server runs on the new host" awake alpha 600
check "its world came along" felis expect alpha marker.txt "from the old host"
check "players see it" ping_mc "$(ip_of new)"
check "the server that never ran starts" awake never
check "it stops" stopped never

say "the old host must stop writing"
use_host old
check "the old host still answers" signed_in 300
sync_now
check "the old host notices that another one writes the bucket" within 420 offsite_is '.displaced'
use_host new
check "the new host's Owner" signed_in 60
# hand_over SERVER ACCOUNT takes the name of an account or the role owner.
hand_over() {
  local id
  id="$(felis api main GET /api/v1/users | head -1 | jq -r --arg who "$2" 'first(.users[] | select(.username == $who or .role == $who) | .id)')"
  felis api main POST "/api/v1/servers/$1/assignment" "{\"user_id\":\"$id\",\"allow_over_quota\":true}"
}
check "a server without a backup gets another owner" hand_over never ben
check "the new host copies to the bucket" synced
check "that server goes back to the Owner" hand_over never owner
check "the Owner's file in its world" felis put never marker.txt "only for the Owner"
check "doctor on the new host" within 420 doctor new

say "the new host is rebuilt again"
two_backups() { backups_of alpha | jq -e 'map(select(.status == "present")) | length >= 2'; }
check "a world that only the new host has" felis put alpha marker.txt "from the new host"
check "stop and back up every world there" node_task '{"action":"backup-now","params":{"all":"true","stop":"true"},"confirmMaintenance":true}' 600
check "both backups are listed" within 120 two_backups
check "the second rebuild ends well" node_task '{"action":"restore-host","params":{"takeOver":"false","force":"true"},"confirmMaintenance":true}' 1500
cp "$OUT/last.txt" "$OUT/rebuild2.txt"
check "it removed the world of the server that changed hands" grep 'never: removed the world of its earlier owner' "$OUT/rebuild2.txt"
check "it removed no other world" refused grep 'alpha: removed the world' "$OUT/rebuild2.txt"
check "the Owner signs in again" signed_in 300
check "the world comes from the bucket's backup" felis expect alpha marker.txt "from the old host"
check "the backup made on this host is still listed" within 120 two_backups
check "the server runs again" awake alpha 600
check "the server that changed hands starts" awake never 600
check "its new owner signs in" felis login ben
check "its new owner finds no file of the Owner" felis refusal ben GET "/api/v1/servers/never/file?path=marker.txt" "" 404 .
check "doctor after the second rebuild" within 420 doctor new
