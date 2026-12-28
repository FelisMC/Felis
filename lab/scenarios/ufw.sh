# shellcheck shell=bash
# ufw IMAGE: an Ubuntu or Debian host whose ufw admits nothing but ssh; the installer names the rules, which are pasted as printed.
h=host1

rules_in() { grep -E '^  sudo ufw ' "$OUT/$1.log" | sort -u; }
paste_rules() { on "$h" "$(rules_in "$1")"; }
names_only() { rules_in "$1" | tee /dev/stderr | cmp -s - <(printf '  sudo ufw %s\n' "${@:2}" | sort -u); }
names_none() { ! rules_in "$1"; }

machine "$h" "$1" 11 8192 4 60G
on "$h" 'sudo apt-get -o DPkg::Lock::Timeout=300 update -q >/dev/null; sudo apt-get -o DPkg::Lock::Timeout=300 install -yq ufw curl tar >/dev/null; sudo ufw allow OpenSSH; sudo ufw --force enable; sudo ufw status verbose'
use_host "$h"

say "ufw with nothing but ssh"
check "the installer stops" refused install_felis "$h" install-1
cat "$OUT/install-1.log"
check "it says that ufw is the cause and that nothing was changed" grep -F 'ufw is active and blocks the networks k3s uses, so Felis could not start. Nothing was changed' "$OUT/install-1.log"
check "it installed no k3s" root "$h" '! command -v k3s'
check "it names every missing rule" names_only install-1 'allow 30443/tcp' 'allow 25565/tcp' 'allow from 10.42.0.0/16' 'allow from 10.43.0.0/16'

say "the printed commands, then the same command again"
check "the printed commands work as pasted" paste_rules install-1
check "install" install_felis "$h" install-2
check "it names no rule any more" names_none install-2
check "the panel answers" panel_up 300
check "all pods healthy" settled "$h" 420
check "first run" first_run install-2
check "the game port answers" within 120 ping_mc "$(ip_of "$h")"
check "create a server" felis mksrv alpha
never_idle alpha
check "start it" awake alpha
check "doctor" within 300 doctor "$h"

say "a rule goes missing later"
on "$h" 'sudo ufw delete allow 25565/tcp'
check "rerun" install_felis "$h" install-3
check "it names that rule alone" names_only install-3 'allow 25565/tcp'
check "the printed command works as pasted" paste_rules install-3

say "ufw that admits everything"
on "$h" 'sudo ufw delete allow 25565/tcp; sudo ufw delete allow 30443/tcp; sudo ufw default allow incoming; sudo ufw status verbose'
check "rerun" install_felis "$h" install-4
check "it names no rule" names_none install-4
check "the panel answers" panel_up 300
check "all pods healthy" settled "$h" 300
