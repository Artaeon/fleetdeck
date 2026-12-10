# Operator notifications

An SSH relay and a security timer answer different questions. The relay reports events from the local system journal. The timer inspects the installed software and running containers. Neither grants access, installs updates or restarts services.

## SSH activity

Every relay uses the operator summary. To add trusted profiles and a local timezone, set `FLEETDECK_ALERT_POLICY` in the relay's systemd unit to an absolute file path. The file and all parent directories must be root-owned and protected against group and public writes. Allow the relay account to read the file. The policy changes the wording and classification of notifications. It has no effect on SSH authentication.

```json
{"language":"de","timezone":"Europe/Vienna","profiles":[]}
```

An empty list is useful. Successful key logins then ask the operator to identify the session. A service profile contains an exact `account`, its OpenSSH SHA-256 `fingerprint`, a `purpose` of `monitoring` or `backup` and an array of exact IPv4 or IPv6 `sources`. Take these from the approved SSH enrollment. A log observation alone cannot establish trust. Private operational profiles belong outside the repository.

The account, key and source must all match before a connection is described as expected. A changed source produces a warning. A successful interactive session is still reported. Two authentication steps are reported only when their evidence matches the same connection. Individual PAM messages and key discovery lines do not count as additional logins. Addresses, account names, fingerprints and raw journal messages stay on the host. A backup connection does not establish that a backup succeeded.

## Update notifications

Set `FLEETDECK_ALERT_LANGUAGE=de` in the security service for German notifications. The message separates distinct critical/high vulnerability IDs from runtime configuration findings, available OS packages, an outstanding reboot and incomplete checks. A vulnerability appearing in several images is counted once at its highest observed severity. An unsupported image operating system is reported separately. An unsuccessful provider delivery remains eligible for retry.

Stable release tracking is the default. Use `--release-candidates` to compare against published stable releases and numbered release candidates. Use `--source-branch` for development builds. A separately deployed notifier can take the measured build from the root-owned `/usr/local/bin/fleetdeck` using `--installed-cli`. The two release channels are mutually exclusive.

## Verification and rollback

1. Preserve the running binary, the effective service commands and the existing checkpoint paths. Take a consistent backup of the application database before replacing the main CLI.
2. Run `fleetdeck alert check-config` with the service's own config, credentials and policy. This checks provider bindings locally without sending a message. Run `fleetdeck security release-status --release-candidates` for an installation on the candidate channel.
3. Restart only the affected event relay. Leave unrelated report commands and scheduled jobs on their original binaries. Verify its process, restart counter, queue state and timer. Check the first real event with a known time.
4. To roll back, restore the previous executable and systemd configuration. Keep the latest live checkpoint and pending deliveries. Rewinding an old checkpoint can duplicate notifications.

For automatic OS installation and maintenance releases see [Host maintenance](HOST_MAINTENANCE.md) and [Qualified maintenance releases](QUALIFIED_MAINTENANCE_RELEASES.md).

## Read a notification

Check the server label, time and next action. A direct root session is critical. Successful and rejected SSH events remain distinct even in one reporting interval. The rejection does not explain the success. Identify an unexpected login through an independent console. Inspect the private journal for the account and source. An interactive step alone cannot prove the preceding factor. Portal sign-in outcomes and denied device bindings can also reach the relay when journal auditing is enabled.

Security notifications compare counts with the last successfully delivered notice for that channel. An incomplete check needs follow-up. Delivery failures can leave different channels with different prior counts. Change summaries describe the current scan. A transient finding between scans can go unobserved. See [host changes and incidents](HOST_GUARD.md) for a separate persistent incident queue.

## Preview without sending

These examples need no credentials, configuration or network. Choose `ssh`, `monitoring`, `restore`, `port`, `access`, `blocked`, `incomplete` or `recovery`. Select `de` or `en`. HTML email uses the same escaped content as the text alternative. Telegram output includes message entities with UTF-16 offsets.

```sh
fleetdeck alert preview --language de --scenario access --format email > preview.html
fleetdeck alert preview --language en --scenario incomplete --format telegram
```
