# shellcheck shell=bash
# newcomer IMAGE: what someone who follows the quick start sees, from the install command to a server that answers at the bare address.
h=host1
export NODE_PATH="$LAB/browser/node_modules"

install_browser() {
  mkdir -p "$LAB/browser"
  (cd "$LAB/browser" && npm init -y && timeout 300 npm install --silent playwright@1 && timeout 600 npx playwright install --with-deps chromium fonts-noto-cjk) > "$OUT/browser-install.log" 2>&1 \
    || (cd "$LAB/browser" && timeout 600 npx playwright install --with-deps chromium) >> "$OUT/browser-install.log" 2>&1 || { tail -n 20 "$OUT/browser-install.log"; return 1; }
  sudo apt-get install -yq fonts-noto-cjk >/dev/null 2>&1 || true
}

# link_is_last succeeds when nothing but blank lines follows the setup link.
link_is_last() { grep -vE '^\s*$' "$OUT/install-1.log" | tail -n 1 | grep -qE '^\s*https://[^ ]+/setup#token=[A-Za-z0-9_-]+\s*$'; }

browse() {
  timeout --foreground 3600 env OUT="$OUT" SERVER_IP="$(ip_of "$h")" node "$HERE/newcomer.cjs" newcomer > "$OUT/panel-newcomer.log" 2>&1 && return 0
  tail -n 25 "$OUT/panel-newcomer.log"
  return 1
}

answers_as() { ping_mc "$(ip_of "$h")" | tee /dev/stderr | grep -q "$1"; }

machine "$h" "$1" 11 8192 4 60G
prepare_host "$h"
use_host "$h"
check "Chromium is ready on the runner" install_browser
check "install" install_felis "$h" install-1
say "what the installer printed"
cat "$OUT/install-1.log"
check "nothing follows the setup link" link_is_last
check "no worker instructions in the middle of the installation" refused grep -qE 'To add a worker node|Generate your one-time' "$OUT/install-1.log"
check "the panel answers" panel_up 300
link="$(grep -oE 'setup#token=[A-Za-z0-9_-]+' "$OUT/install-1.log" | tail -1)"
export SETUP_LINK="$FELIS_BASE/$link" PANEL_RESULTS="$OUT/panel-newcomer.tsv"
: > "$PANEL_RESULTS"

say "the browser"
check "the browser gets to the end" browse
while IFS=$'\t' read -r verdict secs title details; do
  if [ "$verdict" = PASS ]; then PASS=$((PASS + 1)); else FAIL=$((FAIL + 1)); fi
  note "$verdict (${secs}s) $title"
  [ -z "$details" ] || tr '\037' '\n' <<< "$details" | sed 's/^/      /' | tee -a "$OUT/results.txt"
done < "$PANEL_RESULTS"

say "the bare address"
check "the game port answers at the bare address" within 60 answers_as version
check "the platform pods are healthy" settled "$h" 300

say "a second run of the installer"
check "it succeeds" install_felis "$h" install-2
check "it ends with the panel address" bash -c "grep -vE '^\s*$' '$OUT/install-2.log' | tail -n 4 | grep -q 'https://$(ip_of "$h"):30443'"
tail -n 30 "$OUT/install-2.log"
