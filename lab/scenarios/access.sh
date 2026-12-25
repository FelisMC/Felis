# access IMAGE caddy|nginx: a domain, a reverse proxy, an own certificate, a second domain and an address change.
. "$HERE/cluster.sh"
image="$1" front="$2"
h=host1
sudo tee -a /etc/hosts >/dev/null <<< "$NET.11 console.play.test op.console.play.test console.second.play.test op.console.second.play.test alpha.play.test"
machine "$h" "$image" 11 6144 4 60G
prepare_host "$h"
use_host "$h"
check "install" install_felis "$h" install-1
check "panel answers" panel_up 300
check "first run" first_run install-1
check "a server" felis mksrv alpha
felis api main POST /api/v1/servers/alpha/wake
check "running" felis wait alpha Running 420
at() { export FELIS_BASE="$1"; }

say "a domain through the command line"
on "$h" 'sudo felis domain'
check "a dry run changes nothing" on "$h" 'sudo felis domain set play.test'
check "nonsense domains are refused" on "$h" '! sudo felis domain set -yes "http://play.test/" && ! sudo felis domain set -yes localhost'
check "set the domain" on "$h" 'sudo felis domain set -yes play.test'
at https://op.console.play.test:30443
check "panel at the new address" panel_up 420
check "sign in at the new address" felis owner
check "admin work at the admin address" felis api main GET /api/v1/users
at https://console.play.test:30443
felis owner && note "the Owner may sign in at the player address"
check "admin work is refused at the player address" bash -c "! python3 '$HERE/felis.py' api main GET /api/v1/users"
at https://op.console.play.test:30443
check "the running server kept running" felis wait alpha Running 60
check "players reach it by its own name" ping_mc alpha.play.test 25565 alpha.play.test
check "an unknown name says so" ping_mc "$(ip_of $h)" 25565 nothing.play.test
check "sudo felis doctor with a domain" on "$h" 'sudo felis doctor'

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
sleep 5
check "panel after the switch" panel_up 300
check "sign in after the switch" felis owner
check "the visitor's own address is recorded" bash -c "python3 '$HERE/felis.py' api main GET /api/v1/account/sessions | tee /dev/stderr | grep -q '10\.77\.0\.1\"'"
felis api main GET /api/v1/account/sessions | head -c 800
check "a forged X-Forwarded-For is not believed" bash -c "curl -sk -m 10 -H 'X-Forwarded-For: 1.2.3.4' -H 'Content-Type: application/json' -d '{\"email\":\"owner\",\"password\":\"wrong-password-1\"}' https://op.console.play.test/api/v1/auth/password/login; ! ssh -i $LAB/key -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR root@$(ip_of $h) \"k3s kubectl -n felis logs deploy/felis-api --tail=50\" | grep -q '1\.2\.3\.4'"
check "console stream through the proxy" bash -c "timeout 12 curl -skN -m 10 -b '$HUNT_ROOT/jars/main.jar' https://op.console.play.test/api/v1/servers/alpha/logs | head -c 200 | grep -q ."
head -c 34000000 /dev/zero > "$OUT/big.bin"
check "sudo felis doctor behind the proxy" on "$h" 'sudo felis doctor'
rm -f "$OUT/big.bin"

say "the browser: passkeys at the domain"
if [ "$front" = caddy ]; then
  root "$h" 'cat /var/lib/caddy/.local/share/caddy/pki/authorities/local/root.crt' > "$LAB/ca.crt"
else
  root "$h" 'cat /etc/nginx/lab/cert.pem' > "$LAB/ca.crt"
fi
check "register a passkey and sign in with it" bash "$HERE/browser.sh" passkey https://op.console.play.test

say "a second domain"
check "change the domain in the panel" node_task '{"action":"domain-set","params":{"domain":"second.play.test"},"confirmMaintenance":true}'
sleep 10
at https://op.console.second.play.test:30443
panel_up 300 && note "the panel answers at the new domain on 30443" || note "the panel does not answer at the new domain on 30443"
check "sign in at the second domain" felis owner
check "check the domain" node_task '{"action":"domain-check","params":{},"confirmMaintenance":false}'
check "back to the first domain" on "$h" 'sudo felis domain set -yes play.test'
at https://op.console.play.test
check "panel through the proxy again" panel_up 300
check "sign in" felis owner
check "the old passkey works again" bash "$HERE/browser.sh" passkey-again https://op.console.play.test

say "direct access with an own certificate"
check "switch back to direct access" node_task '{"action":"connection-configure","params":{"mode":"local","panelHost":"","adminHost":""},"confirmMaintenance":true}'
root "$h" 'openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj "/CN=lab own certificate" -addext "subjectAltName=DNS:console.play.test,DNS:op.console.play.test" -keyout /root/panel.key -out /root/panel.crt 2>/dev/null'
check "install the certificate by the docs" on "$h" 'sudo sh -c "cd /root && k3s kubectl -n felis create secret tls felis-api-tls --cert=panel.crt --key=panel.key --dry-run=client -o yaml | k3s kubectl apply -f - && k3s kubectl -n felis rollout restart deployment/felis-api && k3s kubectl -n felis rollout status deployment/felis-api --timeout=5m"'
at https://op.console.play.test:30443
check "panel" panel_up 300
check "it serves the own certificate" bash -c "echo | openssl s_client -connect $(ip_of $h):30443 -servername op.console.play.test 2>/dev/null | openssl x509 -noout -subject | grep 'lab own certificate'"
check "a rerun of the installer keeps it" install_felis "$h" install-2
panel_up 420
check "still the own certificate" bash -c "echo | openssl s_client -connect $(ip_of $h):30443 -servername op.console.play.test 2>/dev/null | openssl x509 -noout -subject | grep 'lab own certificate'"

say "the host gets another address"
sudo sed -i 's/,10\.77\.0\.11,host1/,10.77.0.21,host1/' "$LAB/hosts"
sudo sed -i -E 's/^(\S+ \S+ \S+) 11$/\1 21/' "$LAB/$h.conf"
sudo kill -HUP "$(cat "$LAB/dnsmasq.pid")"
sudo rm -f /var/lib/misc/dnsmasq.leases
power_off "$h"
power_on "$h"
wait_ssh "$h" 300
at "https://$(ip_of $h):30443"
panel_up 240 && note "panel answers at the new address without help" || note "panel does not answer at the new address by itself"
on "$h" 'sudo felis status | head -20; sudo felis doctor'
check "the docs' remedy: rerun the installer" install_felis "$h" install-3
check "panel at the new address" panel_up 420
check "pods healthy" settled "$h" 420
felis owner
sudo sed -i "s/^$NET\.11 /$NET.21 /" /etc/hosts
at https://op.console.play.test:30443
check "sign in" felis owner
felis api main POST /api/v1/servers/alpha/wake
check "the server runs" felis wait alpha Running 420
check "players see it" ping_mc "$(ip_of $h)" 25565 alpha.play.test
