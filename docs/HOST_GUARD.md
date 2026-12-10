# Detect host changes and operate temporary SSH blocks

This opt-in Linux check compares an approved local inventory with current observations. It runs without a public port. Independent monitoring of its timer, report freshness and notification delivery is essential. A compromised administrator can alter local evidence. Forward important logs to independent protected storage.

## Establish trust

Use an independent console. Inventory both address families, confirm intended Docker publications and check firewall, cloud rules and services against the deployment plan. Test actual reachability from an authorized external vantage point. A listener alone does not establish internet exposure. Include all relevant SSH authorization sources, policy fragments and privileged unit files. Select small regular files or directories. Symlinks and unreadable content make the check incomplete. Keep keys, logs and changing runtime state outside the watched tree unless the intent is to track their exact bytes.

Install and validate the SSH jail first. Run the following in a private root shell. Adjust paths to existing files. Use `--docker=false` only on a host where Docker publications are out of scope. The candidate contains sensitive paths, addresses and hashes. The tool never learns a trusted baseline from a previous scan.

```sh
umask 077
install -d -m 0700 /etc/fleetdeck/guard /var/lib/fleetdeck-host-check
cd /etc/fleetdeck/guard
candidate=$(mktemp ./candidate.XXXXXXXX)
fleetdeck security host-baseline --watch /etc/ssh/sshd_config \
  --watch /etc/ssh/sshd_config.d --watch /etc/pam.d/sshd \
  --watch /etc/sudoers --watch /etc/sudoers.d > "$candidate"
```

Stop on failure. Compare the candidate with independently approved configuration, including each administrator's effective public key files. Save the previous approved file and the review decision off host. Only after approval run the following in that same shell.

```sh
mv "$candidate" approved.json
fleetdeck security host-check --baseline /etc/fleetdeck/guard/approved.json \
  --state-dir /var/lib/fleetdeck-host-check --fail-on-findings
```

Use separate, private, absolute directories without symlink aliases. Keep trusted parents protected against writes. Reports use mode 0600. The newest evidence is in `latest.json`. The last 64 changes, including bounded examples, are in `history.json`. A changed hash covers bytes, owner, group and mode. The scan covers non-loopback TCP listeners, UDP bindings and running Docker port mappings. It can miss short-lived changes, an unexpected process replacing another on the same socket, other network namespaces, forwarding rules and unmonitored persistence. An unreadable source, unsupported format or unknown SSH jail state yields an error. Complete findings are reported with exit zero unless `--fail-on-findings` is set.

## Schedule and deliver

Review the [unit](../deploy/security/fleetdeck-host-check.service) and [timer](../deploy/security/fleetdeck-host-check.timer). Adapt the executable, configuration and a non-sensitive unique server label. Add `--language de` for German text. Configure the [private channels](NOTIFICATIONS.md) in the selected file. Access to the Docker socket is privileged even with systemd restrictions. The service needs the host network namespace and read access to every watched path. Keep the queue directory writable only by the service.

Install the reviewed units in `/etc/systemd/system`, run `systemd-analyze verify` on both files, reload systemd, run the service once and inspect the private result. Enable the timer with `systemctl enable --now fleetdeck-host-check.timer` after testing. It normally runs about two minutes after completion. Alert independently on failed units or stale reports. To withdraw, stop and disable the timer and preserve state.

With `--notify`, changes and recovery share an incident number. Repeated identical checks stay quiet. A partial scan keeps the incident open. Delivery state is private and bound to the configured destination. A pending delivery makes the one-shot check exit nonzero and the timer retries. Keep the queue through upgrades. Review undelivered entries before changing destinations. A crash during a provider handoff can repeat a message. Reconcile by incident and time. Only fixed explanations, counts, label and message metadata go to the recipient. The [SSH journal relay](OPERATOR_NOTIFICATIONS.md) covers individual access events separately.

## Temporary bans with Fail2ban

Review the [optional jail example](../deploy/security/sshd-fail2ban.local.example) against [upstream jail settings](https://github.com/fail2ban/fail2ban/blob/master/config/jail.conf). Retain stronger local policy. Match the real SSH ports and journal backend. Validate the firewall action for IPv4 and IPv6, including a nonstandard port. Keep a tested independent console. Avoid broad exemptions or blocking a shared recovery address. The example uses five matching failures in ten minutes, an initial fifteen-minute ban and increasing repeat bans capped at four hours.

Validate the merged configuration with `fail2ban-client -t` before reload. Inspect `fail2ban-client status sshd` and effective packet rules. From a separate disposable source exercise threshold, expiry and recovery with a second working administrative path. An authorized operator can lift a mistaken ban with `fail2ban-client set sshd unbanip "$REVIEWED_IP"`. A nonzero jail count records what Fail2ban reports. Independently test enforcement. CI uses a recording action with synthetic logs for threshold and expiry. A separate disposable network namespace tests actual nftables denial and release over both address families, including a second administrator source and an unrelated port. Neither exercise validates an individual deployment.

## Respond to a suspected compromise

Verify through a trusted channel, capture the timestamp, sessions, journal and evidence off host, contain affected credentials and isolate through the provider if warranted. Preserve recovery access. Investigate successful logins separately from blocked attempts. Avoid automatically banning a successful unfamiliar login or copying a suspect system to another server. Rebuild from trusted media, rotate exposed secrets and validate data before restoring traffic. Close the incident after review. A matching baseline alone cannot establish that the system is clean.
