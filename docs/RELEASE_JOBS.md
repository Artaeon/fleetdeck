# Bounded release jobs

FleetDeck can validate and apply versioned release jobs whose container images
are fixed by digest. The contract is designed for a trusted control plane that
already made its rollout decision. It is not a general remote-shell API.

## Safety boundary

- Job schema version `2` rejects unknown fields.
- A job contains no command, path, hostname, health URL or credential.
- Every image uses `registry/repository@sha256:...`; tags are rejected.
- Target, environment, profile, Compose filename, migration arguments and
  health URLs are selected from the operator-owned FleetDeck configuration.
- Health retries are bounded independently by an attempt limit and an overall
  timeout; cancellation interrupts both requests and retry waits.
- Identical idempotency keys replay the stored result without side effects.
- Reusing a key with different content is rejected.
- Only one release job may run on a target at a time.
- The expected current release is compared before any runtime action.
- Preflight uses a private temporary Compose override outside the project tree
  for candidate validation and image resolution. The runtime directory must be
  root-owned, mode `0700`, absolute and free of symlinks or unsafe ancestors.
- Preflight removes its override before backup creation. Cleanup failure stops
  the release before the backup provider can run.
- Candidate pulls and the final Compose apply are restricted to the exact
  components named in the validated job. Apply uses `--no-deps`; it does not
  reconcile PostgreSQL, workers or other unrequested services and does not run
  a broad orphan cleanup.
- A production job must request a backup. The built-in Compose adapter remains
  production-disabled until a verified production backup provider is wired.
- A production migration must be attested as `online-expand-contract`, and its
  automatic recovery mode must be `runtime-only`. FleetDeck never restores an
  older database snapshot as part of an automatic release rollback.

The request contract deliberately separates validation by environment:

| Environment | Migration compatibility | Recovery mode |
| --- | --- | --- |
| staging | `unreviewed`, `online-expand-contract`, `maintenance-write-freeze`, or `not-applicable` for no migration | `manual` |
| production | `online-expand-contract`, or `not-applicable` for no migration | `runtime-only` |

The CLI accepts job JSON over stdin so private runtime data does not appear in
process arguments:

```sh
fleetdeck release validate - < release-job.json
fleetdeck release apply - < release-job.json
```

## External target configuration

Keep real values in `/etc/fleetdeck/config.toml`, the FleetDeck data directory
or your secret-management workflow. This public example is deliberately
non-functional:

```toml
[release]
enabled = true
allow_production = false
# Required before allow_production may be enabled. The command is selected by
# this root-owned configuration, never by a release job.
production_backup_command = "/usr/local/sbin/fleetdeck-release-backup"

[release.targets.synthetic-example]
project = "synthetic-example"
environment = "staging"
profile = "standard"
compose_file = "docker-compose.yml"
migration_service = "api"
migration_args = ["app", "migrate", "apply"]
health_profile = "http-standard"
health_urls = ["https://staging.example.com/health"]
health_max_attempts = 30
health_retry_interval = "2s"
health_timeout = "120s"
```

All configured URLs must return a 2xx response in the same attempt. A failed
request or non-2xx response retries the complete configured set. The result
records how many attempts were used, while response bodies and network details
remain outside the immutable job result.

The readiness bounds are deliberately finite:

- `health_max_attempts`: 1–60; omitted or `0` preserves the original single
  immediate attempt;
- `health_retry_interval`: 100 ms–30 s; omitted defaults to 2 s;
- `health_timeout`: 1 s–10 min for the complete health stage; omitted defaults
  to 10 s;
- when more than one attempt is configured, the retry interval must be shorter
  than the overall timeout.

The maximum-attempt limit can end the stage before the timeout. Conversely,
the overall timeout can cancel an in-flight request or wait before all attempts
are used. Exhaustion remains fail-closed with `HEALTH_FAILED`; a later retry
must use a new job ID and idempotency key unless it is an exact replay of an
already stored result.

`allow_production` is a second, independent switch. Enabling it also requires
an absolute `production_backup_command`. FleetDeck resolves that executable,
requires it to be a root-owned regular file that is executable and not
group/world-writable, and invokes it without command-line arguments. The
provider must prove a fresh, encrypted, integrity-checked off-server backup
before FleetDeck performs any migration or image change.

FleetDeck writes the temporary candidate override below
`/run/fleetdeck/release-preflight`, outside every allowlisted project. The
release executor must run as root; FleetDeck creates the directory as needed
and fails closed if its ownership, permissions, ancestry or resolved path are
unsafe. A hard process termination may leave an ephemeral file in `/run`, but
it cannot enter a later project backup or replace a durable release override.

