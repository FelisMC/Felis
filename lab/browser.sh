#!/usr/bin/env bash
# browser.sh ACTION URL drives the panel in headless Chromium with a virtual authenticator.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
export NODE_PATH=/var/lib/lab/browser/node_modules
if [ ! -d "$NODE_PATH/playwright" ]; then
  mkdir -p /var/lib/lab/browser "$HOME/.pki/nssdb"
  (cd /var/lib/lab/browser && npm init -y >/dev/null && npm install --silent playwright@1 && npx playwright install --with-deps chromium) >/var/lib/lab/out/browser-install.log 2>&1
  sudo apt-get install -yq libnss3-tools >/dev/null
  certutil -d "sql:$HOME/.pki/nssdb" -N --empty-password 2>/dev/null || true
fi
certutil -d "sql:$HOME/.pki/nssdb" -D -n lab 2>/dev/null || true
certutil -d "sql:$HOME/.pki/nssdb" -A -t "C,P," -n lab -i /var/lib/lab/ca.crt
node "$HERE/browser.cjs" "$@"
