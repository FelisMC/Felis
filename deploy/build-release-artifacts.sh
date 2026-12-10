#!/usr/bin/env bash
# Usage: build-release-artifacts.sh <version> <out-dir>; builds release binaries, plugin jar, and GPL source bundle.
set -Eeuo pipefail

log() { printf '\033[1;36m[release]\033[0m %s\n' "$*"; }
die() { printf '\033[1;31m[fail]\033[0m %s\n' "$*" >&2; exit 1; }

[ "$#" -eq 2 ] || die "usage: $0 <version> <out-dir>"
VERSION="$1"
OUT="$2"
ARCHES="${FELIS_RELEASE_ARCHES:-amd64 arm64}"
cd "$(dirname "$0")/.."

# Keep in step with the Gradle image in deploy/{limbo,lobby}/Dockerfile and the plugin wrappers.
PLUGIN_BUILD_IMAGE="gradle:9.9.3-jdk25@sha256:eac075c62b05b8129307dace8bdfd5da4e7c9c87ef0fc896324ef1608bab8742"

# lock_value reads one KEY=value line of deploy/game-stack.lock: never sourced, values limited to hex/version chars.
lock_value() {
  local v
  v="$(awk -F= -v k="$1" '$1 == k { print substr($0, length(k) + 2); exit }' deploy/game-stack.lock)"
  case "$v" in
    ''|*[!A-Za-z0-9._:/+%-]*) die "deploy/game-stack.lock: $1 is missing or malformed" ;;
  esac
  printf '%s' "$v"
}

commit_value() {
  local v
  v="$(lock_value "$1")"
  [[ "${#v}" -eq 40 ]] && [[ "$v" =~ ^[0-9a-f]+$ ]] || die "deploy/game-stack.lock: $1 must be a 40-char commit SHA"
  printf '%s' "$v"
}

host_arch() {
  case "$(uname -m)" in
    x86_64|amd64) printf 'amd64' ;;
    aarch64|arm64) printf 'arm64' ;;
    *) die "unsupported builder architecture $(uname -m)" ;;
  esac
}

mkdir -p "$OUT"
[ -z "$(ls -A "$OUT")" ] || die "${OUT} is not empty; SHA256SUMS must describe exactly what one run built"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT
platforms=""
for arch in $ARCHES; do
  case "$arch" in amd64|arm64) ;; *) die "unsupported architecture ${arch}" ;; esac
  platforms="${platforms:+${platforms},}linux/${arch}"
done

# Through the repo Dockerfile, the one recipe that runs the panel build before go build:
# a plain `go build` compiles against the placeholder panel and ships it.
log "building felis ${VERSION} for ${platforms}"
docker buildx build --platform "$platforms" \
  --build-arg FELIS_VERSION="$VERSION" \
  --output "type=local,dest=${WORK}/bin" .
for arch in $ARCHES; do
  src="${WORK}/bin/usr/local/bin/felis"
  # buildx nests the output per platform only when it builds more than one.
  [ -f "${WORK}/bin/linux_${arch}/usr/local/bin/felis" ] && src="${WORK}/bin/linux_${arch}/usr/local/bin/felis"
  install -m 0755 "$src" "${OUT}/felis-linux-${arch}"
  # By ELF machine, never by running it: binfmt would run the wrong architecture happily.
  case "$arch" in
    amd64) want='x86-64' ;;
    arm64) want='ARM aarch64' ;;
  esac
  file "${OUT}/felis-linux-${arch}" | grep "$want" >/dev/null \
    || die "felis-linux-${arch} is not a ${want} ELF: TARGETARCH did not reach the go build"
done
HOST_FELIS="${OUT}/felis-linux-$(host_arch)"
[ -x "$HOST_FELIS" ] || die "no felis binary for the builder's own architecture ($(host_arch)); add it to FELIS_RELEASE_ARCHES"
got="$("$HOST_FELIS" version | sed -n 1p)"
[ "$got" = "felis ${VERSION}" ] || die "felis reports '${got}', want 'felis ${VERSION}': the version stamp did not reach the binary"

log "building felis-velocity.jar in ${PLUGIN_BUILD_IMAGE%%@*}"
mkdir -p "${WORK}/velocity"
tar -C . --exclude=build --exclude=.gradle -cf - plugins/velocity plugins/shared | tar -C "${WORK}/velocity" -xf -
docker run --rm --user "$(id -u):$(id -g)" -e HOME=/tmp -e GRADLE_USER_HOME=/tmp/gradle \
  -v "${WORK}/velocity:/src" -w /src/plugins/velocity \
  "$PLUGIN_BUILD_IMAGE" gradle --no-daemon clean build --console=plain --init-script ../shared/build-progress.gradle
jars=( "${WORK}"/velocity/plugins/velocity/build/libs/felis-velocity-*.jar )
[ "${#jars[@]}" -eq 1 ] && [ -f "${jars[0]}" ] || die "the felis-velocity build must produce exactly one plugin jar"
install -m 0644 "${jars[0]}" "${OUT}/felis-velocity.jar"

log "rendering THIRD_PARTY_NOTICES.md and bundling GPL Corresponding Sources"
deploy/render-third-party-notices.sh all "${OUT}/THIRD_PARTY_NOTICES.md"
mkdir -p "${WORK}/gpl-sources/licenses"
install -m 0644 "${OUT}/THIRD_PARTY_NOTICES.md" "${WORK}/gpl-sources/THIRD_PARTY_NOTICES.md"
install -m 0644 deploy/licenses/*.txt "${WORK}/gpl-sources/licenses/"

fetch_gpl_source() {
  local name="$1" repo="$2" key="$3" commit dest
  commit="$(commit_value "$key")"
  dest="${WORK}/gpl-sources/${name}-${commit}.tar.gz"
  log "fetching ${repo}@${commit}"
  curl -fsSL --retry 5 --retry-delay 2 \
    "https://github.com/${repo}/archive/${commit}.tar.gz" -o "$dest" \
    || die "failed to download Corresponding Source for ${repo}@${commit}"
  gzip -t "$dest" || die "corrupt source archive downloaded for ${repo}@${commit}"
}

fetch_gpl_source velocity PaperMC/Velocity VELOCITY_SOURCE_COMMIT
fetch_gpl_source paper PaperMC/Paper PAPER_SOURCE_COMMIT
fetch_gpl_source viaversion ViaVersion/ViaVersion VIAVERSION_SOURCE_COMMIT
fetch_gpl_source viabackwards ViaVersion/ViaBackwards VIABACKWARDS_SOURCE_COMMIT
fetch_gpl_source viarewind ViaVersion/ViaRewind VIAREWIND_SOURCE_COMMIT

tar -czf "${OUT}/felis-gpl-sources.tar.gz" -C "${WORK}/gpl-sources" .

log "writing SHA256SUMS"
(cd "$OUT" && sha256sum -- *) > "${WORK}/SHA256SUMS"
mv "${WORK}/SHA256SUMS" "${OUT}/SHA256SUMS"
ls -l "$OUT"
