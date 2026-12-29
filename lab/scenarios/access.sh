# shellcheck shell=bash
# access IMAGE caddy|nginx: a domain, a reverse proxy, an own certificate, a second domain and an address change.
. "$HERE/cluster.sh"
image="$1" front="$2"
h=host1
sudo tee -a /etc/hosts >/dev/null <<< "$NET.11 console.play.test op.console.play.test console.second.play.test op.console.second.play.test alpha.play.test"
machine "$h" "$image" 11 6144 4 60G
prepare_host "$h"
use_host "$h"
at() { export FELIS_BASE="$1"; }
domain_ok() { on "$h" 'sudo felis domain check' | tee -a /dev/stderr | grep -F "Checking against root $1,"; }
panel_domain_ok() { node_task '{"action":"domain-check","params":{},"confirmMaintenance":false}' | tee -a /dev/stderr | grep -F "Checking against root $1,"; }

check "install" install_felis "$h" install-1
check "panel answers" panel_up 300
check "first run" first_run install-1
check "a server" felis mksrv alpha
never_idle alpha
check "running" awake alpha
check "a second server" felis mksrv beta

default_server_is() { felis api main GET /api/v1/settings/entry-policy | head -1 | jq -r .defaultServer | tee -a /dev/stderr | grep -x "$1"; }

say "a domain through the command line"
check "a dry run names what would change" on "$h" 'sudo felis domain set play.test | grep "Nothing was changed"'
check "it says that players at the address of the host would be refused" on "$h" 'sudo felis domain set play.test | grep -e "-default-server <name>"'
check "a default server that does not exist is refused" refused on "$h" 'sudo felis domain set -yes -default-server nobody play.test'
check "the panel still answers by address after the dry run" felis api main GET /api/v1/users
check "an address instead of a domain is refused" refused on "$h" 'sudo felis domain set -yes "http://play.test/"'
check "localhost is refused" refused on "$h" 'sudo felis domain set -yes localhost'
on "$h" 'sudo felis domain set -yes -default-server beta play.test'
at https://op.console.play.test:30443
check "panel at the new address" api_back "$h"
check "the server named with the domain is the default one" default_server_is beta
check "every surface uses the new domain" within 300 domain_ok play.test
check "admin work at the admin address" felis api main GET /api/v1/users
at https://console.play.test:30443
felis owner && note "the Owner may sign in at the player address"
check "admin work is refused at the player address" felis refusal main GET /api/v1/users "" 403 forbidden
at https://op.console.play.test:30443
check "the running server kept running" felis wait alpha Running 60
check "pods healthy with a domain" settled "$h" 420
check "the proxy answers at the server's own address" ping_mc alpha.play.test 25565 alpha.play.test
check "the proxy answers at an unknown name" ping_mc "$(ip_of "$h")" 25565 nothing.play.test
check "doctor with a domain" within 420 doctor "$h"

say "reverse proxy: $front"
if [ "$front" = caddy ]; then
  if root "$h" 'command -v dnf >/dev/null'; then
    check "install Caddy" on "$h" "sudo dnf install -y -q 'dnf-command(copr)' && sudo dnf copr enable -y @caddy/caddy && sudo dnf install -y -q caddy"
    on "$h" 'sudo firewall-cmd --permanent --add-service=http --add-service=https && sudo firewall-cmd --reload'
  else
    check "install Caddy" on "$h" "sudo apt-get install -yq debian-keyring debian-archive-keyring apt-transport-https curl gnupg && curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/gpg.key | sudo gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg && curl -1sLf https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt | sudo tee /etc/apt/sources.list.d/caddy-stable.list && sudo chmod o+r /usr/share/keyrings/caddy-stable-archive-keyring.gpg /etc/apt/sources.list.d/caddy-stable.list && sudo apt-get update -q && sudo apt-get install -yq caddy"
    on "$h" 'sudo ufw allow 80,443/tcp'
  fi
  root "$h" 'cat > /etc/caddy/Caddyfile' <<'EOF'
console.play.test, op.console.play.test {
    tls internal
    reverse_proxy https://127.0.0.1:30443 {
        transport http {
            tls_insecure_skip_verify
        }
        header_up Host {host}
    }
}
EOF
  check "start Caddy" on "$h" 'sudo systemctl enable --now caddy && sudo systemctl reload caddy'
