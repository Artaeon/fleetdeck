# Give one administrator access to selected hosts

Keep an owner with a tested independent console and recovery path. Make a private list of approved hosts per person. Apply one host at a time. Full sudo permits reading application data, changing authentication and disabling local logs. Give observers [read-only fleet access](FLEET_OVERVIEW.md) instead when appropriate.

## Enroll SSH

1. Have the person create a dedicated Ed25519 key in their own vault or protected agent. Enable approval on use, verify host keys out of band and disable agent forwarding. See [1Password agent security](https://developer.1password.com/docs/ssh/agent/security/). Obtain only the public key. Compare the SHA256 fingerprint over a separate authenticated channel. Never take a private key, TOTP seed, password or recovery code from another operator.
2. On a private workstation prepare a review directory. Use an unused personal login and a new path. No account is created. The tool rejects multiple keys, supplied key options and mismatched fingerprints. It strips key comments.

```sh
umask 077
fleetdeck server operator-plan --user operator --public-key ./operator.pub \
  --fingerprint "$CONFIRMED_FINGERPRINT" --output ./review
```

3. Back up login configuration. Keep a working session open and arrange timed rollback before any reload. Check the target has no conflicting local or directory identity, groups, sudo rules or alternate key sources. Prepare the account without privileges. Keep SSH access denied until enrollment is complete. Enroll a personal PAM second factor using the [SSH recovery guide](SSH_ACCESS.md). Exclude password-only branches, empty enrollment bypasses and recovery paths shared across operators. Keep this factor independent of the key. Several prompts in the same unlocked vault can share a single point of failure.
4. Review the generated Match block in the **actual** [OpenSSH configuration](https://man.openbsd.org/sshd_config). Check ordering, Include scope, AllowUsers and AllowGroups. UsePAM must be on globally. The public file belongs under `/etc/fleetdeck/operators/` with root ownership. Give the intended login read access and directory traversal through a dedicated group or ACL. No operator write access. Keep the staging copies private. Validate before reloading. Repeat with every relevant address, port and host condition.

```sh
sshd -t
sshd -T -C user=operator,host=client.example,addr=192.0.2.3 > effective.private
fleetdeck server operator-check --user operator < effective.private
```

5. The check validates supplied directives for one connection. Test fresh connections without multiplexing. Prove a wrong key, a missing or wrong second factor and forwarding fail. Prove the intended login and the original owner's separate access work. Verify the journal. Only then consider the full sudo rule. Use a separate personal sudo password and validate with `visudo -cf` on the candidate and complete policy. Check effective `sudo -l`, invalidate cached credentials and test a fresh challenge. Cancel rollback only after all checks pass. Log the scope, enrollment date and next review privately. Repeat only on authorized hosts.

## Bind portal users to their own devices

Keep the listener private. Configure [Authelia](AUTHELIA.md) with the required group and WebAuthn, plus [direct mutual TLS](ADMIN_ACCESS.md) with one allowlisted client certificate per device. A shared reverse proxy certificate cannot identify individual devices. The host portal grants its normal administrator permissions. Fleet overview group filters remain separate. No per-project writer role is implied.

Add `--operator-bindings /etc/fleetdeck/access/operators` to the dashboard. Without this option the existing authentication policy remains in effect. With it, token login and bearer administration are unavailable. A missing or malformed file blocks startup or denies subsequent authentication. One line grants one device to one subject from the configured issuer. The two space-separated values are lowercase hex SHA-256 digests of the exact OIDC `sub` bytes and of the DER leaf certificate, in that order. Never substitute email, display name, issuer or a PEM file hash. Rebuild grants if the issuer changes.

```sh
# In an isolated administrative shell with a verified subject already set.
umask 077
printf '%s' "$OIDC_SUBJECT" | fleetdeck server operator-binding \
  --client-cert device.pem --client-ca trusted-client-ca.pem > candidate.private

# Independently verify the proposed pair before including it.
printf '%s' "$OIDC_SUBJECT" | openssl dgst -sha256
openssl x509 -in device.pem -outform DER -out device.der
openssl dgst -sha256 device.der
```

The helper validates the public leaf for client authentication against the supplied trust roots. Verify the subject at the configured issuer and the device independently. Never redirect directly into a live policy. Store only the two digest values per row. Blank lines and lines beginning with # are ignored. Duplicate devices invalidate the file. A person may have multiple devices. Use a canonical directory tree owned by root or the service account, with no writable shared parents or symbolic links. Use private directory mode 0700, file 0600, owned by the service account or root with the required read access. Replace atomically within the directory. Test both a permitted and a crossed person/device pair before leaving the console. An empty file denies everyone.

On the next protected request FleetDeck reads the mapping again and rejects and revokes a session whose pair is missing. In-flight work may finish. Keep lost credentials removed. A session that never made a request during temporary removal may still exist. For permanent revocation remove the certificate from the startup allowlist and restart, which clears all sessions and open connections. Also disable the identity at the issuer. Group changes alone can take until the OIDC session expires. Audit records for authenticated write requests contain a subject hash, route pattern and HTTP status. Treat hashes and logs as personal data. A successful HTTP response may only mean work was queued.

## Offboard or investigate

Revoke portal grants, passkeys, tokens, SSH keys, groups and sudo on each approved host. Close active sessions and multiplexed connections separately. Check scheduled work and alternate credentials. After suspected privileged compromise, preserve independent evidence, rotate secrets reachable from that host and rebuild from a trusted source as necessary. Confirm denied fresh access and continued access by a different owner. Store the record outside public Git.
