# shellcheck shell=bash
# ufw IMAGE: an Ubuntu or Debian host whose ufw admits nothing but ssh; the installer adds its rules and the uninstaller takes them back.
h=host1

rules_of() { root "$h" 'ufw show added' | tee /dev/stderr; }

# added_only LOG RULE... wants exactly these rules in the output of the installer.
added_only() {
  local log="$1"
  shift
  { grep -oE 'added a rule to ufw: .*' "$OUT/$log.log" || true; } | sed 's/^added a rule to ufw: //' | sort | tee /dev/stderr \
    | cmp - <([ "$#" = 0 ] || printf '%s\n' "$@" | sort)
}

machine "$h" "$1" 11 8192 4 60G
prepare_host "$h"
use_host "$h"
rules_of > "$OUT/rules-before.txt"

say "ufw with nothing but ssh"
check "install" install_felis "$h" install-1
check "it names every rule it added" added_only install-1 'allow 30443/tcp' 'allow 25565/tcp' 'allow from 10.42.0.0/16' 'allow from 10.43.0.0/16'
rules_of
root "$h" 'ufw status verbose'
check "the panel answers" panel_up 300
check "all pods healthy" settled "$h" 420
check "first run" first_run install-1
check "the game port answers" within 120 ping_mc "$(ip_of "$h")"
check "create a server" felis mksrv alpha
never_idle alpha
check "start it" awake alpha
check "doctor" within 300 doctor "$h"

say "a rule goes missing later"
on "$h" 'sudo ufw delete allow 25565/tcp'
check "rerun" install_felis "$h" install-2
check "it adds that rule alone" added_only install-2 'allow 25565/tcp'

say "the administrator's own rules for the same ports"
on "$h" 'sudo ufw delete allow 25565/tcp; sudo ufw delete allow 30443/tcp; sudo ufw allow 25565; sudo ufw deny 30443/tcp'
check "rerun" install_felis "$h" install-3
check "it adds no rule" added_only install-3
rules_of > "$OUT/rules-own.txt"
check "the denied port stays denied" grep -Fx 'ufw deny 30443/tcp' "$OUT/rules-own.txt"
on "$h" 'sudo ufw delete deny 30443/tcp'

say "ufw that admits everything"
on "$h" 'sudo ufw default allow incoming; sudo ufw status verbose'
check "rerun" install_felis "$h" install-4
check "it adds no rule" added_only install-4
check "the panel answers" panel_up 300
check "all pods healthy" settled "$h" 300
on "$h" 'sudo ufw default deny incoming'

say "a worker's address"
check "allow it" on "$h" 'sudo felis node allow-peer 192.0.2.10'
check "allow it twice" on "$h" 'sudo felis node allow-peer 192.0.2.10'
check "both ports are open to it" test "$(rules_of | grep -c 'from 192.0.2.10 to any port')" = 2
check "allow a controller" on "$h" 'sudo felis node allow-controller 192.0.2.11'
check "four ports are open to it" test "$(rules_of | grep -c 'from 192.0.2.11 to any port')" = 4
check "revoke the worker" on "$h" 'sudo felis node revoke-peer 192.0.2.10'
check "its rules are gone" test "$(rules_of | grep -c 'from 192.0.2.10')" = 0

say "uninstall"
check "uninstall but keep k3s" uninstall_felis "$h" uninstall-1 "--keep-k3s --yes"
check "the networks of k3s stay open" test "$(rules_of | grep -cE 'from 10.4[23].0.0/16')" = 2
check "uninstall with everything" uninstall_felis "$h" uninstall-2 "--purge --remove-k3s --yes"
check "only what the administrator added is left" diff <(rules_of) <(cat "$OUT/rules-before.txt"; echo 'ufw allow 25565')
