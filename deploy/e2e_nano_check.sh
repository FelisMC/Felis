#!/bin/bash
# Runs deploy/nano/docker-compose.yml on a locally built image and checks Felis-nano: usage: e2e_nano_check.sh <image-tag> <work-dir>
set -euo pipefail

src="$(cd "$(dirname "$0")" && pwd)"
dir="$2"
root=nano.e2e.test
fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "PASS: $*"; }

mkdir -p "$dir/certs"
cp "$src/nano/docker-compose.yml" "$dir/"
cd "$dir"
FELIS_TAG="$1"
FELIS_DB_PASSWORD="$(openssl rand -hex 16)"
FELIS_SERVICE_TOKEN="$(openssl rand -hex 32)"
FELIS_FACTOR_KEY="$(openssl rand -hex 32)"
export FELIS_TAG FELIS_DB_PASSWORD FELIS_SERVICE_TOKEN FELIS_FACTOR_KEY

# The containers reach the stub source below through the host's docker0 address.
gateway="$(ip -4 -o addr show docker0 | awk '{print $4}' | cut -d/ -f1)"
cat > felis.toml <<TOML
[server]
root_domain = "${root}"

[database]
url = "postgres://felis:${FELIS_DB_PASSWORD}@postgres:5432/felis?sslmode=disable"

[[auth_source]]
tag = "e2e"
prefix = "E2E"
url = "http://${gateway}:9999/session/minecraft/hasJoined"
TOML
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 \
  -subj "/CN=console.${root}" -addext "subjectAltName=DNS:console.${root},DNS:op.console.${root}" \
  -keyout certs/tls.key -out certs/tls.crt 2>/dev/null
chmod 600 felis.toml certs/tls.key
sudo chown 65532:65532 felis.toml certs/tls.key

# A Yggdrasil source answers serverId felis-e2e with a fixed native id.
python3 - <<'PY' &
import http.server, json, urllib.parse
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        u = urllib.parse.urlparse(self.path)
        q = urllib.parse.parse_qs(u.query)
        if u.path == "/session/minecraft/hasJoined" and q.get("serverId") == ["felis-e2e"]:
            body = json.dumps({"id": "0123456789abcdef0123456789abcdef", "name": q["username"][0], "properties": []}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        else:
            self.send_response(204)
            self.end_headers()
    def log_message(self, *args):
        pass
http.server.HTTPServer(("0.0.0.0", 9999), H).serve_forever()
PY
stub=$!
on_exit() {
  local rc=$?
  kill "$stub" 2>/dev/null || true
  [ "$rc" = 0 ] || docker compose logs --no-color --tail=200 || true
}
trap on_exit EXIT

docker compose up -d
for _ in $(seq 1 90); do
  curl -fsS http://127.0.0.1:8081/readyz >/dev/null 2>&1 && break
  sleep 2
done
out="$(curl -fsS http://127.0.0.1:8081/readyz)" || fail "felis-nano never became ready"
[[ "$out" == *'"ready"'* ]] || fail "readyz answered ${out}"
[ "$(docker compose ps -a migrate --format '{{.ExitCode}}')" = 0 ] || fail "the migrate service did not exit cleanly"
pass "migrations ran before felis-nano started and the internal port is ready"

out="$(curl -fsS --cacert certs/tls.crt --resolve "console.${root}:8443:127.0.0.1" "https://console.${root}:8443/config.json")"
[[ "$out" == *'"nano":true'* ]] || fail "the panel's config.json is not a nano one: ${out}"
code="$(curl -sk -o /dev/null -w '%{http_code}' https://127.0.0.1:8443/api/v1/servers)"
[ "$code" = 404 ] || fail "the panel serves /api/v1/servers (${code})"
pass "the panel serves the mounted certificate and has no server routes"

# The UUID a source's player gets is uuid3(namespace, tag:native-id); Python computes it independently of Felis.
want="$(python3 -c 'import uuid, sys; print(uuid.uuid3(uuid.UUID("07228eae-77f6-500e-9dc0-436afbc87c27"), "e2e:" + sys.argv[1]).hex)' 0123456789abcdef0123456789abcdef)"
out="$(curl -fsS 'http://127.0.0.1:8081/session/minecraft/hasJoined?username=FelisNanoE2E&serverId=felis-e2e')"
got="$(python3 -c 'import json, sys; print(json.load(sys.stdin)["id"])' <<<"$out")"
[ "$got" = "$want" ] || fail "the source's player joined as ${got}, want ${want}"
pass "a player of the configured source joins with the derived UUID"

body="{\"mc_uuid\":\"${got}\"}"
code="$(curl -s -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -d "$body" http://127.0.0.1:8081/api/v1/internal/account/link/code)"
[ "$code" = 401 ] || fail "a link code without the service token answered ${code}"
out="$(curl -fsS -X POST -H "Authorization: Bearer ${FELIS_SERVICE_TOKEN}" -H 'Content-Type: application/json' -d "$body" http://127.0.0.1:8081/api/v1/internal/account/link/code)"
[[ "$out" == *'"code":"'* ]] || fail "no link code: ${out}"
[[ "$out" == *"\"panel_url\":\"https://console.${root}:8443/login?tab=bind\""* ]] || fail "the link reply does not name the panel with its port: ${out}"
pass "the proxy plugin's link call needs the service token and names the panel's port"

out="$(docker compose exec -T -u 0 felis-nano felis nano setup)"
[[ "$out" == *"https://op.console.${root}:8443/setup#token="* ]] || fail "felis nano setup printed no setup link: ${out}"
pass "felis nano setup prints the owner's setup link"

cat > felis-link.properties <<PROPS
mode=nano
api-base-url=http://127.0.0.1:8081
service-token=${FELIS_SERVICE_TOKEN}
panel-hostname=console.${root}
admin-hostname=op.console.${root}
panel-port=8443
PROPS
chmod 600 felis-link.properties
