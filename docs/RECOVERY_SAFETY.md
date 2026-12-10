# Backup integrity and a recovery drill

Decide the maximum tolerable loss of recent changes and time without service for each application. Record owners, dependencies and the last successful **isolated restore** privately. Alert independently when that evidence expires, a job fails, capacity is low or an expected job stops running. Avoid unattended maintenance if recovery is uncertain.

## What FleetDeck checks

| Action | Protection and limit |
| --- | --- |
| Create | Before catalog insertion FleetDeck reopens the manifest and listed components, checks hashes including new database dumps, and validates supported volume archive paths. Empty or inconsistent manifests fail. Check which components the application actually needs, especially when using skip flags. |
| Audit | `fleetdeck backup audit --max-age 24h --verify` reads the most recent local backup per registered project. A missing, stale, future-dated beyond tolerance or unverifiable backup needs review. This does not check unregistered services, every older copy or SQL semantics. |
| Select | Prefer a full UUID. A prefix must identify one record across the project catalog. Run `fleetdeck backup verify PROJECT UUID` for the individual component report. Older components without a checksum lack equivalent proof. Make a fresh full backup before depending on retention. |
| Copy off host | `fleetdeck backup push PROJECT UUID` checks the local copy. The rclone driver uses immutable copy and a downloaded comparison. This can read the entire remote copy and incur bandwidth charges. A mismatch fails. A failed transfer can leave partial remote files. |
| Retire | Both manual and automatic removal protect the last copy of the same type. The retained copy must verify and cover the displaced component identities. A protected parent directory, unambiguous managed path, exclusive lock and conditional catalog change limit concurrent removal. Unexpected files stop cleanup. With automatic push configured the survivor must also match remote bytes. |
| Restore | Archive validation precedes stopping the application. Named destination volumes must already exist and appear as writable in the current resolved Compose configuration. Prepare the approved mappings explicitly on a replacement host. When configured, a failing pre-restore snapshot blocks restore. Project rollback takes a safety snapshot unless explicitly skipped. Check free space for both generations and temporary extraction. Database import or application migration may still fail partway through. |

Remote `auto_push` applies to `backup create`. The dashboard, lifecycle snapshots and `snapshot` shortcut may leave local-only copies. For a scheduled remote snapshot use `backup create PROJECT --type snapshot` with that setting enabled or explicitly push the intended UUID. Monitor remote freshness separately. The [encrypted copy exercise](../tests/integration/encrypted-copy.py) uses a disposable local rclone crypt target, downloads a complete synthetic copy and flips one ciphertext byte to prove that failed readback protects the older copy. It requires a built CLI in `FLEETDECK_BINARY` and rclone on PATH. It does not test your storage provider. A local success event does not certify the upload. Investigate blocked retention promptly to avoid disk exhaustion. Some lifecycle operations report a failed snapshot as a warning and can continue. Check protection before scheduling those operations.

Use a trusted private backup root and restrict write access to the backup process. Protect the catalog, deployment configuration, manifests, keys and restore instructions separately. A local checksum can be replaced by an attacker with write access. Use an independently controlled encrypted destination, e.g. a configured encrypted rclone remote over authenticated transport, protected retention or versioning and separate restore credentials. Immutable copy mode alone does not enforce storage-side retention. Keep decryption and recovery material offline and test its availability.

## Run a drill without touching production

1. Choose a restore point within the agreed window. Record capture time, application version, inventory and expected business checks. Quiesce writers or use application-consistent exports where needed.
2. On an isolated disposable host, block outbound traffic, jobs, real credentials, email and webhooks. Never attach production volumes, DNS or networks. Fetch from the independent copy using recovery credentials. Compare against independently preserved evidence, including the manifest. Inspect all embedded paths and Compose settings before starting anything.
3. Rebuild the isolated catalog, paths, dependencies and intended empty destination volumes for the test. Review the [migration runbook](EXISTING_SERVER_MIGRATION.md). Run the version-matched restore with the full backup ID and controlled startup. Do not run a production restore as a test.
4. Check database consistency, representative row counts, readable attachments, application login, permissions and a disposable write. Restart and recheck. Confirm notifications and scheduled work stayed disabled.
5. Record the last recovered transaction, measured loss window, elapsed recovery time, failed checks and next drill. Keep evidence private. Only retire superseded copies after the exercise succeeds. Dispose of the isolated environment under the data policy. Repeat after schema, key, storage or release changes.

## If interrupted

Stop writers and automatic cleanup. Preserve the catalog, affected directories and independent copies before intervening.

* A `.retiring-UUID` directory may precede or follow the catalog commit. If the original row exists and its path is absent, verify identity and contents before restoring the original name under exclusive maintenance. If the row is gone, verify the survivor and determine what remains in the staged directory. Never blindly sweep the prefix.
* Named volumes keep a `.fleetdeck-restore` workspace during moves. A hard interruption can split data between the volume root, `previous` and `new`. A further attempt refuses that workspace. Preserve all three and reconstruct one verified generation in isolation. Inspect preserved staging paths after a failed bind-mount rollback as well.
* If import or migration failed, keep traffic off until a consistent generation is selected. Reconcile writes after the restore point with application-specific logs. Component rollback cannot make a multi-service restore transactional.

## Changes to project retirement

Review scripts that call `fleetdeck destroy` before upgrading. The command now stops containers and removes only an empty registration. Even with `--force`, it preserves files, volumes, the service account and the GitHub repository. The old keep flags are accepted when true. A failed configured snapshot aborts before shutdown. A failed shutdown leaves registration intact. Stored credentials, backups, deployments or migration history block unregistering, including a newly created safety snapshot. The command returns an error if stopped but still registered. Check actual state before retrying.

Review and revoke remaining login paths, authorized keys, deployment tokens, webhooks, scheduled starts and routing separately. Preserve the private catalog and an independent tested copy before any permanent cleanup. Inspect ownership, mounts and other consumers before removing files, OS accounts or remote repositories through their own administration tools.

## Portal changes for API clients

Project DELETE now unregisters an eligible stopped project and preserves disk files. The same stored records prevent unregistering through the portal. Check for remaining services, credentials and data independently. Docker volume DELETE requires exactly one `X-FleetDeck-Confirm-Volume` header equal to the exact volume name. The portal asks the operator to type it. This guards against mistakes. It does not create a backup or restrict the powers of an authorized administrator.
