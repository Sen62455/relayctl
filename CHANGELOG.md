# Changelog

All notable changes to RelayCtl are documented here. The project follows
[Semantic Versioning](https://semver.org/spec/v2.0.0.html), and the format is
based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

## [1.0.0] - 2026-07-16

### Added

- Unified health, resource, usage, cost, request reliability, and capability
  collection for NewAPI, CLIProxyAPI, CPA Manager Plus, and Sub2API.
- Alert and incident lifecycle with deduplication, acknowledgement, silence,
  recovery, timelines, Webhook, Telegram, and SMTP delivery.
- Cross-platform topology, cost attribution, route fault localization,
  capacity forecasting, SLO burn rates, anomaly detection, and estimated
  request correlation with explicit confidence.
- Fixed, revision-checked management forms; approval-required tenant and
  billing operations; bounded, recoverable batch tasks; and configuration
  governance with drift detection, scheduling, runbooks, and rollback.
- Local multi-user authentication, RBAC, revocable sessions, API clients,
  security audit history, data retention, and hourly request downsampling.
- PostgreSQL backups and isolated restore drills, Prometheus metrics,
  OpenTelemetry traces, Grafana provisioning, OpenAPI contracts, and a Go SDK.
- Production Docker Compose, GHCR images, Windows Service tooling, bilingual
  deployment documentation, controlled upgrade scripts, and release checks.

[Unreleased]: https://github.com/Sen62455/relayctl/compare/v1.0.0...HEAD
[1.0.0]: https://github.com/Sen62455/relayctl/releases/tag/v1.0.0
