# Operator maintenance releases on synthetic staging

Schema v3 qualifies a release whose migration requires a verified write freeze.
It accepts only explicitly enrolled staging projects. The staging CI receiver
cannot submit these jobs. Existing v2 jobs retain their existing contract on
ordinary targets. A v3 maintenance target exclusively accepts v3 jobs. The separate
[qualified maintenance protocol](QUALIFIED_MAINTENANCE_RELEASES.md) covers enrolled
three-service production and staging pairs.

## Host enrollment

The existing target needs an observed current release, an exact component to
registry mapping, the reviewed migration service and arguments, and health URLs
which reach the candidate while client writes are fenced. A maintenance target
cannot share its Compose project with another release target in the same config.
The application writers, including the migration service, must be pinned in
`image_repositories`. The database service must be outside the released image set.

```toml
[release.targets.synthetic-example.maintenance]
guard_command = "/usr/local/libexec/synthetic-maintenance-guard"
backup_command = "/usr/local/libexec/synthetic-release-backup"
database_service = "postgres"
migrator_service = "migrate-once"
writer_services = ["api", "worker"]
```

Define the separate one-shot migrator in the host-owned base Compose file,
optionally under the `fleetdeck-maintenance` profile. Only this service receives
the migration identity. FleetDeck pins it to the same signed image digest as
the application's configured `migration_service`, runs it with `--rm --no-deps`
and never adds it to the application startup list. Before approving or freezing,
the guard must independently establish that application writers cannot use or
inherit the migration identity, own the tables, bypass the database fence, or
escalate to the migrator role. Reject any shared database superuser.

Both providers are fixed, root-owned executables with non-writable,
root-owned ancestors. Use separate synthetic credentials and resources.
Restrict the operator transport to the dedicated release command and its
configuration. Protect the independent operator approval and trust roots
from the identity which submits release jobs.

## Request and receipt

Use the existing immutable image, source release, target, job and idempotency
fields with `schema_version: 3`, an explicit expected current release,
`backup.required: true`, `migration.mode: preflight-and-apply`,
`migration.compatibility: maintenance-write-freeze` and
`recovery.mode: operator-recovery-only`. The additional object is

```json
{
  "approval_id": "operator-approval-1",
  "migration_set_sha256": "sha256:<64 lowercase hex characters>",
  "rehearsal_sha256": "sha256:<64 lowercase hex characters>",
  "backup_id": "approved-preflight-backup",
  "backup_manifest_sha256": "sha256:<64 lowercase hex characters>",
  "announce": false
}
```

Pass this object as `maintenance`. The job must contain the entire pinned image
set of its target. `fleetdeck release validate -` returns the request digest.
V3 hashes compact UTF-8 JSON with recursively sorted object keys and preserved
array order. Its validated identifiers and digests are ASCII. Its only numeric
field is the integer version. The operator submits the approved request through
`fleetdeck release apply -`.

The terminal receipt contains `request_sha256` plus `maintenance.approval_id`,
`freeze_verified`, `restore_drill_verified` and `writes_released`. These flags
record acknowledged checkpoints. A false value means the checkpoint was never
confirmed. It does not assert the target's current write state.

## Guard and backup protocol

The guard takes no arguments. Its request and response each contain one JSON
object. Its input fields are `schema_version` (1), `operation`, `project`,
`request_sha256` and the complete `request`. The final three operations also
receive the actual fresh `backup` evidence. The response has `schema_version`
(1), the same `operation`, `project` and `request_sha256`, and `verified: true`.
When a backup is present it must also return its exact `backup_manifest_sha256`.
An error, wrong binding, trailing output or unknown field stops progress.

1. **authorize** independently verifies the protected, unexpired operator
   approval for this exact canonical request. Verify the release signature against
   the trusted publisher, immutable component digests, migration-set digest and
   policy, real running predecessor, prior backup and isolated rehearsal evidence.
   The job submitter cannot create its own evidence. Reject outstanding holds,
   any mismatch, or an approval for another job, operator window or target.
2. **freeze** rechecks the approval and establishes a durable, exclusive fence
   for that target. It covers external and internal writes, including scheduled
   jobs, during migration and candidate startup. Only the dedicated migration
   identity can write. User traffic, workers, restarts or timeouts must never
   clear the fence. Ingress-only maintenance cannot provide this guarantee.
3. FleetDeck stops only the enrolled application writers. It verifies Compose
   labels, stopped container IDs, and that the same database remains running.
   **verify-drain** independently checks that no applicable write sessions or
   transactions remain and that writes stay fenced. A guard may reject an
   environment where the complete writer inventory cannot be established.
4. The dedicated backup provider handles `create-and-verify` using the existing
   [off-server backup contract](RELEASE_JOBS.md#production-backup-provider-contract).
   It returns a fresh backup ID. **verify-restored-backup** requires independent
   isolated restore and migration proof for this frozen snapshot and the signed
   candidate, including the real migration ledger and business invariants.
   The guard must verify the fence is still effective before acknowledging.
5. FleetDeck runs the configured migration and applies only target images. It
   checks all configured health endpoints. **verify-candidate** checks actual
   running image digests, migration results, preserved data, worker/monitor
   health and the continuing fence. Exercise the critical synthetic journeys
   and confirm the update-mail outbox has remained unchanged.
6. **release-writes** atomically verifies the bound target, candidate, fence,
   backup and prior approvals before reopening. It must make repeat observations
   safe, raise an operator alert on uncertainty and never send announcements.

After freeze begins, a failure leaves a persistent target-wide operator hold.
A failed release-writes acknowledgement has error code
`MAINTENANCE_RELEASE_STATE_UNKNOWN`. An interrupted process or a failure to
persist a terminal receipt can leave a running reservation even after reopening.
In both cases reconcile the actual target and guard before making any change.
There is no automatic database restore, image rollback, timer-based unlock or
operator recovery command in this staging feature. Reusing the same job reads
its stored result. A new job cannot take a held target.

After a transport failure, use `fleetdeck release status -` through a fixed
read-only transport. Its input is `{"schema_version":3,"job_id":"…","request_sha256":"sha256:…"}`.
It opens the registry read-only. Only a matching terminal v3 receipt is returned.
A terminal failure is a successful lookup. Running, unknown and mismatched jobs
return an error without a receipt. A status lookup never triggers execution.
