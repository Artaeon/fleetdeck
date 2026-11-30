# Notifications and host activity

FleetDeck sends health alerts, SSH activity and scheduled reports to an enrolled Telegram chat. A separate optional reader answers three operational queries in a private chat. Telegram stores bot messages in its cloud. Choose a private destination and neutral host labels for the reports.

## Connect Telegram

Create a bot using Telegram's official BotFather, store its token in your password
manager, and send `/start` to the bot from the intended private chat. Obtain that
chat's numeric ID using the official Bot API `getUpdates` response. Verify the
sender, private chat and a unique pairing message before selecting the ID. Do not
paste token-bearing API URLs into a browser, shell history or third-party service.
Do not delete another integration's webhook to perform discovery.

Create a private JSON credential file outside all project repositories:

```json
{
  "bot_token": "REPLACE_FROM_PASSWORD_MANAGER",
  "chat_id": 123456789,
  "language": "de",
  "timezone": "Europe/Vienna"
}
```

Use mode `0600` (or `0400`). `chat_id` must be a nonzero
number; negative IDs identify groups. Optional `message_thread_id` selects a
forum topic. The destination is always the verified HTTPS Telegram Bot API;
redirects are not followed. Tokens and response bodies never enter delivery
errors. Cards show a severity marker, a bold title, the target, time and any incident ID. Telegram renders the remaining text literally. FleetDeck disables link previews and requests content protection. That protection does not prevent recipients from copying information.

Configure the credential path, not its contents:

```toml
[monitoring]
telegram_config_file = "/run/fleetdeck-monitor/telegram.json"
smtp_config_file = "/run/fleetdeck-monitor/smtp.json"
```

`fleetdeck monitor start` also accepts `--telegram-config` and `--smtp-config`.
For systemd, copy each loaded credential into the service's private
`RuntimeDirectory` using `ExecStartPre=/usr/bin/install -m 0600 %d/telegram.json
/run/fleetdeck-monitor/telegram.json` (one line; use the SMTP filename for email).
The credential mount's permissions can differ from a normal private file. The
runtime copies keep strict provider file checks without depending on those modes.
Use `RuntimeDirectoryMode=0700`; systemd removes these copies when the service stops.
It sends health failures after the configured threshold and subsequent recoveries.
Health transitions use the durable queue described below. Host audit events use
the separate event relay. Neither is an independent external uptime observer.

## Read-only commands in a private chat

| Command | Response |
| --- | --- |
| `/status` | Scan coverage and aggregate findings from the most recently issued report with a confirmed pin. Includes its issue time and flags snapshots older than 26 hours. |
| `/berichte` or `/reports` | Covered dates, last confirmed pin and pending delivery for each edition. Older checkpoints display dates after the next new PDF. An evaluation older than two hours is marked overdue. |
| `/hilfe`, `/help` or `/start` | Available commands. |

Use a dedicated FleetDeck bot in the private chat. The Bot API token grants the holder the bot’s Telegram permissions, including posting and pinning. The local reader account only receives the summary files and its own cursor in addition to that credential. Run one reader per bot token. The reader uses Telegram long polling and requires a bot with no active webhook or competing poller. Enroll a numeric Telegram user ID in a direct conversation. FleetDeck verifies both the sender and the private chat against that same ID. It ignores group, forwarded, edited, stale and unrecognized commands, including commands with arguments. The service limits replies to one every three seconds and checkpoints updates before replying. If delivery of a reply fails, send the query again.

1. Create a dedicated local account and the shared view directory on the reporting host. The example reporting service runs as root. If it uses a dedicated writer account, give that account ownership of this directory.

   ```sh
   sudo useradd --system --user-group --no-create-home --shell /usr/sbin/nologin fleetdeck-telegram-reader
   sudo install -d -m 2750 -o root -g fleetdeck-telegram-reader /var/lib/fleetdeck-telegram-view
   ```

