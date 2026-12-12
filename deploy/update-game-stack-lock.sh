#!/usr/bin/env bash
# Resolve upstream game-stack builds and source commits into game-stack.lock and THIRD_PARTY_NOTICES.md.
set -Eeuo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LOCK="${here}/game-stack.lock"
NOTICES="${here}/../THIRD_PARTY_NOTICES.md"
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
  local -a auth=()
  if [[ "$url" == https://api.github.com/* ]] && [ -n "${GITHUB_TOKEN:-}" ]; then
    auth=(-H "Authorization: Bearer ${GITHUB_TOKEN}")
  fi
  for attempt in 1 2 3; do
    if out="$(curl -fsSL --retry 5 --retry-delay 2 \
      -A "felis-bootstrap (+https://github.com/FelisMC/Felis)" "${auth[@]}" "$url")"; then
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

is_hex() {
  local val="$1" len="$2"
  [[ "${#val}" -eq "$len" ]] && [[ "$val" =~ ^[0-9a-f]+$ ]]
}

papermc_latest_jar() {
  local project="$1" version="$2" json line url sha commit
  json="$(meta_get "https://fill.papermc.io/v3/projects/${project}/versions/${version}/builds/latest")" || return 1
  line="$(printf '%s' "$json" | python3 -c '
import json, sys
d = json.load(sys.stdin)
srv = d.get("downloads", {}).get("server:default", {})
url = srv.get("url", "")
sha = srv.get("checksums", {}).get("sha256", "")
commits = d.get("commits") or []
commit = commits[0].get("sha", "") if commits else ""
print(url, sha, commit)
')" || return 1
  read -r url sha commit <<< "$line"
  [ -n "$url" ] && is_hex "$sha" 64 && is_hex "$commit" 40 || return 1
  printf '%s %s %s\n' "$url" "$sha" "$commit"
}

# download.luckperms.net drops a build within days, so the pin points at Modrinth's copy, which stays.
luckperms_latest_jar() {
  local json meta line ver url commit
  json="$(meta_get 'https://api.modrinth.com/v2/project/luckperms/version?loaders=%5B%22bukkit%22%5D')" || return 1
  line="$(printf '%s' "$json" | python3 -c '
import json, sys
v = json.load(sys.stdin)[0]
files = v.get("files", [])
url = next((f.get("url", "") for f in files if f.get("primary")), files[0].get("url", "") if files else "")
print(v.get("version_number", "").removeprefix("v").removesuffix("-bukkit"), url)
')" || return 1
  read -r ver url <<< "$line"
  meta="$(meta_get "https://metadata.luckperms.net/data/all")" || return 1
  commit="$(printf '%s' "$meta" | python3 -c '
import json, sys
print(next((c.get("commit", "") for c in json.load(sys.stdin).get("changeLog", []) if c.get("version") == sys.argv[1]), ""))
' "$ver")" || return 1
  [ -n "$ver" ] && [ -n "$url" ] && is_hex "$commit" 40 || return 1
  printf '%s %s %s\n' "$ver" "$url" "$commit"
}

via_latest_release() {
  local repo="$1" rel line tag url ref_json obj_type obj_url obj_sha sha
  rel="$(meta_get "https://api.github.com/repos/ViaVersion/${repo}/releases/latest")" || return 1
  line="$(printf '%s' "$rel" | python3 -c '
import json, sys
repo = sys.argv[1]
d = json.load(sys.stdin)
tag = d.get("tag_name", "")
want = f"{repo}-{tag}.jar"
assets = d.get("assets", [])
url = next((a.get("browser_download_url", "") for a in assets if a.get("name") == want), "")
if not url:
    url = next((a.get("browser_download_url", "") for a in assets if a.get("name", "").endswith(".jar")), "")
print(tag, url)
' "$repo")" || return 1
  read -r tag url <<< "$line"
  [ -n "$tag" ] && [ -n "$url" ] || return 1

  ref_json="$(meta_get "https://api.github.com/repos/ViaVersion/${repo}/git/ref/tags/${tag}")" || return 1
  line="$(printf '%s' "$ref_json" | python3 -c '
import json, sys
obj = json.load(sys.stdin).get("object", {})
print(obj.get("type", ""), obj.get("sha", ""), obj.get("url", ""))
')" || return 1
  read -r obj_type obj_sha obj_url <<< "$line"
  if [ "$obj_type" = "tag" ]; then
    obj_json="$(meta_get "$obj_url")" || return 1
    obj_sha="$(printf '%s' "$obj_json" | python3 -c 'import json, sys; print(json.load(sys.stdin).get("object", {}).get("sha", ""))')" || return 1
  fi
  is_hex "$obj_sha" 40 || return 1
  sha="$(url_sha256 "$url")" || return 1
  is_hex "$sha" 64 || return 1
  printf '%s %s %s\n' "$tag" "$sha" "$obj_sha"
}

resolve_latest_game_jars() {
  local ci="https://ci.loohpjames.com/job/Limbo/lastSuccessfulBuild" meta line build file commit base rest paper lp
  log "resolving the newest LOOHP/Limbo CI build"
  meta="$(meta_get "${ci}/api/json")" \
    || die "could not read the LOOHP/Limbo CI build metadata"
  line="$(printf '%s' "$meta" | python3 -c '
import json, sys
d = json.load(sys.stdin)
build = d.get("number", "")
jar = next((a.get("fileName", "") for a in d.get("artifacts", []) if a.get("fileName", "").startswith("Limbo-") and a.get("fileName", "").endswith(".jar")), "")
sha = ""
for act in d.get("actions", []):
    rev = act.get("lastBuiltRevision")
    if rev and rev.get("SHA1"):
        sha = rev["SHA1"]
        break
print(build, jar, sha)
')" || die "could not parse LOOHP/Limbo CI build metadata"
  read -r build file commit <<< "$line"
  [ -n "$build" ] && [ -n "$file" ] && is_hex "$commit" 40 || die "incomplete LOOHP/Limbo CI metadata"
  ci="https://ci.loohpjames.com/job/Limbo/${build}"

  base="${file%.jar}"
  MC_VERSION="${base##*-}"
  rest="${base%-*}"
  LIMBO_VERSION="${rest#Limbo-}"
  [ -n "$MC_VERSION" ] && [ -n "$LIMBO_VERSION" ] || die "cannot parse Limbo artifact name: ${file}"
  LIMBO_JAR_URL="${ci}/artifact/target/${file}"
  LIMBO_SCHEM_URL="${ci}/artifact/spawn.schem"
  # shellcheck disable=SC2034 # read back through ${!key} below
  LIMBO_SOURCE_COMMIT="$commit"

  log "resolving the newest Paper ${MC_VERSION} build"
  paper="$(papermc_latest_jar paper "$MC_VERSION")" \
    || die "could not resolve a Paper build for Minecraft ${MC_VERSION}"
  # shellcheck disable=SC2034
  read -r PAPER_JAR_URL PAPER_JAR_SHA256 PAPER_SOURCE_COMMIT <<< "$paper"

  log "resolving the newest LuckPerms build"
  lp="$(luckperms_latest_jar)" \
    || die "could not resolve a LuckPerms build"
  # shellcheck disable=SC2034
  read -r LUCKPERMS_VERSION LUCKPERMS_JAR_URL LUCKPERMS_SOURCE_COMMIT <<< "$lp"

  log "hashing the Limbo and LuckPerms downloads (their upstreams publish no digest)"
  # shellcheck disable=SC2034
  LIMBO_JAR_SHA256="$(url_sha256 "$LIMBO_JAR_URL")" || die "could not download ${LIMBO_JAR_URL}"
  # shellcheck disable=SC2034
  LIMBO_SCHEM_SHA256="$(url_sha256 "$LIMBO_SCHEM_URL")" || die "could not download ${LIMBO_SCHEM_URL}"
  # shellcheck disable=SC2034
  LUCKPERMS_JAR_SHA256="$(url_sha256 "$LUCKPERMS_JAR_URL")" || die "could not download ${LUCKPERMS_JAR_URL}"
  ok "Limbo ${LIMBO_VERSION} (CI build ${build}) + Paper, both on Minecraft ${MC_VERSION}; LuckPerms ${LUCKPERMS_VERSION} resolved"
}

resolve_latest_game_jars
log "resolving the newest Velocity ${VELOCITY_LATEST_MINOR} build"
velocity="$(papermc_latest_jar velocity "$VELOCITY_LATEST_MINOR")" \
  || die "no Velocity build for ${VELOCITY_LATEST_MINOR}"
# shellcheck disable=SC2034
VELOCITY_VERSION="$VELOCITY_LATEST_MINOR"
# shellcheck disable=SC2034
read -r VELOCITY_JAR_URL VELOCITY_JAR_SHA256 VELOCITY_SOURCE_COMMIT <<< "$velocity"

log "resolving the newest ViaVersion / ViaBackwards / ViaRewind releases"
via_v="$(via_latest_release ViaVersion)" || die "could not resolve ViaVersion"
# shellcheck disable=SC2034
read -r VIAVERSION_VERSION VIAVERSION_SHA256 VIAVERSION_SOURCE_COMMIT <<< "$via_v"
via_b="$(via_latest_release ViaBackwards)" || die "could not resolve ViaBackwards"
# shellcheck disable=SC2034
read -r VIABACKWARDS_VERSION VIABACKWARDS_SHA256 VIABACKWARDS_SOURCE_COMMIT <<< "$via_b"
via_r="$(via_latest_release ViaRewind)" || die "could not resolve ViaRewind"
# shellcheck disable=SC2034
read -r VIAREWIND_VERSION VIAREWIND_SHA256 VIAREWIND_SOURCE_COMMIT <<< "$via_r"

tmp="$(mktemp)"
notices_tmp="$(mktemp)"
trap 'rm -f "$tmp" "$notices_tmp"' EXIT
# The comment header is kept as it is; only the KEY=value lines are regenerated.
sed -n '/^#/p;/^#/!q' "$LOCK" > "$tmp"
for key in MC_VERSION \
  LIMBO_VERSION LIMBO_JAR_URL LIMBO_JAR_SHA256 LIMBO_SCHEM_URL LIMBO_SCHEM_SHA256 LIMBO_SOURCE_COMMIT \
  PAPER_JAR_URL PAPER_JAR_SHA256 PAPER_SOURCE_COMMIT \
  LUCKPERMS_VERSION LUCKPERMS_JAR_URL LUCKPERMS_JAR_SHA256 LUCKPERMS_SOURCE_COMMIT \
  VELOCITY_VERSION VELOCITY_JAR_URL VELOCITY_JAR_SHA256 VELOCITY_SOURCE_COMMIT \
  VIAVERSION_VERSION VIAVERSION_SHA256 VIAVERSION_SOURCE_COMMIT \
  VIABACKWARDS_VERSION VIABACKWARDS_SHA256 VIABACKWARDS_SOURCE_COMMIT \
  VIAREWIND_VERSION VIAREWIND_SHA256 VIAREWIND_SOURCE_COMMIT; do
  printf '%s=%s\n' "$key" "${!key}" >> "$tmp"
done

"${here}/render-third-party-notices.sh" all "$notices_tmp" "$tmp"

if cmp -s "$tmp" "$LOCK" && cmp -s "$notices_tmp" "$NOTICES"; then
  ok "game-stack.lock and THIRD_PARTY_NOTICES.md already match upstream's newest builds"
  exit 0
fi
diff -u "$LOCK" "$tmp" >&2 || true
diff -u "$NOTICES" "$notices_tmp" >&2 || true
if [ "$check" = 1 ]; then
  die "upstream has newer builds than game-stack.lock or THIRD_PARTY_NOTICES.md is out of date"
fi
cp "$tmp" "$LOCK"
cp "$notices_tmp" "$NOTICES"
ok "game-stack.lock and THIRD_PARTY_NOTICES.md updated; move plugins/paper's paper-api pin to the new Paper build and regenerate the plugins' gradle/verification-metadata.xml (https://docs.felismc.com/en/reference/plugins#dependency-verification), run go test ./..., then commit"
