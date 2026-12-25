# upgrade IMAGE: the published release with data in it, then the current snapshot.
image="$1"
h=host1
machine "$h" "$image" 11 6144 4 60G
prepare_host "$h"
use_host "$h"

say "install the latest release"
check "install the release" install_felis "$h" install-1 ""
check "panel answers" panel_up 300
on "$h" 'sudo felis version'
check "first run" first_run install-1
felis api main GET /api/v1/settings/features
check "community mode with every feature" felis feature mode=community customImages=true allowSubmissions=true
check "an admin" felis mkuser anna admin
check "a player" felis mkuser ben user
check "a server on the release" felis mksrv alpha
felis api main POST /api/v1/servers/alpha/wake
check "running" felis wait alpha Running 420
check "marker" felis put alpha marker.txt "made by the release"
check "a second server that stays stopped" felis mksrv beta
root "$h" 'k3s kubectl -n felis exec deploy/felis-postgres -c postgres -- psql -U felis -d felis -Atc "select relname, n_live_tup from pg_stat_user_tables order by 1"' > "$OUT/rows-before.txt"

say "upgrade to the current snapshot"
check "upgrade" install_felis "$h" install-2 --dev
tail -n 30 "$OUT/install-2.log"
check "panel answers" panel_up 420
check "version changed" on "$h" 'sudo felis version | grep dev-'
check "pods healthy" settled "$h" 420
check "sudo felis doctor" on "$h" 'sudo felis doctor'
check "the Owner still signs in" felis owner
check "the admin's authenticator still works" felis login anna
check "the player's authenticator still works" felis login ben
check "features kept" bash -c "python3 '$HERE/felis.py' api main GET /api/v1/settings/features | grep -q '\"mode\":\"community\"'"
check "the server is running or comes back" felis wait alpha Running 420
check "its files are there" felis expect alpha marker.txt "made by the release"
check "players see it" ping_mc "$(ip_of "$h")"
felis api main POST /api/v1/servers/beta/wake
check "the server that never ran starts under the new version" felis wait beta Running 420
felis api main POST /api/v1/servers/beta/stop
felis api main POST /api/v1/servers/alpha/stop
check "stop" felis wait alpha Stopped 180
check "backup of a server from the release" felis api main POST /api/v1/servers/alpha/backup
sleep 60
felis api main GET /api/v1/servers/alpha/backups
root "$h" 'k3s kubectl -n felis exec deploy/felis-postgres -c postgres -- psql -U felis -d felis -Atc "select relname, n_live_tup from pg_stat_user_tables order by 1"' > "$OUT/rows-after.txt"
diff "$OUT/rows-before.txt" "$OUT/rows-after.txt"

say "the wrong channel: the release command on a snapshot install"
install_felis "$h" install-3 ""
note "release command on a snapshot install ended with $?"
on "$h" 'sudo felis version; sudo felis status'
panel_up 60 && note "panel still answers" || note "panel is DOWN after the release command"
check "the snapshot command repairs it" install_felis "$h" install-4 --dev
check "panel answers" panel_up 420
check "data still there" felis api main GET /api/v1/servers/alpha
