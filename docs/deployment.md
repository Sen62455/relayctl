# Production deployment

[English](deployment.md) | [简体中文](deployment.zh-CN.md)

This guide covers the supported Docker Compose and native Windows service layouts, PostgreSQL backup and restore drills, observability endpoints, and controlled upgrades.

## Production invariants

- Use PostgreSQL. Memory mode and demo data are development-only.
- Keep `APIM_MASTER_KEY` stable and store an offline copy. Losing it makes stored upstream credentials unreadable.
- Expose one authenticated, same-origin web entry point. Do not publish the API directly to an untrusted network.
- Use TLS for every non-loopback browser deployment and keep `APIM_SESSION_SECURE=true`.
- Set `APIM_ALLOWED_ORIGINS` to exact origins, including scheme and port. Wildcards are not supported.
- List only the reverse-proxy networks that RelayCtl can trust in `APIM_TRUSTED_PROXY_CIDRS`; direct peers outside those CIDRs cannot assert a client address.
- Run only one scheduler/worker set against a production database unless worker leasing has been deliberately validated.
- Treat bootstrap credentials as one-time secrets. Remove them immediately after the first administrator account can log in.
- Keep the database, backup archives, manifests, restore-drill reports, and `APIM_MASTER_KEY` in separate failure domains.

## Release artifacts and verification

