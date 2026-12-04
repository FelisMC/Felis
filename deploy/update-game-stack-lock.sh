#!/usr/bin/env bash
# Resolve upstream game-stack builds into game-stack.lock and verify hashes.
set -Eeuo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LOCK="${here}/game-stack.lock"
VELOCITY_LATEST_MINOR="3.5.1"
check=0
case "${1:-}" in
  --check) check=1 ;;
  "") ;;
  *) printf 'usage: %s [--check]\n' "$0" >&2; exit 2 ;;
esac

log()  { printf '[lock] %s\n' "$*" >&2; }
ok()   { printf '[ ok ] %s\n' "$*" >&2; }
warn() { printf '[warn] %s\n' "$*" >&2; }
die()  { printf '[fail] %s\n' "$*" >&2; exit 1; }

meta_get() {
  local url="$1" out attempt
  for attempt in 1 2 3; do
    if out="$(curl -fsSL --retry 5 --retry-delay 2 \
      -A "felis-bootstrap (+https://github.com/FelisMC/Felis)" "$url")"; then
      printf '%s' "$out"
      return 0
    fi
    if [ "$attempt" -lt 3 ]; then
      warn "fetching ${url} failed (attempt ${attempt}/3); retrying"
      sleep 5
    fi
  done
  return 1
}

url_sha256() {
  local sum
  sum="$(curl -fsSL --retry 5 --retry-delay 2 -A "felis-bootstrap (+https://github.com/FelisMC/Felis)" "$1" | sha256sum)" || return 1
  printf '%s\n' "${sum%% *}"
}

papermc_latest_jar() {
  local project="$1" version="$2" json urls url sha
  json="$(meta_get "https://fill.papermc.io/v3/projects/${project}/versions/${version}/builds/latest")" || return 1
  urls="$(printf '%s' "$json" | grep -o 'https://fill-data\.papermc\.io/[^"]*\.jar' || true)"
  url="${urls%%$'\n'*}"
  [ -n "$url" ] || return 1
  sha="${url#*/objects/}"
  sha="${sha%%/*}"
  case "$sha" in *[!0-9a-f]*|"") return 1 ;; esac
  [ "${#sha}" -eq 64 ] || return 1
  printf '%s %s\n' "$url" "$sha"
}

luckperms_latest_jar() {
  local json url
  json="$(meta_get "https://metadata.luckperms.net/data/all")" || return 1
  url="$(printf '%s' "$json" \
    | grep -o 'https://download\.luckperms\.net/[0-9]\{1,\}/bukkit/loader/[^"]*\.jar' || true)"
  url="${url%%$'\n'*}"
  [ -n "$url" ] || return 1
  printf '%s\n' "$url"
}

