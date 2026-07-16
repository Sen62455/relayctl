# Connector contracts

## CLIProxyAPI

- Identity: `GET /healthz`; older builds may return 404.
- Authentication probe: try the safe single-field configuration endpoints listed below, then fall back to `GET /v0/management/debug`, with `Authorization: Bearer <management-key>`. RelayCtl does not fetch the complete `/v0/management/config` document.
- Version: optional `X-CPA-VERSION` response header from the health or authenticated probe response.
- Auth inventory: `GET /v0/management/auth-files`; only provider, auth type, bounded identity metadata, lifecycle state, priority, WebSocket mode, timestamps, and request counters are persisted.
- File names, paths, raw account values, notes, ID-token payloads, access/refresh tokens, cookies, and unknown fields are discarded.
- API-key counters: `GET /v0/management/api-key-usage`; each `base_url|api_key` identity is immediately converted to an HMAC-SHA256 fingerprint keyed by the instance management key.
- Rotating the instance management key intentionally creates new fingerprints, so the next successful snapshot retires the old auth identities and starts new API-key series.
- The endpoint exposes 20 process-local 10-minute buckets. RelayCtl aligns them by response position, records their limited semantics as quality flags, and aggregates persisted buckets by UTC day in reports.
- Non-zero rolling counters use a conservative max merge within a bucket so a process restart cannot overwrite an already persisted value with a smaller snapshot. A restart can still undercount, so these counters are monitoring estimates rather than billing records.
- Internal breakdown reports may group these persisted buckets by provider, upstream host, or the stored 16-hex API-key fingerprint. They never return the raw composite identity or `source_key`.
- Request summaries: cursor-based `GET /v0/management/logs?limit=1000`. RelayCtl accepts only the official bounded Gin summary grammar for known AI request prefixes, parses timestamp/status/duration, and immediately hashes the eight-hex request marker. Management paths, debug/secret lines, malformed lines, IPs, methods, request paths, and complete log text are rejected or discarded; no raw log line is stored.
- Safe configuration inventory reads these independent endpoints: `/v0/management/usage-statistics-enabled`, `/request-retry`, `/max-retry-interval`, `/force-model-prefix`, `/ws-auth`, `/routing/strategy`, `/quota-exceeded/switch-project`, and `/quota-exceeded/switch-preview-model`, all below `/v0/management`.
- The `configuration` form accepts exactly those eight fields. Retry count is restricted to `0..10`, maximum retry interval to `0..3600` seconds, and routing strategy to `round-robin|fill-first`; all other values are booleans. Each changed field is written separately with `PUT {"value": ...}` and read back immediately.
- Client-key inventory: `GET /v0/management/api-keys`. Snapshots retain only a masked display value and HMAC identity. `client-key-create` and `client-key-lifecycle` create, rotate, or delete keys through the official `PATCH` and `DELETE` operations, then verify the full key list in memory.
- Created and rotated keys are random 32-byte base64url values returned once as `oneTimeSecret`. Plaintext keys are never persisted in RelayCtl; later collection returns to masked/HMAC identities.
- Auth-file enable/disable: `PATCH /v0/management/auth-files/status` with a server-generated `name` and `disabled` value, advertised for CLIProxyAPI `v6.7.18+`.
- Quota/cooldown reset: `POST /v0/management/reset-quota` with the freshly resolved `auth_index`, advertised for CLIProxyAPI `v7.2.22+`.
- Resource IDs remain HMAC fingerprints. Before either action, RelayCtl rereads `GET /v0/management/auth-files` and resolves the official locator only in server memory.
- Unknown or older versions do not receive unsupported action descriptors. Runtime-only credentials remain monitor-only because the official inventory hides them after disable, and expanded plugin-virtual credentials remain monitor-only because they cannot be changed independently from their source.
- Forbidden: `/v0/management/usage-queue` and the legacy destructive usage path.

## CPA Manager Plus

- Identity: `GET /health`.
- Authentication probe: `GET /status` with the independent CPAMP admin key.
- Persistent summary: `/v0/management/dashboard/summary` with bounded UTC time, model, failure, timeline, and channel limits. RelayCtl retains only aggregate request, success/failure, token, cost, and row-count metrics.
- Collector resource: `GET /status` on every resource collection. Conditional caching is intentionally disabled for this stream because the independently changing Dashboard Summary has no shared validator. RelayCtl persists collector state, mode, transport, event/dead-letter/insert/skip counters, activity timestamps, and boolean indicators for an upstream or last error; it does not persist the upstream value or error text.
- Analytics: `POST /v0/management/monitoring/analytics` with a UTC day timeline, failed calls included, and no event detail. Calls, successes, failures, aggregate/token breakdowns when present, and estimated USD cost are normalized into idempotent daily buckets.
- Analytics honors ETag/`304`; `404` or `405` reports the usage stream as unsupported without failing the health probe.
- When an enabled `manages` relationship connects CPAMP to a CPA instance, unscoped aggregate and breakdown reports suppress the managed CPA buckets so they are not counted twice. An explicit instance filter remains an inspection path for the CPA's raw data, while topology routes keep the CPA identity and use the CPAMP usage stream as their authority.