else
  root "$h" 'command -v dnf >/dev/null && dnf install -y -q nginx openssl || apt-get install -yq nginx openssl; command -v firewall-cmd >/dev/null && { firewall-cmd --permanent --add-service=http --add-service=https; firewall-cmd --reload; }; command -v ufw >/dev/null && ufw allow 80,443/tcp; true'
  root "$h" 'mkdir -p /etc/nginx/lab; openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj /CN=console.play.test -addext "subjectAltName=DNS:console.play.test,DNS:op.console.play.test" -keyout /etc/nginx/lab/key.pem -out /etc/nginx/lab/cert.pem 2>/dev/null; cat > /etc/nginx/conf.d/felis.conf' <<'EOF'
server {
    listen 443 ssl;
    server_name console.play.test op.console.play.test;
    ssl_certificate /etc/nginx/lab/cert.pem;
    ssl_certificate_key /etc/nginx/lab/key.pem;
    client_max_body_size 40m;
    location / {
        proxy_pass https://127.0.0.1:30443;
        proxy_ssl_verify off;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    }
}
EOF
  on "$h" 'command -v getenforce >/dev/null && [ "$(getenforce)" = Enforcing ] && sudo setsebool -P httpd_can_network_connect 1; true'
  check "start nginx" on "$h" 'sudo nginx -t && sudo systemctl enable nginx && sudo systemctl restart nginx'
fi
at https://op.console.play.test
sleep 5
check "the panel through the proxy" panel_up 60
check "sign in through the proxy" felis owner
check "switch the access method" node_task '{"action":"connection-configure","params":{"mode":"reverse-proxy","panelHost":"console.play.test","adminHost":"op.console.play.test","trustedProxies":""},"confirmMaintenance":true}'
check "panel and sign-in after the switch" api_back "$h"
sign_in_addresses() { felis api main GET /api/v1/account/sessions | head -1 | jq -r '.sessions[].client_ip'; }
own_address_recorded() { sign_in_addresses | tee -a /dev/stderr | grep -xF "$NET.1"; }
check "the visitor's own address is recorded" own_address_recorded
forged_sign_in() {
  curl -sk -m 10 -H 'X-Forwarded-For: 1.2.3.4' -H 'Content-Type: application/json' -d '{"email":"owner","password":"Tr0ub4dor&Horse#2026"}' "$FELIS_BASE/api/v1/auth/password/login" -o /dev/null -w '%{http_code}\n' | grep -x 200 || return 1
  own_address_recorded && ! sign_in_addresses | grep -xF 1.2.3.4
}
check "a forged X-Forwarded-For is not believed" forged_sign_in
console_stream() {
  timeout 15 curl -skN -b "$HUNT_ROOT/jars/main.jar" "$FELIS_BASE/api/v1/servers/alpha/console" > "$OUT/stream.txt" &
  local stream=$!
  sleep 4
  felis api main POST /api/v1/servers/alpha/command '{"command":"say lab stream line"}'
  wait "$stream"
  head -c 600 "$OUT/stream.txt"
  grep '^data:.*lab stream line' "$OUT/stream.txt"
}
check "the console stream through the proxy shows what a command writes" console_stream
big_upload() {
  head -c 33554432 /dev/urandom > "$LAB/big.bin"
  curl -sk -m 120 -b "$HUNT_ROOT/jars/main.jar" -T "$LAB/big.bin" -H "Content-Digest: sha-256=:$(openssl dgst -sha256 -binary "$LAB/big.bin" | base64):" \
    "$FELIS_BASE/api/v1/servers/alpha/files/upload?path=big.bin" -w '\nHTTP %{http_code}\n' | tee -a /dev/stderr | grep '^HTTP 2'
}
check "a file of 32 MiB goes through the proxy" big_upload
check "pods healthy behind the proxy" settled "$h" 420
check "doctor behind the proxy" within 420 doctor "$h"

say "the browser: passkeys at the domain"
if [ "$front" = caddy ]; then
  root "$h" 'cat /var/lib/caddy/.local/share/caddy/pki/authorities/local/root.crt' > "$LAB/ca.crt"
else
  root "$h" 'cat /etc/nginx/lab/cert.pem' > "$LAB/ca.crt"
fi
check "register a passkey and sign in with it" bash "$HERE/browser.sh" passkey https://op.console.play.test

