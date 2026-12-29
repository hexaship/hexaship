#!/bin/bash
# Close the runner user's path to services on this machine's loopback (T3, dashboards, etc.).
# Before: everything to "lo" was allowed. After: only DNS to the local resolver (127.0.0.53:53).
# Run: sudo bash harden-loopback.sh (install.sh runs it first)   Revert: sudo bash harden-loopback.sh --revert
# Exits 1 if any check after applying fails.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo"; exit 1; }
F=/etc/nftables-hexaship-runner.conf
RUN_UID=$(id -u ghrunner)
if [ "${1:-}" = --revert ]; then
  [ -f $F.bak-loopback ] && cp $F.bak-loopback $F
else
  [ -f $F.bak-loopback ] || cp $F $F.bak-loopback
  cat > $F.new <<NFT
table inet hexaship_runner {
  chain out {
    type filter hook output priority 0; policy accept;
    meta skuid $RUN_UID oifname "lo" ip daddr 127.0.0.53 udp dport 53 accept
    meta skuid $RUN_UID oifname "lo" ip daddr 127.0.0.53 tcp dport 53 accept
    meta skuid $RUN_UID oifname "lo" counter drop
    meta skuid $RUN_UID ip daddr { 10.0.0.0/8, 100.64.0.0/10, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16 } counter drop
    meta skuid $RUN_UID ip6 daddr { fc00::/7, fe80::/10 } counter drop
  }
}
NFT
  nft -c -f $F.new   # check before it replaces the live file
  mv $F.new $F
fi
nft -c -f $F
nft delete table inet hexaship_runner 2>/dev/null || true
nft -f $F
systemctl restart hexaship-runner-firewall.service
# Proof: the runner user cannot reach T3 on loopback, can still resolve and reach GitHub.
[ "${1:-}" = --revert ] && { echo "reverted"; exit 0; }
bad=0
if sudo -u ghrunner timeout 5 bash -c "</dev/tcp/127.0.0.1/3773" 2>/dev/null; then echo "FAIL: loopback 3773 reachable"; bad=1; else echo "ok: loopback 3773 blocked"; fi
if sudo -u ghrunner getent hosts github.com >/dev/null; then echo "ok: DNS works"; else echo "FAIL: DNS"; bad=1; fi
if sudo -u ghrunner timeout 10 bash -c "</dev/tcp/github.com/443" 2>/dev/null; then echo "ok: github.com:443 reachable"; else echo "FAIL: github.com:443"; bad=1; fi
exit $bad
