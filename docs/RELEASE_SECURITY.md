# Release security

FleetDeck releases are built from version tags by GitHub Actions. The release
workflow is repository-neutral: artifacts are always published to the same
repository that received the tag. Forks therefore cannot accidentally publish
to the upstream project.

## Maintainer procedure

1. Require the protected default branch and all mandatory CI checks to be
   green.
2. Create an annotated semantic-version tag on the reviewed default-branch
   commit.
3. Push only that tag and wait for the complete `Release` workflow.
4. Verify the GitHub release, the keyless Sigstore bundle and the GitHub build
   provenance before installing the binary on a server.

CI and release builds use an exact patched Go toolchain rather than a floating
minor version. Before changing that pin, run the complete tests, `go vet` and
`govulncheck`; a release must not contain a reachable standard-library or
module vulnerability.

The workflow uses an exact GoReleaser version. It creates Linux AMD64 and ARM64
archives plus raw binaries, records every artifact in `checksums.txt`, signs the
checksum file without a long-lived signing key and attests every recorded
artifact through GitHub's OIDC-backed provenance service.

The repository identity is embedded in the released binaries. The `upgrade`
command therefore reads updates from the repository that built that binary;
builds without release metadata safely fall back to the upstream project.

## Consumer verification

Download the required artifact together with `checksums.txt` and
`checksums.txt.sigstore.json` from the same release. Replace `OWNER/REPOSITORY`
and `VERSION` with the release source being verified.

```bash
cosign verify-blob \
  --certificate-identity-regexp \
  '^https://github.com/OWNER/REPOSITORY/.github/workflows/release.yml@refs/tags/v[0-9]+\\.[0-9]+\\.[0-9]+([-.][0-9A-Za-z.-]+)?$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --bundle checksums.txt.sigstore.json \
  checksums.txt

sha256sum --ignore-missing --check checksums.txt

gh attestation verify fleetdeck_VERSION_linux_amd64.tar.gz \
  --repo OWNER/REPOSITORY
```

Installation automation must additionally pin the expected repository,
version, workflow identity and artifact checksum. A valid signature proves
origin and integrity; it does not replace review, CI, staging or rollback
checks.

## Ongoing vulnerability checks

The Security workflow checks the current Go vulnerability database on pull
requests, main-branch pushes, and daily scheduled runs. The release workflow
also checks before signing artifacts. Builds read the exact toolchain from
`go.mod`, so CI and release pins cannot drift apart. Dependabot proposes Go
module and GitHub Actions updates for review; updates are not automatically
merged or deployed. Scheduled workflows take effect after reaching the default
branch and remain subject to GitHub Actions availability and repository settings.

`govulncheck` detects known reachable Go vulnerabilities; it does not audit Docker
images, application dependencies, operating-system packages, operator settings,
or unknown vulnerabilities. Keep those components under separate update and
verification procedures. A module-level warning for unused packages is not the
same as an exploitable call path in FleetDeck.

## Two-person authorization for native backup restores

Enable the policy on each host that requires two approvals. Assign a unique host ID and enroll public credentials for two different named people. Each custodian generates their own OpenSSH FIDO key with user verification enabled, for example with `ssh-keygen -t ed25519-sk -O verify-required`. The host accepts Ed25519-SK and ECDSA-SK P-256 credentials and requires both signed user-presence and user-verification flags on each approval.

```toml
[backup.restore_approval]
host_id = "calendar-primary"
[backup.restore_approval.signers]
alice = "sk-ssh-ed25519@openssh.com <alice-public-key>"
bob = "sk-ssh-ed25519@openssh.com <bob-public-key>"
```

1. On the intended host, generate the request with `fleetdeck backup prepare-restore calendar BACKUP_ID > request.json`. Include the exact restore options you intend to execute. The request identifies the host, project, path, domain, backup, manifest, scope and expiry. A protected restore requires a v2 backup matching the project and domain.
2. Give the original request bytes independently to both custodians. Each checks the destination, backup, scope and expiry, then runs `ssh-keygen -Y sign -f ~/.ssh/id_ed25519_sk -n fleetdeck-restore-v1 request.json`. Return the resulting signature, identified by custodian. Keep the original JSON bytes, including the final newline.
3. Read the ID from the request. On the host, run `fleetdeck backup approve-restore REQUEST_ID alice.sig` and `fleetdeck backup approve-restore REQUEST_ID bob.sig`. Duplicate submissions from one key count once.
4. Within 15 minutes, run `fleetdeck backup restore calendar BACKUP_ID --approval REQUEST_ID`, repeating the same scope flags as in step 1. For a full restore, the dashboard accepts the ID in its confirmation dialog and the authenticated API accepts the `X-FleetDeck-Restore-Approval` header. The existing restore permissions still apply.

New native backups record their manifest digest at creation. Older v2 backups without a recorded digest bind to the manifest reviewed for that request.

FleetDeck atomically spends the approval before taking the safety snapshot or changing application data. Concurrent attempts have at most one winner. A failed attempt after consumption requires two fresh signatures. A changed host, target, scope, manifest or enrollment invalidates the request. The native rollback and migration rollback commands accept the same approval ID. A watchdog has no human-approved ID and cannot initiate a protected data restore. Runtime-only release recovery by the trusted production provider has its separate contract. Keep the host configuration and database under trusted administrator control. An individual who controls both enrolled credentials can act as both custodians.

Use `fleetdeck backup restore-status REQUEST_ID` to inspect pending, quorum-recorded, consumed or expired requests. The local JSON report retains the exact signed document, verified OpenSSH signatures, signer fingerprints and timestamps. The execution step rechecks the current policy. It prunes records older than 30 days when preparing new requests. Key fingerprints are enrollment evidence. FleetDeck does not independently attest token manufacture or a person's real-world identity.

## Testing a notification preview

The pull-request release dry run retains short-lived Linux snapshots and a synthetic calendar PDF for operator acceptance. Each architecture includes the tested Git revision and a checksum. The public release process provides signed artifacts separately. For production installation, use the signed release verification described above.
