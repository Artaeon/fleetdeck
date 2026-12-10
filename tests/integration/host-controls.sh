#!/usr/bin/env bash
# Disposable Linux CI only. No listener is started, no firewall rules changed.
set -euo pipefail
umask 077
bin=${FLEETDECK_BINARY:?}
d=$(mktemp -d)
client() { fail2ban-client -c "$d/conf" -s "$d/f.sock" -p "$d/f.pid" "$@"; }
cleanup() { client stop >/dev/null 2>&1 || true; rm -rf "$d"; }
trap cleanup EXIT
ssh-keygen -q -t ed25519 -N '' -f "$d/fixture"
fp=$(ssh-keygen -lf "$d/fixture.pub" | awk '{print $2}')
"$bin" server operator-plan --user operator --public-key "$d/fixture.pub" --fingerprint "$fp" --output "$d/review"
{ echo 'UsePAM yes'; cat "$d/review/sshd.review"; } > "$d/sshd"
mkdir -p /run/sshd
/usr/sbin/sshd -T -f "$d/sshd" -h "$d/fixture" -C user=operator,host=localhost,addr=192.0.2.3 > "$d/effective"
"$bin" server operator-check --user operator < "$d/effective"
if sed 's/^authenticationmethods .*/authenticationmethods publickey/' "$d/effective" | "$bin" server operator-check --user operator; then exit 1; fi

# Exercise real sshd filtering and expiry in a private Fail2ban instance.
# The action just appends a receipt. It cannot change packet handling.
cp -R /etc/fail2ban "$d/conf"
rm -f "$d/conf/jail.local" "$d/conf/jail.d/"*
cp deploy/security/sshd-fail2ban.local.example "$d/conf/jail.d/10-access.local"
touch "$d/auth.log"
cat > "$d/conf/fail2ban.local" <<EOF
[Definition]
logtarget = $d/log
dbfile = None
EOF
cat > "$d/conf/action.d/receipt.conf" <<EOF
[Definition]
actionban = echo ban-<ip> >> $d/receipt
actionunban = echo release-<ip> >> $d/receipt
EOF
cat > "$d/conf/jail.d/99-test.local" <<EOF
[sshd]
backend = polling
logpath = $d/auth.log
action = receipt
ignoreip = 192.0.2.20
bantime = 6
bantime.increment = false
EOF
client -t
client start
test "$(client get sshd maxretry)" = 5
test "$(client get sshd findtime)" = 600
line() { printf '%s demo sshd[123]: %s for operator from %s port 4567 ssh2\n' "$(date '+%b %e %T')" "$1" "$2" >> "$d/auth.log"; }
for i in 1 2 3 4; do line 'Failed password' 192.0.2.10; done
for i in 1 2 3 4 5 6; do line 'Failed password' 192.0.2.20; line 'Accepted publickey' 192.0.2.30; done
sleep 3
test ! -s "$d/receipt"
line 'Failed password' 192.0.2.10
for i in $(seq 1 30); do if grep -q '^release-192.0.2.10$' "$d/receipt" 2>/dev/null; then break; fi; sleep 1; done
printf 'ban-192.0.2.10\nrelease-192.0.2.10\n' | diff -u - "$d/receipt"

# Use the private socket for the real CLI check. Keep traffic local.
mkdir "$d/bin" "$d/watch"
real=$(command -v fail2ban-client)
printf '#!/bin/sh\nexec "%s" -s "%s/f.sock" "$@"\n' "$real" "$d" > "$d/bin/fail2ban-client"
chmod 0700 "$d/bin/fail2ban-client"
export PATH="$d/bin:$PATH"
printf '[audit]\nenabled=false\n[server]\nbase_path="%s"\n' "$d" > "$d/config.toml"
cli() { "$bin" --config "$d/config.toml" security "$@"; }
cli host-baseline --watch "$d/watch" > "$d/approved.json"
cli host-check --baseline "$d/approved.json" --state-dir "$d/state" | grep 'unknown=0'
echo changed > "$d/watch/key"
cli host-check --baseline "$d/approved.json" --state-dir "$d/state" | grep 'changed=1'
test "$(stat -c %a "$d/state/latest.json")" = 600
echo 'Personal SSH policy, bounded bans, exemption, recovery and private host checks passed.'
