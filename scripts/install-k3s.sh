#!/usr/bin/env bash
# Installs the k3s release that deploy/install.sh pins, for CI; the arguments go to the k3s installer.
set -euo pipefail

eval "$(grep -E '^(DEFAULT_K3S_INSTALL_SHA256|K3S_VERSION)=' "$(dirname "$0")/../deploy/install.sh")"
installer="$(mktemp)"
trap 'rm -f "$installer"' EXIT
curl -fsSL --retry 5 --retry-connrefused "https://raw.githubusercontent.com/k3s-io/k3s/${K3S_VERSION//+/%2B}/install.sh" -o "$installer"
echo "${DEFAULT_K3S_INSTALL_SHA256}  ${installer}" | sha256sum -c -
INSTALL_K3S_VERSION="$K3S_VERSION" sh "$installer" "$@"