2. Enable PDF delivery and publish the count files from the scheduled reports. The reader only needs these group-readable summaries, its own cursor and its bot credential. Configure the same verified private bot and chat for both services. A destination change hides the old summaries. Group or channel report destinations cannot enroll a command reader for a different chat. [Report configuration](SECURITY_REPORTS.md#telegram-pdfs-and-pins)
3. Set `TELEGRAM_READER_ID=123456789` to the verified private user's ID in a root-owned mode-0600 `/etc/fleetdeck/notifications/telegram-reader.env`. Install the sample unit, then run `systemctl daemon-reload` and `systemctl enable --now fleetdeck-telegram-commands.service`. It reads the root-owned JSON credential through systemd and needs zero supplementary journal, Docker or sudo groups. Its command handler has no shell, deployment or SSH approval operation. [Command reader service](../deploy/notifications/fleetdeck-telegram-commands.service)

### Accept the first live delivery

1. Confirm the report service names the intended private bot credential, enrolled inputs and timezone. Run the existing daily service once at or after its configured issue hour. Its checkpoint prevents a second delivery for a period already completed.
2. Open the document in the enrolled chat and check its first and last covered dates. Verify it appears in the chat’s pinned messages. The reporting host’s `fleetdeck security report-status --delivery-state /var/lib/fleetdeck-briefing-daily/state.json` shows pending work and the last successful handoff. A pin receipt records Telegram’s confirmation at the time of delivery.
3. In the enrolled human account, send `/status`. After the response, allow three seconds and send `/berichte`. Check the counts against the PDF and the period against the pin. The reader’s private cursor records `last_status_reply` and `last_reports_reply` after Telegram accepts the respective replies. An empty field means no successful reply has been recorded by this version. Human receipt is confirmed in the chat.

## Durable health alerts

`monitor start` writes incident state and pending messages together before sending.
By default the private queue is `<state-file>.alerts/state.json`. Override it with
`--alert-state-file /var/lib/fleetdeck-monitor/alerts/state.json`. The containing
directory must be mode `0700`; queue and lock files are `0600`. Include this path
in the service's writable state directory and encrypted backups. Only one monitor
may own a queue. Corrupt or unsupported state stops startup; do not delete the
file to silence that error, because it contains outstanding notifications.

Each channel acknowledges messages independently. Failed sends retry after 30
seconds with exponential backoff capped at 15 minutes, including when every
health check is healthy again. Outage and recovery messages keep their order per
channel. Restarting preserves pending work, thresholds and open incidents. A
removed channel's pending work remains until that channel is restored. Durable
health queues bind channel names to destination fingerprints. Changing the
recipient, webhook, Telegram bot/chat/topic, or SMTP route while that channel
has undelivered messages refuses startup without changing the queue. Restore the
previous verified configuration and finish its backlog before changing targets.
SMTP password rotation and a Telegram token rotation for the same bot keep the
destination. Fingerprints contain no plaintext addresses, webhook URLs or tokens;
the private queue still contains alert text and must remain protected.

Before upgrading a monitor with an older unbound queue, use `monitor deliveries`
to confirm that all pending messages have been delivered using its existing
verified configuration. An older nonempty queue cannot establish its intended
destination and is not silently adopted by the new version. Preserve it and use
the previous verified version/configuration to drain it. Empty queues migrate
automatically. Never delete a queue to bypass this check.

Incident state is bound to the probe URL, HTTP method and expected status, not
only its display name. Reusing a name for a different probe starts a new incident
history; it cannot suppress that probe's first outage or claim that the previous
application recovered. Changing only intervals/timeouts keeps the incident.
Older state without a probe identity is treated as unverified on its first new
observation. This may repeat an outage after the threshold, but never invents a
recovery. Already queued messages remain intact. Current endpoint health is
checked afresh at startup; saved observations are not proof of current health.

Inspect counters without revealing message content, endpoints or credentials:

```sh
fleetdeck monitor deliveries \
  --alert-state-file /var/lib/fleetdeck-monitor/state.json.alerts/state.json
```

The result shows pending alerts and per-channel failed deliveries and next retry
times. Provider errors are recorded as a fixed `delivery_failed` code. The queue
is bounded to 1,024 pending messages / 4 MiB. A storage failure or full queue stops
the monitor unsuccessfully instead of silently acknowledging new incidents.
Monitor process failure, stale health snapshots and backlog from another host.
An external heartbeat must depend on successful fresh checks, not merely a timer
firing. No local queue can report a powered-off VPS by itself.

Delivery is **at least once**: a crash after remote acceptance but before the
local checkpoint can duplicate a message. Provider acceptance is not proof that
a person read it or that an email reached the inbox. The immediate `alert send`
command remains a one-shot operation; callers must handle its nonzero exit.

Test the configured destination explicitly:

```sh
fleetdeck alert send --telegram-config /private/path/telegram.json \
  --target vps-one --title 'Notification test' --message 'FleetDeck is connected.'
```

`alert send` supports Telegram and email simultaneously. It tries every configured
channel and exits unsuccessfully if any channel fails. Do not put credentials or
raw command output in the message. Existing webhook, Slack and Discord health
providers remain available through `monitor start`.

## Inspect outstanding deliveries

Pass the private state files used by your services. Each flag is optional.
The example uses the sample relay and report service paths.

```sh
fleetdeck alert deliveries \
  --relay-state /var/lib/fleetdeck-alerts/state.json \
  --report-state /var/lib/fleetdeck-security-report/delivery.json
```

Add `--health-state` with the monitor's **alert queue** to include endpoint
alerts. The command reads each requested file once and returns JSON grouped by
source. Each item identifies one open channel delivery by message reference,
kind, channel and UTC `pending_since`. Use the reference to correlate channels
and repeated reads. Items with known queue times appear oldest first within
each source. Acknowledged channels disappear. Health alerts also retain the
observation time, which can precede entry into the queue.

Check `coverage` before interpreting an empty list. Older reports tracked
successes only (`legacy_successes_only`). Older pending relay batches lack a
verified recipient set (`legacy_unknown_recipients`). Unknown queue times
appear as `null`. An unreadable requested file makes the command fail. The view
contains no raw journal messages, report bodies, addresses or credentials.
Journal events still waiting to be read enter this view when the relay creates
their batch.

## SSH and FleetDeck activity

On the managed Linux host, enable the minimal local audit projection in each
FleetDeck process's explicit configuration and restart persistent processes:

```toml
[audit]
enabled = true
journal = true
log_path = "/var/log/fleetdeck/audit.log"
```

The journal projection contains only action and success. The normal private audit
file remains available to the operator with its original details. OIDC callback
success and rejection are included. Failed first-factor attempts that never leave
the identity provider require that provider's own monitoring.

Install the example [systemd service](../deploy/notifications/fleetdeck-alerts.service)
with a dedicated unprivileged `fleetdeck-alerts` user. Reading the system journal
requires `systemd-journal` membership; this grants access to other journal records
too, so keep this account dedicated. It needs neither sudo nor the Docker socket.
The example uses systemd credentials and a private state directory. Adapt its
binary path, credential path and neutral server label before enabling it.

The relay includes:

| Source | External notification |
| --- | --- |
| OpenSSH accepted login | Number accepted, observed authentication methods and event time |
| OpenSSH failed authentication or invalid account | `ssh.authentication.rejected` count |
| FleetDeck audit action | Action name plus succeeded/failed count |
| Other scheduled tools | Explicit `fleetdeck alert send` hook |

Only journal records with trusted `_UID=0` and the expected source identifiers are
accepted. Custom non-root FleetDeck services need a separately reviewed source
policy; they are not implicitly trusted. Counts describe log records, not unique
people or network connections. The relay uses the enrolled Telegram language by default. Set `--language de` on `alert watch` to select German explicitly. A key followed by a successful PAM challenge is labeled “zwei Schritte bestätigt” when the journal records both steps for the same SSH connection within five minutes. OpenSSH normally emits its partial public-key success at verbose log level. A final PAM entry by itself is labeled “erster Faktor unbelegt”. The entry does not identify the PAM module or prove a specific hardware token or TOTP method. The relay does not
claim to detect every packet, exploit, root compromise or service outage.

Records are summarized every 30 seconds in batches of up to 1,000. Raw log text,
usernames, addresses, project names, audit details and credentials are excluded.
Use the private journal for incident investigation. A pending batch is persisted
before delivery; successful channels are checkpointed independently. Failed
delivery exits the process so systemd retries after 30 seconds. Journal retention
must cover delivery outages. A crash between provider acceptance and checkpoint
can duplicate a message; delivery is at least once, not exactly once.

The relay records the entire original recipient set before its first send. A
removed channel keeps the batch and its journal cursor pending. Restoring the
same destination resumes delivery. A newly added channel starts with the next
batch. Changing a still-pending recipient makes the relay exit before sending
or advancing the cursor. Before upgrading, drain any pending unbound legacy
batch with its previous verified binary and routing configuration. An idle
legacy relay keeps its cursor through the upgrade.

The first start begins at the current time. Later starts resume the saved cursor.
An invalid/expired cursor fails visibly rather than silently skipping history.
Back up the private relay state and monitor this service from another host. A
failure of this VPS can prevent its local notifier from sending anything.

For a systemd backup job, add an explicit success/failure hook that calls
`fleetdeck alert send` with a fixed title and safe status text. Tools which do not
produce FleetDeck audit events are not automatically covered.

References: [Telegram Bot API](https://core.telegram.org/bots/api),
[bot setup](https://core.telegram.org/bots/tutorial#obtain-your-bot-token).

## Cloudflare challenges and monitoring visibility

A response with `cf-mitigated: challenge` means Cloudflare presented a browser
challenge to the probe. FleetDeck records `failure_kind: cloudflare_challenge`
and leaves `healthy` false, even if that response has the expected HTTP status.
A challenge on a redirect also stops the probe. Ordinary 403 responses remain
failed checks; a Cloudflare server header alone does not establish a challenge.
See [Cloudflare's response detection contract](https://developers.cloudflare.com/cloudflare-challenges/challenge-types/challenge-pages/detect-response/).

After the configured failure threshold, a blocked probe sends a **warning** that
application health is unknown. It does not assert a server outage or send a
recovery notification. A subsequent expected response is required for recovery.
A stable change from blocked to failed checks (or vice versa) updates the alert
after the same threshold. Mixed failures still open an incident. The durable
health queue preserves these transitions through temporary channel failures.

Do not count a challenge as application uptime or broadly disable protection to
make a monitor green. Keep separate public-edge and private application-readiness
checks, with at least one observer outside the managed VPS. A local successful
check cannot establish that the public site is accessible, and a challenged
external probe cannot establish that the origin application is working.

### Admin-panel monitoring view

Point the monitor and dashboard at the same operator-owned state file using their
explicit private configuration:

```toml
[monitoring]
state_file = "/var/lib/fleetdeck-monitor/state.json"
```

An explicit `monitor start --state-file` overrides this setting for that process;
configure the dashboard to read the actual selected file. Without this setting,
the dashboard shows monitoring as unconfigured. Existing monitor defaults remain
unchanged. Keep the file private and grant read access only to the dashboard's
service identity; do not make it world-readable or publish it through a web server.

The **Monitoring** page and authenticated `GET /api/monitor` show named checks,
HTTP status and check time. They omit endpoint URLs, raw errors and response
headers. The endpoint only reads the configured local file; callers cannot select
a path or trigger arbitrary URL probes. A metrics token does not grant access.

Results older than three target intervals plus the request timeout (at least one
minute) are **stale**, never green. Missing results and timestamps over one minute
in the future are **unknown**. Missing, invalid or oversized state files show an
unavailable state instead of an empty healthy overview. The UI refreshes every
15 seconds and clears prior results if that refresh fails. This is the local
monitor's last observation, not historical uptime or a multi-server control plane.

## Investigate a monitored application incident

Open **Monitoring** in the host admin dashboard. The timeline keeps the incident ID across the first alert, changes of diagnosis and the first successful check. Each event shows the target, timestamp, HTTP result, type of check and configured owner. Open incidents at the snapshot time remain visible even when their first event has been evicted or is outside the displayed week. A blocked browser challenge leaves application health unknown.

For a service-operated readiness endpoint, the target configuration can bind a FleetDeck project and an owner alias to an explicit check. Use a public-facing read-only endpoint which performs the checks appropriate for that application and returns a non-sensitive response.

```json
[{"name":"booking-readiness","project":"calendar","owner":"booking-ops","url":"https://calendar.example.test/ready","expected_status":200,"require_json_true":"ready"}]
```

This probe requires the selected top-level JSON boolean to be true in a successful response of at most 64 KiB. A redirect, an HTML login page, a missing field or a string value fails the check. The response body stays out of monitoring state and alerts. The application defines what its readiness result measures. Confirming a new booking requires an application test that actually creates and reads it. Existing status-only targets keep their HTTP contract. Changing a readiness field starts a new probe identity. Registry-based `monitor start` binds its project automatically. For a custom targets file, set `project` explicitly to enable registry details.

Select an incident ID for a bound project to see the most recent retained deployment start and backup source timestamp at or before detection. Later entries are excluded; pruned records are unavailable. A backup record alone gives no proof it was available offsite or restored successfully. An administrator can acknowledge the incident and record a completed rollback, restore or traffic switch. FleetDeck stores the authenticated OIDC subject or the shared `admin-token` identity. Repeating a milestone with the same identity preserves its first timestamp. These records document the operator's account; automatic recovery requires a successful probe.

Read a JSON report from the existing private monitoring snapshot:

```sh
fleetdeck monitor incidents --period day --timezone Europe/Vienna --state-file /private/monitor.json
fleetdeck monitor incidents --period week --timezone Europe/Vienna --state-file /private/monitor.json
fleetdeck monitor incidents --incident FD-112233aabbcc --state-file /private/monitor.json --registry /private/fleetdeck.db
```

Day covers the previous completed local calendar date. Week covers seven completed local dates. A report lists recorded openings, recoveries, transitions, gaps and the incidents open at the snapshot time. Read the snapshot timestamp before acting. A gap begins when a probe result expires and ends at the next observation, or at the snapshot time for a target still stale. Configured schedules, freshly added or removed targets, and clock changes can limit the evidence. Counts describe observed events; a continuous availability percentage requires separate measurement.

The private alert checkpoint retains up to 256 transitions and 128 gaps. The monitor publishes their redacted projection alongside its health snapshot. Eviction and the start of recording limit report coverage. Older snapshots with no history show it as unavailable. Pending notifications retain precedence when the alert state approaches its size limit. The daily and weekly security briefings continue to use security watcher observations. The incident reports are available on demand.
