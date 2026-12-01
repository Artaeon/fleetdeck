# Qualified three-service maintenance releases

Schema v4 supports an explicitly paired production and synthetic staging project with
the `standard-core` profile. The staged predecessor, candidate and all three image
digests must match the intended production transition. Qualify through the protected
operator transport with `fleetdeck release validate -`, `release apply -` and
`release status -`. The CI receiver refuses maintenance jobs.

## Enroll one project

Configure the exact `api`, `web` and `core` repositories and three separate health
URLs in the existing release target. Set `profile` and `health_profile` to
`standard-core` and `migration_service` to `api`. Enroll the database, complete
writer set, dedicated one-shot migrator and two distinct fixed provider commands as in
[staging maintenance](STAGING_MAINTENANCE_RELEASES.md). Use a separate Compose project,
database, keys, mail sink, state directory and providers for synthetic staging.
Keep synthetic fixtures off the production database.

Add the following to the staging target. On the separate production target, put the same
two IDs under that target's own `maintenance.qualification` table.

```toml
[release.targets.example-stage.maintenance.qualification]
production_target_id = "example"
staging_target_id = "example-stage"
```

The target ID and Compose project must be identical and match their side of the pair.
Production also requires the existing host-level production policy and HTTPS health
endpoints. Root-owned target-specific providers must be deployed before enrolling the
target. The enrolled project exclusively accepts qualified maintenance jobs.
Receipt recovery uses the schema version, job ID and request hash stored by FleetDeck.

## Enroll the observed release of an existing installation

A host administrator can adopt the observed predecessor of an existing production
project through `fleetdeck release enroll-existing -`. Use a v4 request for
the separately approved upcoming transition. This administrative command uses
the system host configuration by default and requires root. Keep the command
outside the Manager and CI sudo/SSH grants.

1. Inspect the running project. Register its actual path using the normal
   `fleetdeck import` command if needed. Import alone registers only the project.
2. Enroll the exact production/staging pair and explicitly enable
   `allow_inventory_enrollment = true` in the **production target's**
   `maintenance.qualification` table. This initial enrollment is opt-in per target.
3. Independently approve the complete v4 job and the additional permission
   `allow_inventory_enrollment: true` in the signed host approval. Use the same
   independent successful staging qualification required for production apply.
4. Submit the immutable job on stdin. The executor rehashes it and calls the
   target's protected guard with `schema_version: 2` and `operation: observe-current`.
   The input contains the full request, its hash and the fixed project. The
   host guard observes the signed predecessor, all three running image digests,
   current migration set and database identity. This operation must perform only
   reads against workloads. It neither freezes the target nor consumes the
   subsequent release approval.
5. The proof includes `verified`, `qualification_verified`,
   `allow_inventory_enrollment`, `approval_valid_until`, `staging_receipt_sha256`,
   `previous_release_id`, `previous_manifest_digest`, `previous_migration_set_sha256`,
   `database_identity_sha256` and `previous_images`. Include the envelope version,
   operation, project and request hash. Each image uses the usual component and
   immutable reference fields. The database identity is the SHA-256 of UTF-8
   `system_identifier/oid`. The UTC validity deadline comes from the signed approval.
6. FleetDeck rechecks the registered project, validity and empty release inventory
   under an immediate SQLite transaction. It inserts the predecessor with its
   own manifest digest together with an append-only receipt and the complete
   triggering request. Any active job, unresolved/ambiguous history, existing
   current release, conflicting registration or previously dispatched enrollment
   request rejects the operation. A replay of this exact enrollment reads its
   original receipt even after its approval expires and a normal release advances
   the target. Store the returned receipt as historical inventory evidence.
7. Apply the authorized release separately through the normal guarded release
   path. Enrollment creates no deployment job and never selects the candidate as
   the current release. Disable the target's inventory-enrollment opt-in when
   the enrollment is complete.

## Bind the operator sessions and staging evidence

Use the v3 maintenance, migration and recovery fields including the explicit
`announce: false`, approved backup and rehearsal checksums. Set `schema_version` to
`4` and add a `qualification` object containing these fields.

| Field | Verifier requirement |
| --- | --- |
| `production_target_id`, `staging_target_id` | Exact enrolled pair of distinct projects. |
| `approved_by`, `executed_by` | Authenticated identities encoded as `operator-` plus 64 lowercase hex characters. Distinct by default. |
| `approval_mode` | Omit for two operators. The explicitly scoped `single-operator` mode requires identical authenticated identities. |
| `staging_receipt_sha256` | Required on production. Omit on the originating staging job. |

