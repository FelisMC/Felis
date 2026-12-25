# shellcheck shell=bash
# nano IMAGE: Felis-nano by its page, with a real Velocity in front.
h=host1
lock="$LAB/source/tree/deploy/game-stack.lock"
[ -e "$lock" ] || lock="$HERE/../deploy/game-stack.lock"
machine "$h" "$1" 11 4096 3 40G
check "Docker" root "$h" 'curl -fsSL https://get.docker.com | sh && systemctl enable --now docker && docker compose version'

compose() { on "$h" "cd /opt/felis-nano && sudo docker compose $*"; }

say "install by the page"
check "files" on "$h" "sudo mkdir -p /opt/felis-nano/certs && cd /opt/felis-nano && sudo curl -fsSLO $RAW/nano/docker-compose.yml"
db="$(openssl rand -hex 32)" token="$(openssl rand -hex 32)" factor="$(openssl rand -hex 32)"
root "$h" 'umask 077; cat > /opt/felis-nano/.env' <<EOF
FELIS_TAG=dev
FELIS_DB_PASSWORD=$db
FELIS_SERVICE_TOKEN=$token
FELIS_FACTOR_KEY=$factor
EOF
root "$h" 'cat > /opt/felis-nano/felis.toml' <<EOF
[server]
root_domain = "play.test"

[database]
url = "postgres://felis:$db@postgres:5432/felis?sslmode=disable"
EOF
root "$h" 'cd /opt/felis-nano && openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=console.play.test -addext "subjectAltName=DNS:console.play.test,DNS:op.console.play.test" -keyout certs/tls.key -out certs/tls.crt 2>/dev/null'
check "ownership" on "$h" 'cd /opt/felis-nano && sudo chown 65532:65532 felis.toml certs/tls.key && sudo chmod 600 felis.toml certs/tls.key .env'
check "up" compose up -d
sudo tee -a /etc/hosts >/dev/null <<< "$NET.11 console.play.test op.console.play.test"
export FELIS_BASE=https://op.console.play.test:8443 FELIS_USER_BASE=https://console.play.test:8443
check "panel" panel_up 120
compose ps -a
check "setup link" compose exec -u 0 -T felis-nano felis nano setup
cp "$OUT/last.txt" "$OUT/setup.log"
check "the Owner signs in through the link and sets a password" first_run setup
check "a second setup call prints the address" compose exec -u 0 -T felis-nano felis nano setup
cp "$OUT/last.txt" "$OUT/setup-again.log"
check "the address comes without a link" bash -c "grep 'https://op.console.play.test:8443' '$OUT/setup-again.log' && ! grep 'token=' '$OUT/setup-again.log'"
check "the user list" felis api main GET /api/v1/users
check "sources" felis api main GET /api/v1/settings/auth-sources
check "audit" felis api main GET /api/v1/platform/audit
check "there are no server features" felis refusal main GET /api/v1/servers "" 404 not_found
check "a user" felis mkuser ben user
check "restart" compose restart felis-nano
check "panel" panel_up 60
check "the user signs in after a restart" felis login ben

say "a Velocity in front"
velocity="$(sed -n 's/^VELOCITY_JAR_URL=//p' "$lock")"
check "Velocity, Java 25 and the plugin" root "$h" "
  set -e
  mkdir -p /opt/java /opt/velocity/plugins/felis-link
  curl -fsSL --retry 5 https://api.adoptium.net/v3/binary/latest/25/ga/linux/x64/jre/hotspot/normal/eclipse | tar -xz -C /opt/java --strip-components=1
  curl -fsSL --retry 5 -o /opt/velocity/velocity.jar '$velocity'
  docker pull -q ghcr.io/felismc/felis-velocity:dev
  id=\$(docker create ghcr.io/felismc/felis-velocity:dev)
  docker cp \$id:/opt/velocity/plugins/felis-velocity.jar /opt/velocity/plugins/felis-velocity.jar
  docker rm \$id
  /opt/java/bin/java -version"
root "$h" 'umask 077; cat > /opt/velocity/plugins/felis-link/felis-link.properties' <<EOF
mode=nano
api-base-url=http://127.0.0.1:8081
service-token=$token
panel-hostname=console.play.test
admin-hostname=op.console.play.test
panel-port=8443
EOF
root "$h" 'cd /opt/velocity && (nohup /opt/java/bin/java -Xmx512M -Dmojang.sessionserver=http://127.0.0.1:8081/session/minecraft/hasJoined -jar velocity.jar > velocity.log 2>&1 < /dev/null &)'
nano_mode() { root "$h" 'grep -F "Felis-nano: sign-in only" /opt/velocity/velocity.log'; }
check "the plugin runs in nano mode" within 90 nano_mode
check "the proxy answers players" within 30 ping_mc "$(ip_of "$h")"
root "$h" 'tail -n 40 /opt/velocity/velocity.log' > "$OUT/velocity.log"
check "hasJoined of a stranger is refused cleanly" root "$h" 'code="$(curl -s -o /dev/null -w "%{http_code}" "http://127.0.0.1:8081/session/minecraft/hasJoined?username=Nobody&serverId=abc")"; echo "HTTP $code"; [ "$code" = 204 ]'
check "the internal port answers on the machine" root "$h" 'curl -fsS http://127.0.0.1:8081/healthz'
check "the internal port is closed to the network" refused curl -s -m 5 "http://$(ip_of "$h"):8081/healthz"

say "backup, upgrade and restore by the page"
check "dump" on "$h" 'cd /opt/felis-nano && sudo docker compose exec -T postgres pg_dump -U felis -Fc felis > ~/felis-nano-lab.dump'
check "a user after the dump" felis mkuser late user
check "pull" compose pull
check "start again" compose up -d
check "panel after the upgrade" panel_up 120
check "the dump is complete" on "$h" 'cd /opt/felis-nano && sudo docker compose exec -T postgres pg_restore --list < ~/felis-nano-lab.dump > /dev/null'
check "stop Felis-nano" compose stop felis-nano
check "drop the database" compose exec -T postgres dropdb -U felis --force felis
check "create it again" compose exec -T postgres createdb -U felis felis
check "write the dump back" on "$h" 'cd /opt/felis-nano && sudo docker compose exec -T postgres pg_restore -U felis -d felis --exit-on-error < ~/felis-nano-lab.dump'
check "start" compose up -d
check "panel after the restore" panel_up 120
check "the Owner signs in" signed_in 60
user_names() { felis api main GET /api/v1/users | head -1 | jq -r '.. | .username? // empty'; }
user_names > "$OUT/users.txt"
check "the early user is listed" grep -x ben "$OUT/users.txt"
check "the late user is gone" bash -c "[ -s '$OUT/users.txt' ] && ! grep -x late '$OUT/users.txt'"
check "the early user signs in" felis login ben

say "power cut"
sleep 60
power_off "$h"
power_on "$h"
wait_ssh "$h" 300
check "comes back by itself" panel_up 180
dump "$h" power-cut
check "the Owner signs in after the power cut" signed_in 60
check "the user signs in after the power cut" felis login ben

say "uninstall"
check "down -v" compose down -v
check "nothing is left in Docker" root "$h" 'docker ps -a; docker volume ls; [ -z "$(docker ps -aq)" ] && ! docker volume ls | grep felis'