say "a second domain"
check "sign in before the change" signed_in 120
check "start the change of the domain in the panel" felis api main POST /api/v1/settings/node-control/tasks '{"action":"domain-set","params":{"domain":"second.play.test"},"confirmMaintenance":true}'
change="$(head -1 "$OUT/last.txt" | jq -r .id)"
at https://op.console.second.play.test:30443
check "the panel answers at the second domain and lets the Owner in" api_back "$h"
check "the change ended well" felis task_result "$change"
check "the panel's check finds the second domain everywhere" within 300 panel_domain_ok second.play.test
on "$h" 'sudo felis domain set -yes play.test'
at https://op.console.play.test
check "back to the first domain through the command line" api_back "$h"
check "every surface uses the first domain again" within 300 domain_ok play.test
check "the old passkey works again" bash "$HERE/browser.sh" passkey-again https://op.console.play.test

say "direct access with an own certificate"
if [ "$front" = nginx ]; then
  check "the reverse proxy is gone" on "$h" 'sudo systemctl disable --now nginx'
  check "the panel cannot be opened" refused panel_up 10
  check "the command says what it would do" on "$h" 'sudo felis access local | tee -a /dev/stderr | grep "Nothing was changed"'
  on "$h" 'sudo felis access local -yes' | tee "$OUT/access-local.txt"
  check "it names the address to open" grep -F https://op.console.play.test:30443 "$OUT/access-local.txt"
else
  check "sign in before the switch" signed_in 120
  check "switch back to direct access" node_task '{"action":"connection-configure","params":{"mode":"local","panelHost":"","adminHost":""},"confirmMaintenance":true}'
fi
at https://op.console.play.test:30443
check "panel after the switch" api_back "$h"
check "the command finds direct access in use" within 120 on "$h" 'sudo felis access local | grep "already uses direct access"'
root "$h" 'openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj "/CN=lab own certificate" -addext "subjectAltName=DNS:console.play.test,DNS:op.console.play.test" -keyout /root/panel.key -out /root/panel.crt 2>/dev/null'
check "install the certificate by the docs" on "$h" 'sudo sh -c "cd /root && k3s kubectl -n felis create secret tls felis-api-tls --cert=panel.crt --key=panel.key --dry-run=client -o yaml | k3s kubectl apply -f - && k3s kubectl -n felis rollout restart deployment/felis-api && k3s kubectl -n felis rollout status deployment/felis-api --timeout=5m"'
check "panel" panel_up 300
own_certificate() { openssl s_client -connect "$(ip_of "$h"):30443" -servername op.console.play.test < /dev/null 2>/dev/null | openssl x509 -noout -subject | grep 'lab own certificate'; }
check "it serves the own certificate" own_certificate
check "rerun the installer" install_felis "$h" install-2
check "panel after the rerun" panel_up 420
check "the rerun kept the own certificate" own_certificate

say "the host gets another address"
sudo sed -i 's/,10\.77\.0\.11,host1/,10.77.0.21,host1/' "$LAB/hosts"
sudo sed -i -E 's/^(\S+ \S+ \S+) 11$/\1 21/' "$LAB/$h.conf"
sudo kill -HUP "$(cat "$LAB/dnsmasq.pid")"
sudo rm -f /var/lib/misc/dnsmasq.leases
power_off "$h"
power_on "$h"
wait_ssh "$h" 300
sudo sed -i "s/^$NET\.11 /$NET.21 /" /etc/hosts
if panel_up 240; then note "the panel answers at the new address without help"; else note "the panel does not answer at the new address by itself"; fi
dump "$h" new-address
check "the docs' remedy: rerun the installer" install_felis "$h" install-3
check "panel at the new address" panel_up 420
check "pods healthy" settled "$h" 420
doctor_knows_the_address() { on "$h" 'sudo felis doctor' > "$OUT/doctor-address.txt" 2>&1; cat "$OUT/doctor-address.txt"; grep -q 'problem' "$OUT/doctor-address.txt" && ! grep -q "node/$h/address" "$OUT/doctor-address.txt"; }
check "doctor no longer names the address of the node" within 420 doctor_knows_the_address
check "sign in" signed_in 120
check "the server runs" awake alpha
check "players see it" ping_mc "$(ip_of "$h")" 25565 alpha.play.test