resolve_latest_game_jars() {
  local ci="https://ci.loohpjames.com/job/Limbo/lastSuccessfulBuild" meta build file base rest paper
  log "resolving the newest LOOHP/Limbo CI build"
  meta="$(meta_get "${ci}/api/json")" \
    || die "could not read the LOOHP/Limbo CI build metadata"
  file="$(printf '%s' "$meta" | grep -o 'Limbo-[0-9A-Za-z._-]*\.jar' || true)"
  file="${file%%$'\n'*}"
  [ -n "$file" ] || die "no Limbo jar in the LOOHP/Limbo CI artifact list"
  build="$(printf '%s' "$meta" | grep -o '"number":[0-9]*' || true)"
  build="${build%%$'\n'*}"
  build="${build#*:}"
  [ -n "$build" ] || die "no build number in the LOOHP/Limbo CI metadata"
  ci="https://ci.loohpjames.com/job/Limbo/${build}"

  base="${file%.jar}"
  MC_VERSION="${base##*-}"
  rest="${base%-*}"
  LIMBO_VERSION="${rest#Limbo-}"
  [ -n "$MC_VERSION" ] && [ -n "$LIMBO_VERSION" ] || die "cannot parse Limbo artifact name: ${file}"
  LIMBO_JAR_URL="${ci}/artifact/target/${file}"
  LIMBO_SCHEM_URL="${ci}/artifact/spawn.schem"

  log "resolving the newest Paper ${MC_VERSION} build"
  paper="$(papermc_latest_jar paper "$MC_VERSION")" \
    || die "could not resolve a Paper build for Minecraft ${MC_VERSION}"
  # shellcheck disable=SC2034 # read back through ${!key} below
  PAPER_JAR_URL="${paper% *}"
  # shellcheck disable=SC2034 # read back through ${!key} below
  PAPER_JAR_SHA256="${paper##* }"

  log "resolving the newest LuckPerms build"
  LUCKPERMS_JAR_URL="$(luckperms_latest_jar)" \
    || die "could not resolve a LuckPerms build"

  log "hashing the Limbo and LuckPerms downloads (their upstreams publish no digest)"
  # shellcheck disable=SC2034 # read back through ${!key} below
  LIMBO_JAR_SHA256="$(url_sha256 "$LIMBO_JAR_URL")" || die "could not download ${LIMBO_JAR_URL}"
  # shellcheck disable=SC2034 # read back through ${!key} below
  LIMBO_SCHEM_SHA256="$(url_sha256 "$LIMBO_SCHEM_URL")" || die "could not download ${LIMBO_SCHEM_URL}"
  # shellcheck disable=SC2034 # read back through ${!key} below
  LUCKPERMS_JAR_SHA256="$(url_sha256 "$LUCKPERMS_JAR_URL")" || die "could not download ${LUCKPERMS_JAR_URL}"
  VELOCITY_VERSION="$VELOCITY_LATEST_MINOR"
  VELOCITY_JAR_URL=""
  VELOCITY_JAR_SHA256=""
  ok "Limbo ${LIMBO_VERSION} (CI build ${build}) + Paper, both on Minecraft ${MC_VERSION}; LuckPerms resolved"
}

resolve_latest_game_jars
log "resolving the newest Velocity ${VELOCITY_LATEST_MINOR} build"
velocity="$(papermc_latest_jar velocity "$VELOCITY_LATEST_MINOR")" \
  || die "no Velocity build for ${VELOCITY_LATEST_MINOR}"
# shellcheck disable=SC2034 # read back through ${!key} below
VELOCITY_VERSION="$VELOCITY_LATEST_MINOR"
# shellcheck disable=SC2034
VELOCITY_JAR_URL="${velocity% *}"
# shellcheck disable=SC2034
VELOCITY_JAR_SHA256="${velocity##* }"

tmp="$(mktemp)"
trap 'rm -f "$tmp"' EXIT
# The comment header is kept as it is; only the KEY=value lines are regenerated.
sed -n '/^#/p;/^#/!q' "$LOCK" > "$tmp"
for key in MC_VERSION LIMBO_VERSION LIMBO_JAR_URL LIMBO_JAR_SHA256 LIMBO_SCHEM_URL LIMBO_SCHEM_SHA256 \
  PAPER_JAR_URL PAPER_JAR_SHA256 LUCKPERMS_JAR_URL LUCKPERMS_JAR_SHA256 \
  VELOCITY_VERSION VELOCITY_JAR_URL VELOCITY_JAR_SHA256; do
  printf '%s=%s\n' "$key" "${!key}" >> "$tmp"
done

if cmp -s "$tmp" "$LOCK"; then
  ok "game-stack.lock already pins upstream's newest builds"
  exit 0
fi
diff -u "$LOCK" "$tmp" >&2 || true
if [ "$check" = 1 ]; then
  die "upstream has newer builds than game-stack.lock"
fi
cp "$tmp" "$LOCK"
ok "game-stack.lock updated; move plugins/paper's paper-api pin to the new Paper build and regenerate the plugins' gradle/verification-metadata.xml (https://docs.felismc.com/en/reference/plugins#dependency-verification), run go test ./..., then commit"
