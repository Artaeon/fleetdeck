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

The release ledger must already identify the observed predecessor. Importing the
Compose project registers its location and does not attest to a release revision.
A missing current release stops the job before the first host action. For an
existing installation with an empty ledger, use a separately authenticated and
audited inventory procedure once available. Keep the compare-and-set expectation
intact throughout enrollment and execution.

## Bind the operator sessions and staging evidence

Use the v3 maintenance, migration and recovery fields including the explicit
`announce: false`, approved backup and rehearsal checksums. Set `schema_version` to
`4` and add a `qualification` object containing these fields.

| Field | Verifier requirement |
| --- | --- |
| `production_target_id`, `staging_target_id` | Exact enrolled pair of distinct projects. |
| `approved_by`, `executed_by` | Two distinct identities, each encoded as `operator-` plus 64 lowercase hex characters. |
| `staging_receipt_sha256` | Required on production. Omit on the originating staging job. |

The control plane authenticates two distinct human sessions. Bind the designated
executor's immutable identity, manifest, predecessor, rehearsal and pre-approved
backup into the complete request before the first approval. Dispatch requires a
fresh authenticated session matching the designated second operator. An unrestricted
caller choosing two strings cannot authenticate this operation.

The host guard independently verifies a bounded, unexpired operator authorization over
the complete canonical request hash against host-pinned trust. In production it also
verifies the separate staging authority's signature on the successful qualification
and checks the original staging job and exact positive terminal receipt. Both the
control plane and the host require the original receipt's `finished_at` to be within
the preceding seven days and no later than their current time. Signing the same
receipt again cannot extend that interval.
Require the same target pair, predecessor, signed manifest, migration set, three image
references, profile and completed maintenance checks. Pin the staging authority
independently of the operator authority. Verify the signed manifests against the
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