## Sub2API

- Identity: `GET /health`.
- Version: `GET /api/v1/settings/public`.
- Authentication and compliance: `GET /api/v1/admin/compliance` with `x-api-key`.
- Compliance-required state is degraded, not a rejected credential.
- Account inventory: paginated `GET /api/v1/admin/accounts`; only identity, status, scheduling, group-count, and bounded timestamp fields are persisted.
- Daily usage: `GET /api/v1/admin/dashboard/snapshot-v2` for a rolling 30-day UTC window.
- Request operations: paginated `GET /api/v1/admin/ops/requests` with UTC bounds, `kind=all`, and descending creation time. RelayCtl retains only outcome, status, duration, phase-derived error class, model, numeric account/group references, platform, stream flag, and a hashed request ID.
- Initial request collection targets at most 25 pages by adaptively reducing a busy lookback, never below 15 minutes. A still-larger response fails safely at 100 pages. Truncated first-lookback rows are marked for the reliability report; later runs use the persisted timestamp cursor with a one-minute overlap and idempotent upserts.
- Both streams send ETag validators when available and preserve the last successful state on `304`.
- Raw credentials, `extra`, cookies, and provider error details are never persisted from account payloads.
- Optional group inventory starts with `GET /api/v1/admin/groups/all?include_inactive=true` and enriches each group from `/api/v1/admin/groups/usage-summary?timezone=UTC` and `/api/v1/admin/groups/capacity-summary`. It persists safe status, account counts, cost summaries, and concurrency/session/RPM capacity. `404` or `405` on these enhancement endpoints leaves account monitoring available.
- The usage stream persists day-level totals only. Group cost/capacity fields are resource snapshots, not extra request buckets, so they do not double count the dashboard totals. Model, account, error, and latency breakdowns remain unavailable until they can be collected with stable, non-overlapping semantics.
- Tenant inventory: paginated `GET /api/v1/admin/users?...&include_subscriptions=true`, followed for at most 1,000 users by bounded concurrent reads of `/users/:id/api-keys`, `/rpm-status`, and `/platform-quotas`. RelayCtl persists users, balances, embedded subscriptions, masked API Keys, effective RPM, and Anthropic/OpenAI/Gemini/Antigravity/Grok quota windows. Raw API Keys are cleared after masking and are never stored.
- Tenant economics: `/api/v1/admin/dashboard/users-trend` supplies replaceable daily per-user request, charge, and cost buckets; `/user-breakdown` supplies a replaceable range aggregate when supported. Snapshot ranges atomically remove corrected upstream rows without touching unrelated usage streams.
- User balance form: reread `GET /api/v1/admin/users/:id`, then `POST /api/v1/admin/users/:id/balance` with exactly `balance`, `operation=set|add|subtract`, and a fixed RelayCtl note. The official endpoint requires an amount greater than zero, so direct set-to-zero is unavailable. A final user read must match the previewed balance.
- User RPM form: `PUT /api/v1/admin/users/:id` with only `rpm_limit`, followed by a user read-back. `0` restores the platform default.
- API Key forms: `PUT /api/v1/admin/api-keys/:id` with only `group_id`, or only `reset_rate_limit_usage=true`; RelayCtl rereads the user's key list and verifies the selected group or zero 5h/1d/7d usage.
- Platform quota forms: reread all quotas, preserve every other supported platform, replace the selected platform's nullable daily/weekly/monthly USD limits through `PUT /api/v1/admin/users/:id/platform-quotas`, then reread all quotas. The impact preview explicitly labels this as an all-platform replacement.
- Every tenant balance, RPM, API Key, and platform-quota form requires a RelayCtl approval before any write is sent.
- Account status: `PUT /api/v1/admin/accounts/:id` with only `status=active|inactive`.
- Scheduling state: `POST /api/v1/admin/accounts/:id/schedulable` with only the desired boolean.
- Runtime recovery: `POST /api/v1/admin/accounts/:id/recover-state`; this clears error, rate-limit, overload, and temporary scheduling state upstream.
- OAuth refresh: `POST /api/v1/admin/accounts/:id/refresh`, advertised for both `oauth` and `setup-token` resources as defined by Sub2API.
- Group status form: read `/api/v1/admin/groups/all?include_inactive=true`, then `PUT /api/v1/admin/groups/:id` with only `status=active|inactive` and read the form back for verification.
- Account groups form: read `GET /api/v1/admin/accounts/:id` plus the group inventory, require active group choices, call `POST /api/v1/admin/accounts/check-mixed-channel` with the account platform/ID and selected group IDs, then `PUT /api/v1/admin/accounts/:id` with only `group_ids` and read back for verification.
- Status and scheduling remain separate controls. Full account edits, credential backup, quota reset, and active usage polling are not exposed. RelayCtl can batch an existing allowlisted resource action through its own persistent task worker; it does not call a Sub2API bulk mutation endpoint.

