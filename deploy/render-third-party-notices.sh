#!/bin/sh
# Render THIRD_PARTY_NOTICES from deploy/game-stack.lock for the repo root or a specific runtime image.
set -eu

usage() {
  echo "usage: $0 <all|velocity|login|lobby|paper> <out-file> [lock-file]" >&2
  exit 2
}

[ "$#" -ge 2 ] && [ "$#" -le 3 ] || usage
SCOPE="$1"
OUT="$2"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
LOCK="${3:-${SCRIPT_DIR}/game-stack.lock}"

case "$SCOPE" in
  all|velocity|login|lobby|paper) ;;
  *) usage ;;
esac

[ -r "$LOCK" ] || { echo "render-third-party-notices: lock file not readable: $LOCK" >&2; exit 1; }

die() {
  echo "render-third-party-notices: $*" >&2
  exit 1
}

lock_val() {
  v="$(awk -F= -v k="$1" '$1 == k { print substr($0, length(k) + 2); exit }' "$LOCK")"
  [ -n "$v" ] || die "$LOCK: missing $1"
  printf '%s' "$v"
}

check_hex() {
  k="$1" n="$2"
  v="$(lock_val "$k")"
  case "$v" in
    *[!0-9a-f]*) die "$LOCK: $k must be lowercase hex" ;;
  esac
  [ "${#v}" -eq "$n" ] || die "$LOCK: $k must be $n hex chars"
  printf '%s' "$v"
}

if [ "$SCOPE" = "all" ]; then
  FELIS_LIC="LICENSE"
  LIC_DIR="deploy/licenses"
else
  FELIS_LIC="/usr/share/licenses/felis/LICENSE"
  LIC_DIR="/usr/share/licenses/felis"
fi

MC_VERSION="$(lock_val MC_VERSION)"

mkdir -p "$(dirname "$OUT")"
TMP="$(mktemp)"
trap 'rm -f "$TMP"' EXIT

