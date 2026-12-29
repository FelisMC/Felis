#!/bin/sh
# Lay out Velocity's working directory from the image and the environment, then run the proxy.
set -eu

DIR="$(pwd)"
PORT="${FELIS_GAME_PORT:-25565}"
SECRET="${FELIS_FORWARDING_SECRET:-}"
# A heap set in the panel wins over the one the chart sets.
XMX="${FELIS_PANEL_XMX:-${VELOCITY_XMX:-512M}}"
LOGIN="${FELIS_LOGIN_SERVER:-login}"
# The platform's proxy routes joins on an install without a root domain as well.
export FELIS_PROXY_MODE="${FELIS_PROXY_MODE:-routing}"

fail() {
  echo "felis-velocity: $*" >&2
  exit 1
}

[ -n "${FELIS_API_BASE_URL:-}" ] || fail "FELIS_API_BASE_URL is empty"
[ -n "${FELIS_SERVICE_TOKEN:-}" ] || fail "FELIS_SERVICE_TOKEN is empty"
# Every backend trusts the forwarded profile, so a proxy without the secret must not start.
[ -n "$SECRET" ] || fail "FELIS_FORWARDING_SECRET is empty"
case "$PORT" in
  '' | *[!0-9]*) fail "FELIS_GAME_PORT must be a port number" ;;
esac
case "$LOGIN" in
  '' | *[!a-z0-9-]*) fail "FELIS_LOGIN_SERVER must be a server name" ;;
esac
heap="${XMX%?}"
case "$heap" in
  '' | *[!0-9]*) fail "VELOCITY_XMX must look like 512M or 2G" ;;
esac
case "$XMX" in
  *[Gg]) heap=$((heap * 1024)) ;;
  *[Mm]) ;;
  *) fail "VELOCITY_XMX must look like 512M or 2G" ;;
esac
if [ "$heap" -le 1024 ]; then
  gc="-Xms16M -XX:+UseSerialGC -XX:TieredStopAtLevel=1"
else
  gc="-Xms64M -XX:+UseG1GC -XX:+ParallelRefProcEnabled -XX:G1PeriodicGCInterval=60000"
fi

mkdir -p "$DIR/plugins/viaversion" "$DIR/lang"
cp -f /opt/velocity/plugins/*.jar "$DIR/plugins/"
# Velocity adds no missing language files to an existing lang directory, so all of them are copied.
cp -f /opt/velocity/lang/*.properties "$DIR/lang/"
(umask 077 && printf '%s' "$SECRET" > "$DIR/forwarding.secret")

# Via completes its config on load; NeoForge 1.20.4 ends a connection that carries Via's details messages.
via="$DIR/plugins/viaversion/config.yml"
[ -f "$via" ] || : > "$via"
for option in serverside-blockconnections send-player-details send-server-details; do
  grep -v "^$option:" "$via" > "$via.tmp" || true
  printf '%s: false\n' "$option" >> "$via.tmp"
  mv -f "$via.tmp" "$via"
done

cat > "$DIR/velocity.toml" <<EOF
config-version = "2.9"
bind = "0.0.0.0:${PORT}"
motd = "Felis 服务器平台 / Felis server platform"
show-max-players = 100

# The proxy is the only component that talks to Mojang; every backend trusts the profile it forwards.
online-mode = true
# Skin-site accounts on 1.19 to 1.19.2 may have no chat-signing key; hasJoined still verifies the account.
force-key-authentication = false
prevent-client-proxy-connections = false
# felis-velocity forwards the signed profile itself; set to modern, Velocity turns away clients older than 1.13.
player-info-forwarding-mode = "none"
forwarding-secret-file = "forwarding.secret"

announce-forge = false
kick-existing-players = true
enable-player-address-logging = true

[servers]
# felis-velocity registers the real login gate a few seconds after start; until then players are refused.
${LOGIN} = "127.0.0.1:1"
# Only the login gate may be a fallback: any other server would admit players it never authenticated.
try = ["${LOGIN}"]

[forced-hosts]

[advanced]
haproxy-protocol = false
# Milliseconds between two logins from one address, which a household or a tunnel service shares.
login-ratelimit = 100
# Velocity would let every backend kick or move any player over this channel.
bungee-plugin-message-channel = false

[query]
enabled = false
EOF

echo "felis-velocity: servers receive each player's own UUID and address; Velocity's warning about disabled forwarding does not apply"

set -f
# By default Velocity accepts 64 known packs and plugin messages of 32 KiB from a client; large modpacks exceed both.
# shellcheck disable=SC2086
exec java -Xmx"$XMX" $gc \
  -Dvelocity.max-known-packs=1024 \
  -Dvelocity.max-plugin-message-payload-size.serverbound=1048576 \
  -Dvelocity.max-plugin-message-payload-size.clientbound=8388608 \
  -Dmojang.sessionserver="${FELIS_API_BASE_URL%/}/session/minecraft/hasJoined" \
  -jar /opt/velocity/velocity.jar