Official releases are published at
[github.com/Sen62455/relayctl/releases](https://github.com/Sen62455/relayctl/releases).
Each release contains Linux amd64/arm64 API archives, a Windows amd64 API
archive, standalone web assets, and `SHA256SUMS`. The same release publishes
multi-architecture API and web images to GitHub Container Registry (GHCR).

Download and verify a release with GitHub CLI and PowerShell:

```powershell
$version = '1.0.0'
$releaseDirectory = Join-Path $PWD "dist\release-$version"
New-Item -ItemType Directory -Force $releaseDirectory | Out-Null
gh release download "v$version" --repo Sen62455/relayctl --dir $releaseDirectory

Push-Location $releaseDirectory
try {
  Get-Content .\SHA256SUMS | ForEach-Object {
    if ($_ -notmatch '^([a-f0-9]{64})  (.+)$') { throw "Invalid checksum line: $_" }
    $expected = $Matches[1]
    $file = $Matches[2].TrimStart('*')
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $file).Hash.ToLowerInvariant()
    if ($actual -ne $expected) { throw "SHA-256 mismatch: $file" }
  }
}
finally { Pop-Location }
```

Do not install an asset that is absent from `SHA256SUMS` or fails verification.
The source tree and release archives never contain deployment secrets,
`APIM_MASTER_KEY`, database backups, or configured upstream credentials.

## Docker Compose

The production stack uses two multi-stage images:

- `deploy/Dockerfile` builds a static Go API and includes the PostgreSQL 17 client used by the maintenance worker.
- `deploy/web/Dockerfile` builds the React application and serves it from unprivileged nginx. `/api/*` is proxied to the API on the private Docker network, so browser traffic is same-origin.

The API is published only on `127.0.0.1:18080` for local health and Prometheus access. The web entry point defaults to `127.0.0.1:8088`; place an existing TLS reverse proxy in front of that listener for remote access.

### Prepare secrets

Create `deploy/.env.production` and restrict it to the deployment account. Use
three distinct random passwords. Keep `RELAYCTL_DB_PASSWORD` and
`RELAYCTL_MAINTENANCE_PASSWORD` URI-safe because they are embedded in PostgreSQL
connection URIs; Base64URL values are suitable.

```dotenv
POSTGRES_ADMIN_PASSWORD=replace-with-a-distinct-long-random-value
RELAYCTL_DB_PASSWORD=replace-with-a-long-base64url-value
RELAYCTL_MAINTENANCE_PASSWORD=replace-with-another-long-base64url-value
APIM_MASTER_KEY=replace-with-base64-of-exactly-32-random-bytes
RELAYCTL_ORIGIN=https://relayctl.example.com
APIM_BOOTSTRAP_ADMIN_USERNAME=admin
APIM_BOOTSTRAP_ADMIN_PASSWORD=replace-with-a-one-time-long-password
APIM_RELEASE_REPOSITORY=Sen62455/relayctl

# Prefer immutable image digests after reviewing and pulling the release tags.
RELAYCTL_API_IMAGE=ghcr.io/sen62455/relayctl-api:1.0.0
RELAYCTL_WEB_IMAGE=ghcr.io/sen62455/relayctl-web:1.0.0

RELAYCTL_BIND_ADDRESS=127.0.0.1
RELAYCTL_HTTP_PORT=8088
RELAYCTL_API_PORT=18080
RELAYCTL_POSTGRES_PORT=5433
RELAYCTL_BACKEND_SUBNET=172.30.77.0/24
RELAYCTL_BACKEND_GATEWAY=172.30.77.1
RELAYCTL_WEB_PROXY_IP=172.30.77.3
APIM_TRUSTED_PROXY_CIDRS=172.30.77.3/32,172.30.77.1/32
RELAYCTL_VERSION=1.0.0
RELAYCTL_COMMIT=<full-git-commit>
RELAYCTL_BUILD_DATE=2026-07-16T00:00:00Z
APIM_SESSION_SECURE=true
TZ=Asia/Hong_Kong
```

On Windows, generate the stable master key with:

```powershell
$bytes = New-Object byte[] 32
$rng = [Security.Cryptography.RandomNumberGenerator]::Create()
try { $rng.GetBytes($bytes) } finally { $rng.Dispose() }
[Convert]::ToBase64String($bytes)
```

Protect the environment file:

```powershell
icacls.exe .\deploy\.env.production /inheritance:r /grant:r "$env:USERNAME`:(F)" "SYSTEM:(F)" "Administrators:(F)"
```

On the first start of a new PostgreSQL volume, the mounted initialization
script keeps `postgres` as the bootstrap administrator and creates two runtime
roles:

- `relayctl` owns the application database and has no superuser, `CREATEDB`, or
  `CREATEROLE` capability;
- `relayctl_maintenance` has `CREATEDB`, is a member of `relayctl`, and is used
  only by the backup and isolated restore-drill runner.

The API uses the application URL for normal storage and restore verification.
It uses the maintenance URL only for backup commands and disposable database
creation. The maintenance role is deliberately not a superuser.

PostgreSQL runs `/docker-entrypoint-initdb.d` only for an empty data directory.
An existing `relayctl-postgres` volume created by an older Compose file is not
automatically converted. Take and verify a backup, then have a DBA create the
two roles, transfer database and object ownership to `relayctl`, grant
`relayctl` membership to `relayctl_maintenance`, and remove superuser from the
application role before using this Compose revision. Never use
`docker compose down -v` as a role migration.

### Validate and start

Run configuration validation before every deployment. The rendered output contains secrets, so do not redirect it into logs or attach it to a ticket.

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml config --quiet
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml build --pull
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml up -d
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml ps
```

Verify the runtime roles after the first start:

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml exec -T postgres `
  psql --no-psqlrc -U postgres -d relayctl -c "SELECT rolname, rolsuper, rolcreatedb, rolcreaterole, CASE WHEN rolname='relayctl_maintenance' THEN pg_has_role('relayctl_maintenance','relayctl','MEMBER') END AS relayctl_member FROM pg_roles WHERE rolname IN ('relayctl','relayctl_maintenance') ORDER BY rolname;"
```

`relayctl` must report all three capability columns as false.
`relayctl_maintenance` must report only `rolcreatedb` as true and
`relayctl_member` as true.

Verify all three surfaces:

```powershell
Invoke-RestMethod http://127.0.0.1:18080/api/v1/system/healthz
Invoke-RestMethod http://127.0.0.1:18080/api/v1/system/readyz
Invoke-WebRequest http://127.0.0.1:18080/metrics -UseBasicParsing
```

Log in through `RELAYCTL_ORIGIN`, create a second administrator account, and verify that it can authenticate. Then clear both bootstrap values in `deploy/.env.production` and recreate only the API container:

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml up -d --force-recreate api
```

Do not set `APIM_SESSION_SECURE=false` for an Internet or LAN deployment. It is acceptable only for temporary loopback HTTP testing.

### TLS reverse proxy

The outer reverse proxy must:

- terminate TLS and forward the original `Host` to `127.0.0.1:8088`;
- preserve the exact public origin configured in `RELAYCTL_ORIGIN`;
- allow normal cookie headers and all methods under `/api/`;
- set a request-body limit no larger than the nginx limit unless an endpoint explicitly requires it;
- overwrite an incoming `X-Forwarded-For` value or append the actual TCP peer to it; never pass a client-supplied chain through unchanged;
- never expose `127.0.0.1:18080` or PostgreSQL port `5433` to the network.

The Compose network uses a fixed embedded-nginx address (`172.30.77.3`) and gateway (`172.30.77.1`) so the default trusted-proxy list is deterministic. Change the subnet, gateway, and web proxy address together if that subnet overlaps an existing network. If the TLS proxy appears in `X-Forwarded-For` as another address, add that exact address or smallest controlled CIDR to `APIM_TRUSTED_PROXY_CIDRS` as well.

RelayCtl accepts `X-Forwarded-For` or `X-Real-IP` only when the direct TCP peer matches `APIM_TRUSTED_PROXY_CIDRS`. It walks `X-Forwarded-For` from right to left through configured proxy hops and uses the first untrusted address as the client. A malformed chain, an all-trusted chain, or an untrusted direct peer falls back to the direct peer. Empty entries, bare addresses without prefix lengths, mapped IPv4-in-IPv6 CIDRs, and universal `/0` ranges are rejected; invalid production configuration stops API startup. Keep this list to proxy infrastructure, not client networks.

Failed logins are limited for five minutes at two levels: 10 failures for the same client IP and normalized username, then 50 failures across all usernames from one client IP. Username keys are case-insensitive, whitespace-normalized hashes and never appear in authentication telemetry. A successful login clears only that client-and-username counter; it does not erase the IP-wide credential-stuffing history.

The embedded nginx sets security headers and does not proxy `/metrics`. By default the API also rejects `/metrics` when the direct TCP peer is not loopback. The bundled Prometheus is the deliberate exception: Compose sets `APIM_METRICS_ALLOW_REMOTE=true` because it scrapes `api:8080` over the private internal backend network. Do not publish that container port to a non-loopback host interface.

### Container backup ownership

The Compose stack enables the RelayCtl maintenance backup worker by default and stores its output in the `relayctl-backups` volume. Copy completed backups to separate storage and monitor backup age.

Example operator export to an already protected local directory:

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml cp api:/var/lib/relayctl/backups/. D:\RelayCtlBackups\docker-export
```

Transfer only complete `.dump` and matching `.manifest.json` pairs; exclude `.partial-*` directories. Verify the copied SHA-256 before moving the pair off-host.

For SHA-256 manifests and scheduled restore drills on a Windows Docker host, use the host scripts described below against `127.0.0.1:5433`, and set `APIM_BACKUP_ENABLED=false` in `deploy/.env.production`. Never let both mechanisms own the same backup schedule.

### Retention and downsampling

`APIM_MAINTENANCE_ENABLED=true` enables the database maintenance loop. Its policy is managed from the operations page and keeps long-window aggregates before deleting expired high-cardinality request observations, collection runs, configuration snapshots, audit events, and integration events. Review the projected cutoff before shortening a policy, take a verified backup, and check the next `retention` entry in `maintenance_runs` after the change.

Request handoff is aligned to complete UTC hours. One `DELETE ... RETURNING` statement defines the exact rows moved into aggregates, so a concurrent late arrival is either included in that aggregate or remains raw and visible for the next run. Reruns merge count arrays and the latency histogram instead of combining P50/P95/P99 values. Historical reliability queries include only rollup buckets wholly contained in the requested range, so non-aligned boundary hours are intentionally omitted rather than overcounted.

Retention is permanent data deletion, not archival. Keep policy duration long enough for SLO and billing comparisons, and use immutable off-host backups for legal or incident-retention requirements. Only one maintenance owner should execute retention for a production database at a time.

Delete-based retention creates dead tuples until PostgreSQL vacuums them. Monitor
`n_dead_tup`, `last_autovacuum`, and `last_autoanalyze` in
`pg_stat_user_tables`, especially for `request_observations` after a large
one-time policy reduction. Investigate autovacuum tuning if dead tuples keep
growing or query plans retain stale row estimates. When a time-series table
approaches roughly 100 million rows, plan time-range partitioning and
partition-drop retention as a reviewed database migration instead of assuming
the single-table policy will scale indefinitely.

## Native PostgreSQL backup

`scripts/backup-postgres.ps1` creates a PostgreSQL custom archive in a temporary directory, verifies that `pg_restore` can list it, computes SHA-256, writes a versioned manifest, and atomically publishes the pair. Retention never deletes the newest `MinimumBackups` and only removes files named by valid RelayCtl manifests.

Each run also writes `running` then `succeeded` or `failed` into `maintenance_runs`, so its artifact name, bytes, SHA-256, safe result, and fixed error code appear on the operations page. History writes are best-effort when PostgreSQL itself is unavailable. Connection URIs and passwords are redacted from the local JSONL history and are never stored in `maintenance_runs`.

Passwords should come from a protected `pgpass.conf` where possible. A password embedded in a connection URI can be visible to local process inspection while PostgreSQL tools are running.

Manual backup:

```powershell
.\scripts\backup-postgres.ps1 `
  -DatabaseUrl 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable' `
  -RestoreRole relayctl `
  -Destination 'D:\RelayCtlBackups' `
  -RetentionDays 30 `
  -MinimumBackups 7 `
  -PostgresBin 'C:\Program Files\PostgreSQL\17\bin'
```

Install daily backup and weekly restore-drill tasks under `SYSTEM`:

```powershell
.\scripts\install-backup-task.ps1 `
  -DatabaseUrl 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable' `
  -AdminDatabaseUrl 'postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable' `
  -RestoreRole relayctl `
  -Destination 'D:\RelayCtlBackups' `
  -PostgresBin 'C:\Program Files\PostgreSQL\17\bin' `
  -DailyAt '02:00' `
  -RestoreDrillDay Sunday `
  -RestoreDrillAt '04:00'
```

The installer copies scripts and a protected configuration to
`%ProgramData%\RelayCtl\backup`. `DatabaseUrl` is the application or
least-privilege backup source used by `pg_dump`. `AdminDatabaseUrl` is the
maintenance connection: it must have `CREATEDB`, permission to set role to
`RestoreRole`, and ownership rights for disposable drill databases, but it does
not need `SUPERUSER`. Restore creates the database with `RestoreRole` as owner,
restores objects under that role, and verifies them through `DatabaseUrl` with
the target database name. If PostgreSQL requires passwords, both URIs in the
configuration are readable only by `SYSTEM` and local Administrators. The
installer removes inherited permissions before writing the configuration or
backup files. Keep the destination on local storage for the task; replicate
completed archive/manifest pairs to immutable or off-host storage separately.

Inspect the task exit code, `backup-history.jsonl`, and the JSON reports under `restore-drills`. Alert when no successful backup exists within 36 hours or no successful restore drill exists within eight days.

## Restore and recovery drill

The restore script intentionally cannot overwrite a database. It accepts only a new name matching `relayctl_restore_*`, rejects an existing target, verifies the manifest, archive size, SHA-256, archive readability, and restored migration history before returning success.

```powershell
$target = 'relayctl_restore_manual_20260716'
.\scripts\restore-postgres.ps1 `
  -BackupPath 'D:\RelayCtlBackups\relayctl-20260716T020000000Z.dump' `
  -AdminDatabaseUrl 'postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable' `
  -ApplicationDatabaseUrl 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable' `
  -RestoreRole relayctl `
  -TargetDatabase $target `
  -ConfirmationText "RESTORE:$target" `
  -PostgresBin 'C:\Program Files\PostgreSQL\17\bin'
```

For a disposable drill, use `test-restore.ps1`. It generates its own isolated database name, validates public tables and migrations, records a report, and drops only that exact generated database:

```powershell
.\scripts\test-restore.ps1 `
  -BackupPath 'D:\RelayCtlBackups\relayctl-20260716T020000000Z.dump' `
  -AdminDatabaseUrl 'postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable' `
  -ApplicationDatabaseUrl 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable' `
  -RestoreRole relayctl `
  -PostgresBin 'C:\Program Files\PostgreSQL\17\bin'
```

Restore drills use the same `maintenance_runs` lifecycle with type `restore_drill`. A successful row references the source archive and report summary; a failure stores only the fixed `restore_drill_failed` code and safe cleanup state. The detailed local report is retained separately from the database history.

Production recovery is a DBA-controlled cutover, not an in-place restore:

1. Stop every RelayCtl API, scheduler, and worker using the failed database.
2. Preserve the failed database and PostgreSQL logs.
3. Restore into a new `relayctl_restore_*` database with the verified script.
4. Start one isolated API against that database with all workers disabled and the original `APIM_MASTER_KEY`.
5. Verify `readyz`, authentication, credential decryption, recent resources, alerts, and governance history.
6. Obtain explicit approval before renaming databases or changing the production connection URI.
7. Start exactly one worker set, then monitor collection failures and queue depth.

## Windows Service with WinSW

`relayctl.exe` is a console application and must not be registered directly with the Service Control Manager. The supported assets use [WinSW](https://github.com/winsw/winsw) as the service wrapper. Obtain a pinned WinSW x64 release and its SHA-256 through your artifact process; the installer refuses an unverified wrapper.

Use the verified `relayctl_1.0.0_windows_amd64.zip` release archive, or build an
equivalent binary from a reviewed source tag. A source build uses:

```powershell
$version = '1.0.0'
$revision = (git rev-parse HEAD).Trim()
$buildTime = [DateTime]::UtcNow.ToString('o')
go build -trimpath -ldflags "-s -w -X main.version=$version -X main.revision=$revision -X main.buildTime=$buildTime" -o .\dist\relayctl.exe .\cmd\server

$winswHash = '<sha256-published-by-your-approved-artifact-source>'
$bootstrapPassword = Read-Host 'One-time bootstrap administrator password' -AsSecureString
$masterKey = Read-Host 'Stable Base64 RelayCtl master key' -AsSecureString

.\deploy\windows\install-service.ps1 `
  -ServerBinary .\dist\relayctl.exe `
  -WinSWBinary .\dist\WinSW-x64.exe `
  -WinSWBinarySha256 $winswHash `
  -DatabaseUrl 'postgres://relayctl@127.0.0.1:5432/relayctl?sslmode=disable' `
  -BootstrapAdminUsername admin `
  -BootstrapAdminPassword $bootstrapPassword `
  -MasterKey $masterKey `
  -AllowedOrigins 'https://relayctl.example.com' `
  -TrustedProxyCidrs '127.0.0.1/32,::1/128' `
  -ReleaseRepository 'Sen62455/relayctl' `
  -AllowRemote `
  -SessionSecure
```

To let the Windows service own automatic backup and restore drills, also pass
`-EnableInProcessBackup`, `-PgDumpPath`, `-BackupDatabaseUrl` for a non-superuser
maintenance role with `CREATEDB`, `-BackupVerifyDatabaseUrl` for the normal
application role, and `-BackupRestoreRole relayctl`. Do not enable this and the
Scheduled Task backup for the same database at the same time.

The service runs as `NT AUTHORITY\LocalService`. Its generated XML contains database and bootstrap secrets, is ACL-restricted to `SYSTEM`, Administrators, and read-only `LocalService`, and must not be committed or copied into diagnostics. Binaries stay under `%ProgramFiles%\RelayCtl`; writable rolling logs and in-process backups live under `%ProgramData%\RelayCtl` with a dedicated `LocalService` ACL.

WinSW allows 120 seconds for service shutdown. RelayCtl stops HTTP traffic and then waits for each enabled worker and the telemetry flush in order; the configured per-step timeouts can consume up to 90 seconds when every worker is enabled. Keep the wrapper timeout at or above 120 seconds so upgrades and service stops do not terminate a backup or telemetry flush prematurely. The production Compose API service uses the same two-minute grace period.

The service binds to loopback. Pass `-AllowRemote -SessionSecure` together when a TLS reverse proxy must send authenticated requests carrying the external proxy Host and exact allowed Origin; the installer rejects `-AllowRemote` without secure session cookies. Without `-AllowRemote`, the generated service configuration remains suitable for local HTTP access only. Serve `web/dist` with IIS, nginx, or another existing static server and proxy `/api/*` to `http://127.0.0.1:8080`. The proxy must preserve the public `Host` and Origin and set `X-Forwarded-For` from the actual TCP peer. The installer defaults `TrustedProxyCidrs` to loopback only; replace it with the smallest exact proxy CIDRs if the API-facing proxy is not local. Do not change the API bind address from loopback unless TLS, session authentication, firewall rules, and an isolated management network have all been verified.

Metrics remain loopback-only independently of `-AllowRemote`. Pass `-MetricsAllowRemote` only when a Prometheus process connects from a controlled non-loopback management peer, and pair it with an explicit firewall rule and a listener reachable only from that management network. The metrics check uses the direct TCP peer and deliberately ignores forwarded client-address headers.

After first login and creation of a durable administrator, erase bootstrap secrets safely:

```powershell
.\deploy\windows\clear-bootstrap.ps1
```

Uninstalling preserves logs and backups:

```powershell
.\deploy\windows\uninstall-service.ps1
```

## Prometheus and OpenTelemetry

Prometheus metrics are available at `/metrics` when `APIM_METRICS_ENABLED=true`. The endpoint accepts only direct loopback peers by default; `APIM_METRICS_ALLOW_REMOTE=true` is a separate, explicit opt-in for a protected scraper network. Health and readiness remain at `/api/v1/system/healthz` and `/api/v1/system/readyz`; use readiness for orchestration and health for process liveness.

Example Prometheus scrape target for the Compose deployment:

```yaml
scrape_configs:
  - job_name: relayctl
    static_configs:
      - targets: ['api:8080']
```

The production Compose file sets `APIM_METRICS_ALLOW_REMOTE=true` because its Prometheus peer is another container, while keeping the backend network internal and the API's published host port on loopback. Outside that topology, leave the setting false unless the listener and firewall restrict access to a dedicated management network; metric labels can reveal operational instance names. Point traces at an OTLP collector with:

```dotenv
APIM_METRICS_ENABLED=true
APIM_METRICS_ALLOW_REMOTE=false
APIM_OTEL_EXPORTER_OTLP_ENDPOINT=https://otel-collector.example.com:4318/v1/traces
APIM_OTEL_EXPORTER_OTLP_HEADERS={"Authorization":"Bearer replace-with-collector-token"}
APIM_OTEL_EXPORTER_OTLP_INSECURE=false
APIM_OTEL_TRACE_SAMPLE_RATIO=0.1
APIM_SERVICE_NAME=relayctl
```

`APIM_OTEL_EXPORTER_OTLP_HEADERS` is an optional JSON object with at most 32
headers, not a comma-separated `key=value` list. Keep collector credentials in
the protected environment file or pass the same JSON through the Windows
installer's `OtlpHeaders` secure-string parameter. Header names and values may
not contain newlines.

Set `APIM_OTEL_TRACE_SAMPLE_RATIO=0` to disable all span sampling, including sampled remote parents, while leaving Prometheus metrics and HTTP handling enabled.

Import the supplied Grafana dashboard through the observability deployment assets and configure its Prometheus datasource. Dashboards are an operational view, not a backup or audit record.

The production Compose file can start the provisioned Prometheus and Grafana stack through an explicit profile. First create an ACL-protected file containing only the Grafana administrator password, then start the profile:

```powershell
New-Item -ItemType Directory .\deploy\secrets -Force | Out-Null
icacls.exe .\deploy\secrets /inheritance:r /grant:r "$env:USERNAME`:(OI)(CI)(F)" "SYSTEM:(OI)(CI)(F)" "Administrators:(OI)(CI)(F)"
[IO.File]::WriteAllText( `
  (Join-Path (Resolve-Path .\deploy\secrets).Path 'grafana_admin_password'), `
  '<long-random-password>', `
  (New-Object Text.UTF8Encoding($false)) `
)
icacls.exe .\deploy\secrets\grafana_admin_password /inheritance:r /grant:r "$env:USERNAME`:(F)" "SYSTEM:(F)" "Administrators:(F)"

docker compose --profile observability --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml up -d
```

Grafana listens on `127.0.0.1:3000` and Prometheus on `127.0.0.1:9090` by default. Their Docker network is private, Prometheus scrapes `api:8080`, and the provisioned datasource UID is `relayctl-prometheus`. Put Grafana behind the same protected management proxy if it needs remote access.

## Upgrade checks and controlled rollout

Never use an unpinned `latest` image or unsigned/unhashed Windows binary for an unattended production upgrade. Review release notes for migrations, take a verified backup, complete a restore drill, and record the current image digest or binary SHA-256 first.

RelayCtl's built-in upgrade worker performs metadata-only checks against the configured GitHub Releases repository. It never downloads or installs a release. A semantic `VERSION` must be injected at build time and `APIM_RELEASE_REPOSITORY` must name the actual `owner/repository`; development builds report upgrade status as `development` and do not poll.

For a controlled registry deployment, set `RELAYCTL_API_IMAGE`, `RELAYCTL_WEB_IMAGE`, `RELAYCTL_POSTGRES_IMAGE`, `RELAYCTL_PROMETHEUS_IMAGE`, and `RELAYCTL_GRAFANA_IMAGE` to approved immutable digests in `deploy/.env.production`. The defaults are suitable for a local source build but are not a release pinning policy. Do not run `docker compose build` when an image variable contains a digest.

For Docker:

For a reviewed source build:

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml build --pull api web
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml up -d --no-deps api web
```

For registry images pinned by digest:

```powershell
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml pull api web postgres
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml images
docker compose --env-file .\deploy\.env.production -f .\deploy\docker-compose.production.yml up -d --no-deps api web
```

Verify ready state, login, metrics, migrations, and one read-only collection before re-enabling any worker intentionally disabled for the rollout. Image rollback is allowed only when the database migration version did not advance; otherwise restore the matching pre-upgrade database into an isolated target first.

For Windows, the release check is metadata-only:

```powershell
.\deploy\windows\check-upgrade.ps1 `
  -CurrentVersion '1.0.0' `
  -ReleasesApiUrl 'https://api.github.com/repos/Sen62455/relayctl/releases/latest'
```

Apply a reviewed candidate with its publisher-provided hash and the database URL:

```powershell
.\deploy\windows\upgrade-service.ps1 `
  -CandidateBinary .\dist\relayctl-new.exe `
  -CandidateSha256 '<publisher-sha256>' `
  -PostgresBin 'C:\Program Files\PostgreSQL\17\bin'
```

The upgrade script retains `relayctl.previous.exe`, probes readiness, and automatically restores the old binary only if the migration version is unchanged. If the schema advanced, it deliberately leaves the service stopped and requires restoration of the verified pre-upgrade database before binary rollback.

For maintainers publishing the next version, follow the
[release guide](releasing.md). It defines Semantic Versioning, the required
`VERSION`, changelog and release-note updates, SDK module tags, and the tag-driven
GitHub Actions workflow. Do not retag or replace an existing release; publish a
new patch version when an artifact must change.

## Acceptance checklist

- `readyz` returns HTTP 200 and the database migration set is current.
- Login, logout, session expiry, and one user from each production role are verified.
- The bootstrap password is absent from the active environment or WinSW XML.
- API and PostgreSQL ports are reachable only from loopback or the management network.
- Prometheus scrapes successfully and OTLP export failures are monitored.
- The latest backup has a valid manifest and off-host copy.
- A recent restore-drill report has `succeeded: true` and `isolatedDatabaseRemoved: true`.
- The `APIM_MASTER_KEY` offline copy is recoverable by authorized operators.
- Exactly one scheduler/worker set is active.
- Current image digests or binary hashes and rollback decisions are recorded.
