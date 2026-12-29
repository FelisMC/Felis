# shellcheck shell=bash
# upgrade IMAGE: the published release with data in it, then the development snapshot.
h=host1
machine "$h" "$1" 11 6144 4 60G
prepare_host "$h"
on "$h" '! command -v ufw >/dev/null || for rule in "allow 25565/tcp" "allow 30443/tcp" "allow from 10.42.0.0/16" "allow from 10.43.0.0/16"; do sudo ufw $rule; done'
use_host "$h"

game_pod() { root "$h" 'k3s kubectl -n minecraft get pod alpha-0 -o jsonpath="{.metadata.uid} {.status.containerStatuses[*].restartCount}"'; }
sql() { root "$h" "k3s kubectl -n felis exec deploy/felis-postgres -c postgres -- psql -U felis -d felis -Atc \"$1\""; }
rows() { sql "select relname, n_live_tup from pg_stat_user_tables order by 1"; }

# release_user NAME ROLE: the release makes sign-in links for the Owner only, so the token goes into its database.
release_user() {
  local uid token hash
  uid="$(felis api main POST /api/v1/users "{\"username\":\"$1\",\"role\":\"$2\"}" | head -1 | jq -r .id)"
  token="$(openssl rand -hex 32)"
  hash="$(printf %s "$token" | sha256sum | cut -d' ' -f1)"
  sql "insert into setup_tokens (token_hash, user_id, expires_at) values ('$hash', '$uid', now() + interval '10 minutes')" || return 1
  felis enroll "$1" "$token"
}

say "install the latest release"
check "install the release" install_felis "$h" install-1 ""
check "panel answers" panel_up 300
check "it is a release" on "$h" 'sudo felis version | head -1 | grep -E "^felis v[0-9]"'
check "first run" first_run install-1
check "community mode with every feature" felis feature mode=community customImages=true allowSubmissions=true
check "an admin" release_user anna admin
check "a player" release_user ben user
check "a server on the release" felis mksrv alpha
never_idle alpha
check "running" awake alpha
check "marker" felis put alpha marker.txt "made by the release"
check "a backup on the release" within 120 felis api main POST /api/v1/servers/alpha/backup
check "the backup is stored" backed_up alpha manual
old_backup="$(backups_of alpha | jq -r '.[0].id')"
check "progress after the backup" felis put alpha marker.txt "after the backup"
check "a second server that stays stopped" felis mksrv beta
rows > "$OUT/rows-before.txt"
before="$(game_pod)"

say "upgrade to the development snapshot"
check "upgrade" install_felis "$h" install-2 --dev
check "panel answers" panel_up 420
check "the version changed" on "$h" 'sudo felis version | head -1 | grep "^felis dev-"'
check "pods healthy" settled "$h" 420
check "the running server was not stopped by the upgrade" test "$(game_pod)" = "${before:-no pod}"
check "the server runs" felis wait alpha Running 60
check "players see it" ping_mc "$(ip_of "$h")"
check "the Owner still signs in" signed_in 60
check "the admin's authenticator still works" felis login anna
check "the player's authenticator still works" felis login ben
check "features kept" bash -c "python3 '$HERE/felis.py' api main GET /api/v1/settings/features | grep -q '\"mode\":\"community\"'"
check "its files are there" felis expect alpha marker.txt "after the backup"
check "doctor" within 420 doctor "$h"
rows > "$OUT/rows-after.txt"
diff "$OUT/rows-before.txt" "$OUT/rows-after.txt"

say "the data of the release under the snapshot"
check "the server that never ran starts under the new version" awake beta
check "it stops" stopped beta
check "the release's server restarts under the new version" stopped alpha
check "the release's server runs again" awake alpha
check "stop" stopped alpha
check "the release's backup can be restored" felis api main POST /api/v1/servers/alpha/restore-backup "{\"backup_id\":\"$old_backup\"}"
check "the restored world is the one from the backup" within 300 felis expect alpha marker.txt "made by the release"
check "a new backup" felis api main POST /api/v1/servers/alpha/backup
new_backup_there() { [ "$(backups_of alpha | jq '[.[] | select(.reason == "manual" and .status == "present")] | length')" -ge 2 ]; }
check "the old and the new backup are listed" within 300 new_backup_there
check "the restored server runs" awake alpha

say "the wrong channel: the release command on a snapshot install"
check "the release command is refused" refused install_felis "$h" install-3 ""
check "it names the older version and changed nothing" grep -E 'is older; .*Felis was not changed' "$OUT/install-3.log"
check "the panel works after the release command" signed_in 300
check "the snapshot command goes on from there" install_felis "$h" install-4 --dev
check "panel answers" panel_up 420
check "sign-in" signed_in 120
check "the server still runs or starts" awake alpha
check "its world is unchanged" felis expect alpha marker.txt "made by the release"