## NewAPI

- Identity and version: `GET /api/status`.
- Authentication: `GET /api/status/test` with both `Authorization: Bearer <access-token>` and `New-Api-User`.
- Older versions fall back to a narrow `/api/log/stat` query.
- Channel inventory: paginated `GET /api/channel/`; only identity, normalized status, type, model/group counts, bounded timing, balance/quota counters, and multi-key counts are persisted.
- Daily edge usage: `GET /api/data/` for a rolling 30-day UTC window. Returned rows are normalized into idempotent daily total buckets.
- Request logs: paginated `GET /api/log/` separately reads successful type `2` and failed type `5` rows for a bounded UTC window. RelayCtl keeps status/error classification, whole-request seconds converted to milliseconds, first-response timing when present, model, numeric channel, group, token counts, stream flag, and SHA-256 request/upstream-request fingerprints.
- The safe NewAPI `other` field is accepted as either a JSON object or a JSON-encoded string, but only `status_code`, `error_code`, and `frt` are decoded. API keys, IPs, token names, paths, arbitrary fields, and raw payloads are ignored and never persisted.
- The standard NewAPI implementation aggregates this endpoint by time and model, so RelayCtl also persists a separate day-by-model detail stream. Compatible builds that include a non-zero `channel_id` or non-empty `use_group` gain channel/group breakdowns automatically; missing dimensions are omitted and reported as `supported_no_data`. Each successful response replaces that detail stream inside the requested window so corrected or removed upstream rows cannot leave stale rankings.
- RelayCtl does not persist `/api/data/flow` as history. That endpoint returns one aggregate for the entire requested range and includes user/token/node dimensions, so overlapping collection windows cannot be merged safely without double counting or retaining unnecessary identities.
- Cost conversion uses public `quota_per_unit` from `GET /api/status`; collection fails clearly when NewAPI data export is disabled.
- Tenant inventory: paginated `/api/user/`, the administrator-scoped `/api/token/`, `/api/subscription/admin/plans`, per-user `/api/subscription/admin/users/:id/subscriptions`, and paginated `/api/redemption/` when supported. Quota counters are converted with public `quota_per_unit`; Token and redemption values are masked before persistence.
- The official Token endpoint covers only the currently authenticated administrator. RelayCtl marks those resources `administratorSelfOnly` and reports partial credential coverage instead of implying that every user's Token is visible.
- User quota form: reread `/api/user/:id`, then call `/api/user/manage` with only `id`, `action=add_quota`, a validated `set|add|subtract` mode, and converted quota value. A final user read must match the preview.
- Token forms: reread `/api/token/:id`, then update only status through `/api/token/?status_only=true`, or retain all protected current fields while changing only remaining quota, unlimited-quota state, and expiry through `PUT /api/token/`. The final Token read must match.
- Redemption forms: reread `/api/redemption/:id`, then update only status through the status-only endpoint, or retain the current name while changing only quota and expiry through `PUT /api/redemption/`. Used redemption codes cannot be restored to unused.
- Every user-quota, Token, and redemption form requires a RelayCtl approval before any write is sent.
- The aggregate endpoint exposes total tokens but not prompt/completion/cache splits or failed-request counts. Those unavailable dimensions are recorded as quality flags instead of inferred.
- Model names from the aggregate usage response are persisted as bounded breakdown labels. Channel keys, upstream base URLs, header overrides, configured model lists, users, token names, IP addresses, and log content are never persisted.
- HTTP 200 with `success: false` is an error.
- The management access token is not a model inference key.
- Channel status: `POST /api/channel/:id/status` with only status `1` (enabled) or `2` (disabled).
- Single-channel test: `GET /api/channel/test/:id`. It sends a real upstream request, may incur a charge, and updates NewAPI response-time state.
- Balance refresh: `GET /api/channel/update_balance/:id`, advertised only for known supported non-multi-key channel types.
- Channel snapshots and balance-action audits store `balance` with its native `balanceUnit`. `balanceUsd` is retained only for genuine USD channel types; CNY, point, and native-unit balances are never relabeled as dollars.
- Channel routing form: read `GET /api/channel/:id`, available groups from `GET /api/group/`, and available models from `GET /api/channel/models_enabled`. The form permits only `weight` (`0..1,000,000`), `priority` (`-999..1,000,000`), non-empty model selections, and non-empty group selections.
- Routing values reject commas, control characters, duplicate/request-only options, models over 255 Unicode code points, and group CSV over 64 bytes. Preview reports changed fields and before/after/added/removed model-group ability combinations.
- Execution reloads and checks the canonical revision, then `PUT /api/channel/` with only `id`, `weight`, `priority`, `models`, and `group`; a final `GET /api/channel/:id` must match. Base URL, channel key, headers, proxy, type, and all other channel fields cannot be edited through RelayCtl.
- Upstream bulk channel APIs, key retrieval, and secret views are not exposed. RelayCtl can batch an existing allowlisted single-channel action through its persistent task worker; channel tests may incur upstream cost.