FleetDeck removes the temporary override after preflight and before calling the
backup provider. The provider therefore observes the pre-release runtime rather
than candidate image references. Only the later apply stage creates the
durable, job-specific Compose override used for migration and rollout. Pulling
immutable candidate images during preflight is component-scoped and does not
change running services. The apply stage also addresses only those components
with `docker compose up -d --no-deps`; an unrelated database or auxiliary
service remains outside the release job even if it is declared in the same
Compose project.

### Production backup provider contract

FleetDeck sends one bounded JSON object to the configured command over stdin:

```json
{
  "schema_version": 1,
  "operation": "create-and-verify",
  "release_id": "release-example",
  "manifest_digest": "sha256:1111111111111111111111111111111111111111111111111111111111111111",
  "target_id": "production-example",
  "project": "production-example",
  "environment": "production"
}
```

The provider must return exactly one JSON object on stdout (maximum 64 KiB):

```json
{
  "schema_version": 1,
  "release_id": "release-example",
  "target_id": "production-example",
  "backup_id": "backup-018f1f4d",
  "manifest_sha256": "sha256:2222222222222222222222222222222222222222222222222222222222222222",
  "verified": true,
  "encrypted": true,
  "offsite_verified": true
}
```

Unknown fields, trailing JSON, identity mismatches, malformed identifiers,
non-zero exits, oversized output, missing integrity evidence, unencrypted
backups, and backups without confirmed off-server persistence all fail closed.
Provider stderr is discarded so a backup tool cannot leak credentials into
the immutable release result. The provider remains responsible for creating
the archive, verifying its content, encrypting it before transfer and proving
that the remote copy is retrievable.

If applying images/migrations or the post-deploy health gate fails after that
backup, FleetDeck invokes the same fixed command again with
`operation=restore-runtime-and-verify`, the exact `backup_id` and its manifest
digest. The provider must start the previous immutable runtime, preserve the
current database state, verify the complete target and return:

```json
{
  "schema_version": 1,
  "release_id": "release-example",
  "target_id": "production-example",
  "backup_id": "backup-018f1f4d",
  "mode": "runtime-only",
  "restored": true,
  "health_verified": true
}
```

Production remains failed after a successful runtime recovery (the original
apply or health error stays visible), but the rollback evidence is attached to
the result. A recovery failure is elevated to `ROLLBACK_FAILED`; FleetDeck
never pretends the previous version is healthy without the provider's
independent post-recovery check.

Full database recovery is an operator-controlled incident procedure, not an
automatic release action. It requires a separately verified write freeze and a
recovery-point decision because restoring an older database while users keep
writing can discard valid business data.

## Version 2 request

```json
{
  "schema_version": 2,
  "job_id": "job-example",
  "idempotency_key": "release-example.target-example.attempt-1",
  "release_id": "release-example",
  "manifest_digest": "sha256:1111111111111111111111111111111111111111111111111111111111111111",
  "target": {
    "id": "synthetic-example",
    "environment": "staging",
    "profile": "standard",
    "expected_current_release_id": null
  },
  "images": [
    {
      "component": "api",
      "reference": "registry.example.com/example/api@sha256:2222222222222222222222222222222222222222222222222222222222222222"
    }
  ],
  "backup": { "required": false },
  "migration": {
    "mode": "preflight-and-apply",
    "compatibility": "unreviewed"
  },
  "recovery": { "mode": "manual" },
  "health_profile": "http-standard"
}
```

The apply command writes one bounded JSON result to stdout. Runtime failures
use a non-zero process exit and return a step plus stable error code; raw
command output and credentials are never part of the result contract.

## Restricted CI transport

For a dedicated staging identity, use `fleetdeck release receive --target TARGET`
behind an operator-owned SSH forced command. It accepts only literal `status` and
`apply`, requires an exact component/image-repository allowlist and refuses
production. See [GitHub Actions and gated staging](GITHUB_STAGING.md) for the
workflow, account policy, deployment protections and setup tests.

## Canary-first rollout on staging receivers

Assign a distinct SSH alias to each operator-configured forced-command staging receiver. Enroll its host key and use a per-target identity. Place each validated release manifest and the operator-owned plan in the same private directory. Each manifest uses the same release ID, manifest digest and component image digests, with a unique job ID and the expected current release of that target. Use a target-specific HTTPS readiness endpoint.

```json
{
  "observation_seconds": 60,
  "nodes": [
    {"host":"calendar-canary","manifest":"canary.json","probe":"https://canary.example.org/ready"},
    {"host":"calendar-next","manifest":"next.json","probe":"https://next.example.org/ready"}
  ]
}
```

