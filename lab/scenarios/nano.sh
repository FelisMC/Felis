# nano IMAGE: Felis-nano by its page, with a real Velocity in front.
h=host1
machine "$h" "$1" 11 4096 3 40G
root "$h" 'curl -fsSL https://get.docker.com | sh >/dev/null 2>&1; command -v dnf >/dev/null && systemctl enable --now docker; docker compose version'

say "install by the page"
check "files" on "$h" 'sudo mkdir -p /opt/felis-nano/certs && cd /opt/felis-nano && sudo curl -fsSLO https://raw.githubusercontent.com/FelisMC/Felis/main/deploy/nano/docker-compose.yml'
db="$(openssl rand -hex 32)" token="$(openssl rand -hex 32)" factor="$(openssl rand -hex 32)"
root "$h" 'umask 077; cat > /opt/felis-nano/.env' <<EOF
FELIS_TAG=${NANO_TAG:-dev}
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
check "up" on "$h" 'cd /opt/felis-nano && sudo docker compose up -d'
sleep 15
on "$h" 'cd /opt/felis-nano && sudo docker compose ps -a && sudo docker compose logs --tail 30 felis-nano'
sudo tee -a /etc/hosts >/dev/null <<< "$NET.11 console.play.test op.console.play.test"
export FELIS_BASE=https://op.console.play.test:8443
check "panel" panel_up 120
check "setup link" on "$h" 'cd /opt/felis-nano && sudo docker compose exec -u 0 -T felis-nano felis nano setup'
cat "$OUT/last.txt"
tok="$(grep -oE 'setup#token=[A-Za-z0-9_-]+' "$OUT/last.txt" | tail -1)"
check "the Owner signs in through the link and sets a password" felis setup "${tok#setup#token=}"
felis api main GET /api/v1/me | head -c 600
check "a second setup call only prints the address" on "$h" 'cd /opt/felis-nano && ! sudo docker compose exec -u 0 -T felis-nano felis nano setup | grep -q token='
check "the user list" felis api main GET /api/v1/users
check "sources" felis api main GET /api/v1/settings/auth-sources
check "audit" felis api main GET /api/v1/platform/audit
check "server features answer cleanly" refused felis api main GET /api/v1/servers
check "a user" felis mkuser ben user
check "restart keeps everything" on "$h" 'cd /opt/felis-nano && sudo docker compose restart felis-nano'
panel_up 60
check "the user signs in after a restart" felis login ben

say "a Velocity in front"
root "$h" 'command -v dnf >/dev/null && dnf install -y -q java-21-openjdk-headless jq || { apt-get update -q; apt-get install -yq openjdk-21-jre-headless jq || apt-get install -yq default-jre-headless jq; }' >/dev/null
root "$h" 'mkdir -p /opt/velocity/plugins/felis-link && cd /opt/velocity
v=$(curl -fsSL -H "User-Agent: lab" https://fill.papermc.io/v3/projects/velocity/versions | jq -r ".versions[0].version.id")
url=$(curl -fsSL -H "User-Agent: lab" "https://fill.papermc.io/v3/projects/velocity/versions/$v/builds/latest" | jq -r ".downloads[\"server:default\"].url")
curl -fsSL -H "User-Agent: lab" -o velocity.jar "$url"; echo "velocity $v"; java -version 2>&1 | head -1
docker pull -q ghcr.io/felismc/felis-velocity:dev
id=$(docker create ghcr.io/felismc/felis-velocity:dev); docker export "$id" | tar -t | grep -i "felis.*\.jar"; p=$(docker export "$id" | tar -t | grep -iE "felis-velocity[^/]*\.jar|felis-link[^/]*\.jar" | head -1); docker cp "$id:/$p" plugins/felis-velocity.jar; docker rm "$id" >/dev/null; ls -la plugins'
root "$h" 'umask 077; cat > /opt/velocity/plugins/felis-link/felis-link.properties' <<EOF
mode=nano
api-base-url=http://127.0.0.1:8081
service-token=$token
panel-hostname=console.play.test
admin-hostname=op.console.play.test
panel-port=8443
EOF
root "$h" 'cd /opt/velocity && (nohup java -Xmx512M -Dmojang.sessionserver=http://127.0.0.1:8081/session/minecraft/hasJoined -jar velocity.jar > velocity.log 2>&1 < /dev/null &); sleep 35; cat velocity.log | tail -40'
check "the plugin runs in nano mode" root "$h" 'grep -q "Felis-nano: sign-in only" /opt/velocity/velocity.log'
check "the proxy answers players" ping_mc "$(ip_of "$h")" 25565
check "hasJoined of a stranger is refused cleanly" root "$h" '[ "$(curl -s -o /dev/null -w "%{http_code}" "http://127.0.0.1:8081/session/minecraft/hasJoined?username=Nobody&serverId=abc")" = 204 ]'
check "the internal port is closed to the network" refused curl -s -m 5 "http://$(ip_of "$h"):8081/healthz"

say "backup, change, restore by the page"
check "dump" on "$h" "cd /opt/felis-nano && sudo docker compose exec -T postgres pg_dump -U felis -Fc felis > ~/felis-nano-lab.dump"
check "a user after the dump" felis mkuser late user
check "restore" on "$h" "cd /opt/felis-nano && sudo docker compose stop felis-nano && sudo docker compose exec -T postgres pg_restore -U felis -d felis --clean --if-exists < ~/felis-nano-lab.dump && sudo docker compose start felis-nano"
check "panel" panel_up 120
check "Owner" felis owner
check "the late user is gone" bash -c "! python3 '$HERE/felis.py' api main GET /api/v1/users | grep -q '\"late\"'"
check "the early user is there" felis login ben

say "power cut"
power_off "$h"
power_on "$h"
wait_ssh "$h" 300
check "comes back by itself" panel_up 180
check "sign-in" felis owner

say "uninstall"
check "down -v" on "$h" 'cd /opt/felis-nano && sudo docker compose down -v'
check "nothing is left in Docker" root "$h" '[ -z "$(docker ps -aq)" ] && ! docker volume ls | grep -q felis'
