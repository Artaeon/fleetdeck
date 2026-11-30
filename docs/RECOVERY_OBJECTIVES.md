# Application recovery objectives

An operator enrolls a project with an owner, a business transaction and time targets. The dashboard project overview and `fleetdeck recovery report [PROJECT]` show the latest recorded exercise against the current policy. Add `--recovery` to `fleetdeck security report` to include enrolled applications in the configured text, JSON or calendar PDF edition. Use neutral project and team labels suitable for the report recipients.

```toml
[recovery]
directory = "/var/lib/fleetdeck/recovery"
[recovery.projects.status-pilot]
owner = "status-ops"
probe = "status-page"
rto = "5m"
rpo = "5m"
max_age = "192h"
uploads = true
```

## Recording a drill

1. On the primary, create a synthetic record through the app and read it back. Upload and download a fixture when the service stores files. Record an independent SHA-256 digest for each acknowledgement. Stop writers, mark the consistent recovery point, create and verify a native FleetDeck backup, and send an encrypted copy to the independent standby. Record any later acknowledged probe writes before fencing the primary.
2. On the standby, register the backup against the expected manifest digest and restore it. Read the original records and files through the app, then create and read back a fresh transaction. Use synchronized clocks. Measure from the primary outage through the confirmed read and write, including the handoff.
3. On the reporting host, collect the two files from trusted adapters over authenticated transport. Store them with mode 0600 in a private directory. Assess or record the exercise with the CLI.

```sh
fleetdeck recovery assess status-pilot --source /private/drill/source.json --restored /private/drill/restored.json --record
fleetdeck recovery report status-pilot
```

Both JSON files carry `project`, `probe`, `manifest_sha256` and `outage_ms`. The source adds `source_host` (SHA-256 of a distinct boot identifier), `checkpoint_ms` and `expected`. Each expected item has a neutral `id`, a `kind` of `record` or `upload`, `confirmed_ms` and `sha256`. The standby adds `standby_host`, `read_ms`, `write_ms`, `write_expected_sha256`, `write_observed_sha256` and an `observed` map from item ID to digest. Use the literal `missing` only after a successful authoritative absence check. Omit an observation if its lookup was inconclusive. Use a uniquely identifiable new write. Timestamps are Unix milliseconds. The adapters and evidence collection are trusted inputs. Keep original application data and credentials out of evidence.

RTO measures time until a new write is read back. RPO is evaluated against the age of the **verified consistent checkpoint** at outage. Missing or changed pre-checkpoint data fails the overall result independently of either time limit. An acknowledged post-checkpoint write may be lost within the time target. FleetDeck counts those observed losses separately. The coverage is limited to the configured probe inventory. A missing, invalid or expired receipt cannot yield a passing report. A drill that aborts before producing a receipt fails CI. The dashboard dates its last completed measurement.

The two-host GitHub workflow exercises Easy!Appointments bookings and Uptime Kuma status pages with an uploaded PNG. It deletes a restored booking and withholds a restored PNG on the disposable standby as negative controls. The intact run is recorded before each negative control. Both real measurements are also evaluated against one-millisecond budgets to check the time-overrun verdicts. Local or production installations must run their own adapters for their data, load and failover path. The default-branch workflow runs Tuesdays at 03:17 UTC. Pull requests touching the drill run it before merge. Download the `recovery-assessments` artifact for per-application results. Both runners pre-pull images and the encrypted backup reaches the standby before the outage. The exercise measures recovery on a prepared standby.
