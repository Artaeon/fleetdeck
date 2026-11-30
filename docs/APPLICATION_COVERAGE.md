# Application and integration coverage

FleetDeck deploys Docker Compose projects. Framework support depends on a working
image/build, explicit persistent storage, health checks, secrets and network
configuration; it is not a guarantee that any repository deploys unchanged.

| Workload | Current support and boundary |
| --- | --- |
| Next.js | Dedicated detection and template; generated builds expect standalone output. Application-specific build variables and migrations still need configuration. |
| Node/NestJS, Python, Go | Built-in detection/templates and custom Compose imports. Validate the actual application's build, port and readiness. |
| Static websites | The static template runs an npm build and serves `dist` with Nginx. Raw HTML or a different output directory needs an adjusted Dockerfile. |
| Astro | A static npm build producing `dist` can use the static template. Astro SSR needs the matching adapter and runtime image. There is no dedicated Astro detector or framework smoke suite yet. |
| CMS and web applications | Custom Compose projects are supported. Databases, uploads, migrations and restoration must be tested for the specific CMS; no universal CMS adapter is included. |
| APIs and backend services | HTTP services work through a configured proxy route. Internal workers/services can remain on private Compose networks without public ports; domain-oriented CLI flows are not a polished worker-only setup wizard. |

New Node, NestJS, Next.js and static templates use Node.js 24 LTS. Node.js 20 is
end-of-life according to the [Node release schedule](https://nodejs.org/en/about/previous-releases).
Regeneration does not automatically migrate existing projects. Check application
and native dependency compatibility, rebuild and test before replacing a running
image. A supported base image does not eliminate application vulnerabilities.

## Reusing established open-source tools

[Uptime Kuma](https://github.com/louislam/uptime-kuma) is a suitable optional
service for external HTTP/TCP checks, notifications and status pages. Run at least
one observer outside the server it monitors so a whole-host outage is visible.
Prefer endpoint checks without giving it the Docker socket or FleetDeck's admin
token. FleetDeck does not yet provision Kuma or synchronize its monitors.

[Prometheus](https://prometheus.io/docs/introduction/overview/) can scrape the
existing FleetDeck metrics endpoint using the dedicated monitoring token; see
[admin access](ADMIN_ACCESS.md). Grafana can visualize those metrics across
servers, and Alertmanager can handle alerts. Host exporters require their own
restricted deployment; this is not yet an automatically installed monitoring stack.

[Authelia](https://www.authelia.com/overview/authentication/security-key/) supports
security keys/passkeys and documents integration with reverse proxies such as
[Caddy](https://www.authelia.com/integration/proxies/caddy/). FleetDeck uses it for
browser MFA and delegates identity enrollment and recovery to the provider.
FleetDeck now implements [OIDC login with required factors and an admin group](AUTHELIA.md),
private client setup generation and bypass tests. Deploying/maintaining the
identity provider, enrolling real keys and testing recovery remain operator
responsibilities; device certificates alone do not enable OIDC login.

The dashboard currently shows the local FleetDeck instance and a registered
server list with connectivity checks. It is not yet a complete authenticated
cross-server control plane, continuous fleet inventory or high-availability
orchestrator. A shared UI should consume narrowly scoped per-server identities;
monitoring should remain usable without granting deployment authority. Multi-VPS
deployment alone does not provide replicated databases, coordinated failover or
consistent backups across servers.

## One-time migration services

Declare a trusted migration service with `restart: "no"`, the label
`io.fleetdeck.lifecycle: oneshot`, and make the application depend on it using
`condition: service_completed_successfully`. FleetDeck waits while that job runs
and accepts only an explicit exit code of zero as completed. Missing exit codes,
failed jobs and ordinary stopped services remain unhealthy. Do not put this label
on a long-running application to suppress its failures.

## App catalog

```sh
fleetdeck create status --template gatus --domain status.example.org --skip-github
fleetdeck start status
```

| Template | Stage | Persistent data | Container port |
| --- | --- | --- | --- |
| Gatus | Pilot | SQLite history volume and the project's gatus.yaml | 8080 |
| Easy!Appointments | Pilot | Private MySQL and application storage | 80 |
| Uptime Kuma | Pilot | SQLite and monitor data in /app/data | 3001 |
| Cal.diy | Lab | Private PostgreSQL and Redis | 3000 |

On a configured host, run `docker compose port app PORT` in the project directory to find the assigned loopback port. Use an SSH tunnel for initial setup. Configure the pilot's admin account before setting `FLEETDECK_PUBLIC=true` in its private `.env` and recreating the service. Easy!Appointments generates links for the configured HTTPS domain. Use a private HTTPS route for its web installer. Its upstream console seed is used only in the disposable CI fixture.

In the Cal.diy lab project, run `bash build-cal-diy.sh https://calendar.example.org` on the Linux build host. It fetches the pinned upstream source, checks its Dockerfile, fixes the Node base digest and Turbo version, and loads the image locally. Set `CALDIY_SHA256` to the printed ID with `CALDIY_REPOSITORY` empty. Alternatively, pre-pull a reviewed registry digest on the target and set both variables. The lab starts only a local image. The build uses a placeholder database address. Runtime credentials stay in the generated private `.env`. Upstream still downloads distribution packages during the build. TLS routing stays disabled for this lab.

The Easy!Appointments pilot also runs FleetDeck's native recovery commands. It stops the application writer, creates and verifies a backup, then confirms a second booking after the backup. The drill removes both disposable volumes and restores the MySQL dump and application storage. It compares the original booking ID, customer, service, provider, start, end and notes, checks a storage file and confirms the later booking is absent. The Actions job summary reports seconds from simulated volume loss through the application checks on one runner with cached images. The retained backup point determines which bookings were recovered.

The catalog CI job also restores cold archives into a separate Compose project with fresh named volumes. For operational backups, retain configuration, secrets, named volumes and database exports together. Perform a recovery drill with the external backup store and ingress used by the intended deployment.

[Gatus](https://github.com/TwiN/gatus) · [Easy!Appointments](https://github.com/alextselegidis/easyappointments) · [Uptime Kuma](https://github.com/louislam/uptime-kuma) · [Cal.diy](https://github.com/calcom/cal.diy)