By default the control plane authenticates two distinct human sessions. Bind the designated
executor's immutable identity, manifest, predecessor, rehearsal and pre-approved
backup into the complete request before the first approval. Dispatch requires a
fresh authenticated session matching the designated second operator. An unrestricted
caller choosing two strings cannot authenticate this operation.

For a named one-release exception, configure all three keys under that exact
target's `maintenance.qualification` table: `single_operator_release_id`,
`single_operator_manifest_digest`, and `single_operator_valid_until`. Use the
signed release ID, its full SHA-256 manifest digest and an RFC3339 UTC deadline
ending in `Z`. The two-hour window immediately preceding that deadline applies
to each runtime phase. When the same person approves and dispatches, authenticate
that person for both actions and explicitly bind `approval_mode: "single-operator"`
in the signed authorization and full request. The approver and executor IDs must
match exactly. The scoped exception does not authorize another release or target.
The enrolled predecessor binds the transition to its original state. The ledger
rejects a second single-operator job for a release already successfully deployed
on that target. The original job remains replayable for its receipt. Remove the
exception after this transition.

The host guard echoes `approval_mode: "single-operator"` in every successful
operation response, including `observe-current`. The inventory authorization
deadline must also fit within the host's configured deadline. Every terminal
single-operator result contains `maintenance.approval_mode`. Two-operator
requests, guard responses and receipts omit these optional fields. Compare the
mode in the originating staging request with its own terminal receipt when
verifying production qualification. Each environment uses its own approvals.
Both modes require independently verifiable staging evidence, a full restore,
business validation, mail checks and recovery holds.

The host guard independently verifies a bounded, unexpired operator authorization over
the complete canonical request hash against host-pinned trust. In production
it checks the original staging job and exact positive terminal receipt. The
two-operator path verifies the separate staging authority's signature. A
single-operator deployment with co-hosted stages can instead require byte-for-byte
canonical equality with the terminal receipt obtained directly from the protected
FleetDeck status interface. That endpoint must read the authoritative staging
execution journal using the original job ID and request hash. A supplied receipt
file by itself cannot authorize production. Both the
control plane and the host require the original receipt's `finished_at` to be within
the preceding seven days and no later than their current time. Signing the same
receipt again cannot extend that interval.
Require the same target pair, predecessor, signed manifest, migration set, three image
references, profile and completed maintenance checks. Pin the signed staging
authority or authoritative host journal independently of the operator authorization. Verify the signed manifests against the
expected release signer and verify the actual running predecessor before freezing.

The receipt digest uses compact UTF-8 JSON with keys recursively sorted and array
order preserved, over the complete terminal JSON object. Preserve timestamp strings
verbatim including fractional seconds, omitted fields and the integer encodings.
Hash without a trailing newline. The original staging job must hash to the receipt's
`request_sha256`. Validation, operator approval, signer verification and the durable
job receipt protect different parts of this chain.

## Host providers and recovery

The phase order, database separation, labels, durable write fence, full restore,
operator recovery and read-only status interface follow the
[staging maintenance protocol](STAGING_MAINTENANCE_RELEASES.md). For v4 both
provider request/response envelopes use `schema_version: 2`.

- The guard receives the unchanged full request, canonical request hash, fixed
  project, operation and the backup evidence on the three post-backup operations.
  Each affirmative response also requires `qualification_verified: true`. On
  production it must echo the exact `staging_receipt_sha256`. Omit this field on
  staging. Omit `backup_manifest_sha256` before the fresh backup exists.
- The backup operation `create-and-verify` receives the original identity fields
  plus `request_sha256`, `approval_id` and `job_id`. Verify them against the
  root-owned drained state before touching the database. Echo all three, target and
  release in the verified response. Acquire a fresh encrypted backup and read back
  its artifacts from independent storage. Its ID and manifest hash must both differ
  from the earlier approval backup. Restore the downloaded archive in isolation,
  apply the exact signed migrations there and compare the prior business records
  before allowing the live migration.
- Keep writes fenced across service restarts and all three candidate health checks.
  The host guard verifies original row values, the migration ledger, absence of new
  maintenance mail and application-level reads against the actual database before
  reopening writes. Perform production checks with an existing scoped read-only
  identity. Synthetic operator approvals and test receipts stay in staging.
- An error after a possible freeze retains the target reservation for manual recovery.
  Failure while opening writes records an unknown state. FleetDeck never restores
  just the old application images over a migrated database. Reconcile any lost
  response via `release status -` with the original v4 selector. Preserve every
  terminal receipt including failures for audit.
