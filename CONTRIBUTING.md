# Contributing to RelayCtl

Thanks for improving RelayCtl. Changes should preserve its central safety
boundary: upstream writes are fixed, allowlisted operations with previews,
revision checks, audit history, and approval where credentials, quota, balance,
or billing state can change.

## Development setup

Requirements: Go 1.24 or later, Node.js 22 or later, and PostgreSQL 17 for
integration tests.

```powershell
go test ./...
go vet ./...

Push-Location .\sdk\go\relayctl
go test ./...
go vet ./...
Pop-Location

Push-Location .\examples\webhook-connector
go test ./...
go vet ./...
Pop-Location

Push-Location .\web
npm ci
npm run typecheck
npm run lint
npm run build
npm run test:e2e
Pop-Location
```

PostgreSQL integration tests run when `APIM_TEST_DATABASE_URL` is set. Run the
database migration test first on a new test database, then keep package
execution serial because integration fixtures share that database:

```powershell
$env:APIM_TEST_DATABASE_URL = 'postgres://relayctl@127.0.0.1:5432/relayctl_test?sslmode=disable'
go test ./internal/database -run TestMigratorIntegration -count=1
go test -p 1 ./... -count=1
```

Never point integration tests at production or a database containing data that
must be retained.

## Pull requests

- Keep changes focused and add tests proportional to their behavior and risk.
- Document API, configuration, migration, security, and deployment effects.
- Never add real upstream URLs, administrator keys, cookies, local databases,
  `.env` files, browser snapshots, logs, backups, or build artifacts.
- Add an `Unreleased` changelog entry for user-visible changes.
- Treat existing migrations as immutable. Schema changes use a new, ordered,
  checksum-verified migration.
- Breaking public API, SDK, webhook, configuration, or operational changes
  require a major version and a migration path.

By contributing, you agree that your contribution is licensed under the
Apache License 2.0.