## RelayCtl read models

- `GET /api/v1/resources` is an internal inventory read model with search, health filters, sorting, summary counts, and pagination.
- `GET /api/v1/resources/{id}` combines one allowlisted resource with its owning instance, latest resources-collection status, contextual management actions, and ten recent safe audit records.
- `POST /api/v1/resources/{id}/actions/{action}` executes only an advertised connector action. The request body must be empty.
- `GET /api/v1/resources/{id}/forms/{form}`, `POST .../preview`, and `PATCH .../{form}` expose connector-owned, revision-checked forms; clients cannot provide an upstream path or payload shape.
- `POST /api/v1/management/previews` validates a shared allowlisted action for up to 100 resources. `GET|POST /api/v1/management/tasks`, task detail, retry, and cancel endpoints expose the persistent orchestration lifecycle with concurrency limited to `1..8`.
- `GET /api/v1/monitoring/streams` exposes normalized collector freshness and the latest safe run summary. Raw cursors, ETags, and upstream error text are excluded.
- `GET /api/v1/usage` aggregates persisted non-detail buckets, compares an equal-length previous period, and reports per-source metric coverage.
- `GET /api/v1/usage/breakdowns` reads only allowlisted persisted dimensions. NewAPI accepts `channel`, `model`, and `group`, but standard builds normally populate only `model`; absent optional dimensions return `supported_no_data`. CLIProxyAPI supports `provider`, `upstream_host`, and `api_key`.
- `GET /api/v1/reliability` returns the unified request metrics, SLO status, source quality, correlations, anomalies, capacity forecasts, and failure timeline. `GET|PATCH /api/v1/reliability/slo` reads or updates the global request SLO. Raw source keys, request fingerprints, upstream fingerprints, cursors, and source-specific private fields are never exposed.
- `GET /api/v1/tenant-operations` returns tenant economics, balance risk, anomaly rank, normalized catalog, and source coverage for at most 90 days. `PUT /api/v1/tenant-budgets/:resourceId` changes only RelayCtl's local budget row.
- `GET|POST /api/v1/management/approvals`, approval detail, approve, and reject endpoints expose the persistent approval lifecycle. Approval reruns connector revision validation before execution; clients cannot supply an upstream method, path, or extra field.
- `GET /api/v1/governance/overview` combines bounded snapshot, drift, template, suggestion, change, maintenance-window, and runbook read models. Dedicated list endpoints accept only fixed filters and cap client list limits at 500.
- `POST /api/v1/governance/snapshots/capture` snapshots connector-owned form values for all instances or one selected instance. Successful scheduled resource collection invokes the same snapshot and drift path automatically.
- Desired-state template endpoints accept only the form IDs and value shapes already validated for NewAPI `channel-routing`, CLIProxyAPI `configuration`, Sub2API `group-status`, and Sub2API `account-groups`. Templates never unlock a new connector write surface.
- Suggestion submission accepts only an optional time, an existing applicable maintenance-window ID, and `autoRollback`. It creates a `pending_approval` record; the separate empty-body approval endpoint is required before the governance worker can claim it.
- Governance execution resolves the current resource, advertised action/form, and revision again. The API never accepts an upstream path, method, headers, locator, or arbitrary request body. Form rollback is constructed from the verified before-values, while fixed actions are not assumed reversible or replay-safe.
- Runbook bindings currently accept `resource_unavailable` and a known fixed action ID. Alert evaluation can create or refresh a suggestion but cannot approve or execute it. The built-in Sub2API account binding uses `recover_state` followed by sanitized failure notification.