{
  cat <<EOF
# Third-Party Notices (${SCOPE})

## Felis

- **License**: AGPL-3.0-only (\`${FELIS_LIC}\`)
- **Source**: https://github.com/FelisMC/Felis

This artifact may distribute unmodified upstream binaries alongside Felis. Corresponding Source locations and verbatim license texts are listed below in fulfillment of GPL-3.0 Section 6(d), Apache-2.0 Section 4(a), and MIT notice requirements.

For GPL-3.0-only components, exact upstream source archives at the commits listed below are also bundled in \`felis-gpl-sources.tar.gz\` attached to each tagged Felis GitHub Release.
EOF

  if [ "$SCOPE" = "all" ] || [ "$SCOPE" = "velocity" ]; then
    VELOCITY_VERSION="$(lock_val VELOCITY_VERSION)"
    VELOCITY_JAR_SHA256="$(check_hex VELOCITY_JAR_SHA256 64)"
    VELOCITY_SOURCE_COMMIT="$(check_hex VELOCITY_SOURCE_COMMIT 40)"
    VIAVERSION_VERSION="$(lock_val VIAVERSION_VERSION)"
    VIAVERSION_SHA256="$(check_hex VIAVERSION_SHA256 64)"
    VIAVERSION_SOURCE_COMMIT="$(check_hex VIAVERSION_SOURCE_COMMIT 40)"
    VIABACKWARDS_VERSION="$(lock_val VIABACKWARDS_VERSION)"
    VIABACKWARDS_SHA256="$(check_hex VIABACKWARDS_SHA256 64)"
    VIABACKWARDS_SOURCE_COMMIT="$(check_hex VIABACKWARDS_SOURCE_COMMIT 40)"
    VIAREWIND_VERSION="$(lock_val VIAREWIND_VERSION)"
    VIAREWIND_SHA256="$(check_hex VIAREWIND_SHA256 64)"
    VIAREWIND_SOURCE_COMMIT="$(check_hex VIAREWIND_SOURCE_COMMIT 40)"
    cat <<EOF

## Velocity Proxy Stack

### PaperMC Velocity (${VELOCITY_VERSION})

- **License**: GPL-3.0-only (\`${LIC_DIR}/GPL-3.0.txt\`)
- **Artifact SHA-256**: \`${VELOCITY_JAR_SHA256}\`
- **Corresponding Source (commit)**: https://github.com/PaperMC/Velocity/tree/${VELOCITY_SOURCE_COMMIT}
- **Corresponding Source (archive)**: https://github.com/PaperMC/Velocity/archive/${VELOCITY_SOURCE_COMMIT}.tar.gz

### ViaVersion (${VIAVERSION_VERSION})

- **License**: GPL-3.0-only (\`${LIC_DIR}/GPL-3.0.txt\`)
- **Artifact SHA-256**: \`${VIAVERSION_SHA256}\`
- **Corresponding Source (commit)**: https://github.com/ViaVersion/ViaVersion/tree/${VIAVERSION_SOURCE_COMMIT}
- **Corresponding Source (archive)**: https://github.com/ViaVersion/ViaVersion/archive/${VIAVERSION_SOURCE_COMMIT}.tar.gz

### ViaBackwards (${VIABACKWARDS_VERSION})

- **License**: GPL-3.0-only (\`${LIC_DIR}/GPL-3.0.txt\`)
- **Artifact SHA-256**: \`${VIABACKWARDS_SHA256}\`
- **Corresponding Source (commit)**: https://github.com/ViaVersion/ViaBackwards/tree/${VIABACKWARDS_SOURCE_COMMIT}
- **Corresponding Source (archive)**: https://github.com/ViaVersion/ViaBackwards/archive/${VIABACKWARDS_SOURCE_COMMIT}.tar.gz

### ViaRewind (${VIAREWIND_VERSION})

- **License**: GPL-3.0-only (\`${LIC_DIR}/GPL-3.0.txt\`)
- **Artifact SHA-256**: \`${VIAREWIND_SHA256}\`
- **Corresponding Source (commit)**: https://github.com/ViaVersion/ViaRewind/tree/${VIAREWIND_SOURCE_COMMIT}
- **Corresponding Source (archive)**: https://github.com/ViaVersion/ViaRewind/archive/${VIAREWIND_SOURCE_COMMIT}.tar.gz
EOF
  fi

  if [ "$SCOPE" = "all" ] || [ "$SCOPE" = "login" ]; then
    LIMBO_VERSION="$(lock_val LIMBO_VERSION)"
    LIMBO_JAR_SHA256="$(check_hex LIMBO_JAR_SHA256 64)"
    LIMBO_SOURCE_COMMIT="$(check_hex LIMBO_SOURCE_COMMIT 40)"
    cat <<EOF

## Login Space

### LOOHP/Limbo (${LIMBO_VERSION}, Minecraft ${MC_VERSION})

- **License**: Apache-2.0 (\`${LIC_DIR}/Apache-2.0.txt\`)
- **Artifact SHA-256**: \`${LIMBO_JAR_SHA256}\`
- **Source (commit)**: https://github.com/LOOHP/Limbo/tree/${LIMBO_SOURCE_COMMIT}
- **Source (archive)**: https://github.com/LOOHP/Limbo/archive/${LIMBO_SOURCE_COMMIT}.tar.gz
EOF
  fi

  if [ "$SCOPE" = "all" ] || [ "$SCOPE" = "lobby" ] || [ "$SCOPE" = "paper" ]; then
    PAPER_JAR_SHA256="$(check_hex PAPER_JAR_SHA256 64)"
    PAPER_SOURCE_COMMIT="$(check_hex PAPER_SOURCE_COMMIT 40)"
    cat <<EOF

## Paper Server Stack

### PaperMC Paper (Minecraft ${MC_VERSION})

- **License**: GPL-3.0-only with contributor MIT permissions (\`${LIC_DIR}/GPL-3.0.txt\`, \`${LIC_DIR}/Paper-LICENSE.txt\`)
- **Artifact SHA-256**: \`${PAPER_JAR_SHA256}\`
- **Corresponding Source (commit)**: https://github.com/PaperMC/Paper/tree/${PAPER_SOURCE_COMMIT}
- **Corresponding Source (archive)**: https://github.com/PaperMC/Paper/archive/${PAPER_SOURCE_COMMIT}.tar.gz
EOF
  fi

  if [ "$SCOPE" = "all" ] || [ "$SCOPE" = "lobby" ]; then
    LUCKPERMS_VERSION="$(lock_val LUCKPERMS_VERSION)"
    LUCKPERMS_JAR_SHA256="$(check_hex LUCKPERMS_JAR_SHA256 64)"
    LUCKPERMS_SOURCE_COMMIT="$(check_hex LUCKPERMS_SOURCE_COMMIT 40)"
    cat <<EOF

### LuckPerms (${LUCKPERMS_VERSION})

- **License**: MIT (\`${LIC_DIR}/MIT-LuckPerms.txt\`)
- **Artifact SHA-256**: \`${LUCKPERMS_JAR_SHA256}\`
- **Source (commit)**: https://github.com/LuckPerms/LuckPerms/tree/${LUCKPERMS_SOURCE_COMMIT}
- **Source (archive)**: https://github.com/LuckPerms/LuckPerms/archive/${LUCKPERMS_SOURCE_COMMIT}.tar.gz
EOF
  fi

  cat <<EOF

## Base Container Images

- **Eclipse Temurin JRE** (\`eclipse-temurin:21-jre\`, \`eclipse-temurin:25-jre\`): OpenJDK under GPL-2.0-only with Classpath Exception (source and build scripts at https://adoptium.net/ and https://github.com/adoptium/temurin-build) and Ubuntu base packages (sources via Ubuntu package archives).
EOF
  if [ "$SCOPE" = "all" ]; then
    cat <<EOF
- **Google Distroless Static** (\`gcr.io/distroless/static-debian12:nonroot\`): Debian 12 base files and CA certificates (sources via Debian snapshot/package archives at https://snapshot.debian.org/).
EOF
  fi
} > "$TMP"

mv -f "$TMP" "$OUT"
chmod 0644 "$OUT"