Run `fleetdeck release rollout plan.json` for offline validation. Add `--apply` to contact the first receiver. For each node, FleetDeck checks the returned job identity and readiness, then samples the active release and HTTPS response on every updated node three times across the observation window. The first failure stops further hosts. Rerunning the same manifests relies on receiver idempotency and rechecks the running release. A rollback of previously updated nodes is a separate release decision. Traffic-level error budgets, database failover and production multi-host orchestration require their own operating plan.

After a client disconnect or host restart, `fleetdeck release inspect JOB_ID` shows the durable reservation, target, requested manifest, recorded result and last committed release. A running reservation has no confirmed terminal result. Compare live image identity, data migration and readiness before any recovery decision. A failed replay continues to return a failure.

## Require a recovery rehearsal before production

Enroll an existing production target after FleetDeck has recorded its first successful immutable release. Set up the production backup provider described above. Add the following table to that target's operator-owned configuration, substituting the real transport path and the worker's public key.

```toml
[release.targets.calendar-prod.rehearsal]
command = "/usr/local/libexec/fleetdeck-calendar-rehearsal"
worker_key = "ssh-ed25519 <worker-public-key>"
```

Every release to this target must identify the current release. After preflight and verification of the fresh encrypted offsite backup, FleetDeck asks a dedicated Linux VM to restore it, run the candidate and switch back to the previous version on the **same migrated data**. This also applies to jobs that declare no migration. Unavailable workers, invalid signatures, mismatched work, failed checks and failed cleanup stop the job before the production apply step. Use the immutable release path for enrolled projects. The source deploy CLI, receiver, direct migration, dashboard deployment and GitHub push deployment reject enrolled project names.

If an application image starts its server unconditionally, set `migration_entrypoint` on the release target to an absolute executable inside the migration image. For example, `migration_entrypoint = "/usr/local/bin/php"` and `migration_args = ["artisan", "migrate", "--force"]` run that program with those arguments. The target policy supplies the entrypoint to both production and the rehearsal.

The transport is a fixed root-owned executable on the production host. It accepts one JSON request on stdin and returns one JSON receipt on stdout. A typical transport execs SSH with a pinned host key, batch mode, no forwarding and an account restricted to a single forced command. On the separate worker that command invokes:

```sh
fleetdeck release rehearse --target calendar-prod --project calendar \
  --adapter /usr/local/libexec/fleetdeck-calendar-check \
  --signing-key /etc/fleetdeck/rehearsal/worker
```

Give the receiver a private Ed25519 key and the root-owned, site-specific adapter. Keep the key file private and its directories root-owned and protected against writes by other users. Enroll the public key independently on the production host. Limit the worker's access to a read-only offsite backup, test credentials and disposable storage. Isolate networks, databases and queues, and disable real email, payments and webhooks on the copy. The worker signs the result of the configured adapter. Its key, adapter and isolation settings are part of the trust boundary. The different Linux boot identifiers detect accidental same-kernel execution.

FleetDeck invokes each adapter phase separately with the phase name as its only argument and the same request on stdin. Validate the backup ID, manifest digest, target, image mapping and migration command against local enrollment. Use the challenge to namespace disposable resources. FleetDeck permits one active rehearsal per worker key. Serialize any resources shared across worker keys, make cleanup idempotent and expire orphaned resources after a worker crash.

| Phase | What the adapter must establish |
| --- | --- |
| `restore-offsite` | Retrieve and verify the requested backup, restore it to a clean destination and read a known application record. |
| `apply-candidate` | Start the requested immutable images and execute the enrolled migration if present, in the same order as production. |
| `check-candidate` | Read recovered data, commit a new application record and read it back. Retain its identity for the previous version. |
| `start-previous` | Start the exact previous release against the migrated copy. Keep the database and the candidate's committed write. |
| `check-previous` | Read the candidate's write, commit another record with the previous release and verify it. |
| `cleanup` | Remove disposable runtimes, data and credentials for this challenge. FleetDeck also invokes this phase after a failed check. |

The transport has a 20-minute deadline. The worker allows 18 minutes for the five checks and a separate minute for cleanup. A successful job stores the challenge, work digest, worker boot digest, signature, worker key fingerprint, restore duration and total rehearsal duration. The recorded durations measure work on the rehearsal VM. The two-host CI drill exercises an Easy!Appointments upgrade and an additive MySQL migration through the application booking API. Other applications supply their own data and read/write checks.
