# offsite IMAGE1 IMAGE2: copies to a bucket, then the platform moves to another machine.
. "$HERE/cluster.sh"
sudo mkdir -p "$LAB/s3/felis" && sudo chmod -R 777 "$LAB/s3"
docker run -d --name s3 -p "$NET.1:7070:7070" -v "$LAB/s3:/data" docker.io/versity/versitygw:v1.12.0 --access lab-access --secret lab-secret-key posix /data
machine old "$1" 11 5632 3 60G
machine new "$2" 12 5632 3 60G
prepare_host old & prepare_host new & wait

say "the old host"
use_host old
check "install" install_felis old install-old
check "panel" panel_up 300
check "first run" first_run install-old
check "community mode" felis feature mode=community customImages=true allowSubmissions=true
check "an admin" felis mkuser anna admin
check "a player" felis mkuser ben user
check "a server" felis mksrv alpha
check "a server without a backup" felis mksrv never
felis api main POST /api/v1/servers/alpha/wake
check "running" felis wait alpha Running 420
check "marker" felis put alpha marker.txt "from the old host"
conf() { echo "{\"action\":\"offsite-configure\",\"params\":{\"endpoint\":\"http://$NET.1:7070\",\"bucket\":\"felis\",\"region\":\"us-east-1\"},\"secrets\":{\"accessKey\":\"lab-access\",\"secretKey\":\"$1\"${2:+,\"key\":\"$2\"}},\"confirmMaintenance\":false}"; }
check "a wrong secret is refused" refused node_task "$(conf wrong)"
check "configure the bucket" node_task "$(conf lab-secret-key)"
key="$(python3 "$HERE/felis.py" api main POST /api/v1/platform/offsite/key | head -1 | jq -r .key)"
check "the encryption key can be read" test "${#key}" -gt 20
check "stop and back up every world" node_task '{"action":"backup-now","params":{"stop":"true"},"confirmMaintenance":true}'
check "sync" node_task '{"action":"offsite-sync","params":{},"confirmMaintenance":false}'
sleep 90
felis api main GET /api/v1/platform/host | head -1 | jq -c .offsite
find "$LAB/s3/felis" -type f | sed "s#$LAB/s3/##" | head -30
check "nothing readable in the bucket" bash -c "! sudo grep -rlq 'from the old host' '$LAB/s3/felis'"

say "the new host takes over"
use_host new
check "install" install_felis new install-new
check "panel" panel_up 300
check "first run" first_run install-new
check "a wrong encryption key is refused" refused node_task "$(conf lab-secret-key "$(openssl rand -base64 32)")"
check "configure the bucket with the old key" node_task "$(conf lab-secret-key "$key")"
felis api main POST /api/v1/settings/node-control/tasks '{"action":"restore-host","params":{"takeOver":"true","force":"false"},"confirmMaintenance":true}'
sleep 30
login_again() { local end=$((SECONDS + 900)); while ((SECONDS < end)); do python3 "$HERE/felis.py" owner && python3 "$HERE/felis.py" api main GET /api/v1/servers/alpha | grep -q '"name"' && return 0; sleep 6; done; return 1; }
check "the old Owner signs in and sees the server" login_again
felis api main GET /api/v1/settings/node-control | head -1 | jq -r '.tasks[0] | {state, stage, error, log}' 2>/dev/null | tail -40
check "the admin's authenticator works" felis login anna
check "the player's authenticator works" felis login ben
sleep 30
felis api main POST /api/v1/servers/alpha/wake
check "the server runs on the new host" felis wait alpha Running 600
check "its world came along" felis expect alpha marker.txt "from the old host"
check "players see it" ping_mc "$(ip_of new)"
felis api main GET /api/v1/servers/never
check "doctor on the new host" on new 'sudo felis doctor'

say "the old host must stop writing"
use_host old
felis owner
node_task '{"action":"offsite-sync","params":{},"confirmMaintenance":false}'
sleep 60
felis api main GET /api/v1/platform/host | head -1 | jq -c .offsite.status
use_host new
felis owner
check "the new host syncs" node_task '{"action":"offsite-sync","params":{},"confirmMaintenance":false}'
sleep 60
check "without an error" bash -c "python3 '$HERE/felis.py' api main GET /api/v1/platform/host | head -1 | jq -e '.offsite.status.last_error == null or .offsite.status.last_error == \"\"'"
