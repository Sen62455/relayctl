# Architecture

RelayCtl is an out-of-band control plane. It never sits in the model request path and does not replace NewAPI, CLIProxyAPI, CPAMP, or Sub2API.

```mermaid
flowchart LR
    UI["React + Vite"] --> API["Go HTTP API"]
    API --> STORE["Store interface"]
    STORE --> PG["PostgreSQL persistence"]
    STORE -. tests / demo .-> MEM["Memory store"]
    SCHED["Collection scheduler"] --> STORE
    SCHED --> REG
    ALERT["Alert evaluator"] --> STORE
    API --> TASKS["Persistent management tasks"]
    TASKS --> STORE
    WORKER["Management worker"] --> TASKS
    WORKER --> REG
    STORE --> NOTIFY["Notification queue"]
    NOTIFY --> WEBHOOK["Webhook"]
    NOTIFY --> TELEGRAM["Telegram"]
    NOTIFY --> SMTP["SMTP"]
    API --> REG["Connector registry"]
    REG --> NEW["NewAPI"]
    REG --> CPAMP["CPAMP"]
    REG --> CPA["CLIProxyAPI"]
    REG --> SUB["Sub2API"]
```

## Metric boundary

NewAPI is an edge source by default. CPA, CPAMP, and Sub2API are upstream sources by default. The assignment can later be overridden by instance configuration or inferred from explicit `routes_to` relationships.

The API and UI do not add edge requests to upstream attempts. A single client request may cause multiple upstream attempts because of retry or failover.

## Unified request reliability path

The `requests` collection stream reads three fixed official surfaces: NewAPI `/api/log/`, Sub2API `/api/v1/admin/ops/requests`, and CLIProxyAPI `/v0/management/logs`. The first is an edge observation and the latter two are upstream observations. A global reliability report uses the edge layer whenever any edge observation exists in the loaded report/SLO data window; otherwise it falls back to upstream data and returns an explicit double-counting caveat.

Connectors normalize each record into a bounded observation with outcome, status, error class, confidence, latency, optional model/channel/account/group, token counts when officially available, and a fixed source-specific dimension map. Error classes are `client`, `channel`, `account`, `rate_limit`, `quota`, `model`, `upstream`, and `unknown`. Raw request IDs are immediately SHA-256 fingerprinted. Store validation rejects unrecognized sources, layers, dimension keys, contracts, oversized text, control characters, invalid fingerprints, and source-incompatible fields before either memory or PostgreSQL persistence.

PostgreSQL upserts on `(instance_id, source, source_key)` and removes observations older than 30 days after each successful request collection. Cursor-based collectors reread a one-minute overlap so late records can update idempotently. Sub2API bounds a high-volume first collection by repeatedly halving the requested lookback down to a 15-minute floor until it reaches the target page count; persisted observations carry `initialLookbackTruncated=true`, which the API turns into a data-quality note.

Reliability metrics use known outcomes for throughput and error rate, and nearest-rank P50/P95/P99 over rows with latency. The SLO policy evaluates its configured 1-to-30-day availability window plus 1h, 6h, and 24h burn windows; fewer than 20 known outcomes remain `insufficient_data`. Exact request correlation requires an equal SHA-256 fingerprint. Estimated correlation is a one-to-one greedy match within the bounded time gap, scored by time, model, channel, outcome, error class, and an enabled `routes_to` relation, and is always marked `estimated` with its basis and confidence.

Anomalies compare the latest hour with the preceding six hours and apply sample floors before emitting error-rate, P95 latency, or throughput changes. Capacity forecasts combine Sub2API group RPM snapshots with a two-hour request trend, or a genuine NewAPI USD balance with up to seven days of channel cost observations. The failure timeline merges anomalies, unhealthy request collectors, warning/critical capacity forecasts, and correlated request failures without persisting a second event table.

## CPAMP collection path

CPAMP uses three separate collection surfaces. The health stream probes `/health` and authenticates against `/status`. The resources stream reads `/status` into one sanitized collector resource, then enriches it from the bounded Dashboard Summary when that optional endpoint exists. The persisted attributes cover collector state/mode/transport, safe counters and activity timestamps, aggregate calls/outcomes/tokens/cost, and bounded row counts; upstream values, last-error text, and event records are discarded.

The usage stream requests a UTC daily timeline from the official monitoring analytics endpoint and normalizes reported calls, successes, failures, token categories, and estimated cost into idempotent buckets. ETag `304` preserves the prior snapshot. A `404` or `405` marks only the optional summary or analytics capability as unsupported instead of failing the CPAMP health probe or synthesizing data. CPAMP currently has no writable fixed form.

When an enabled `manages` relationship assigns a CLIProxyAPI instance to CPAMP, unscoped usage summaries and breakdowns suppress the managed CLIProxyAPI buckets to prevent double counting. Explicit instance inspection can still read those raw buckets, while topology attribution retains the CLIProxyAPI route identity and uses CPAMP as the usage authority.

## Topology and attribution

`instance_relationships` stores the operator's control-plane model independently of upstream routing configuration. A `manages` edge connects CPA Manager Plus to CLIProxyAPI. A `routes_to` edge connects a NewAPI instance or collected NewAPI channel to CLIProxyAPI or Sub2API. Relationship endpoint types are validated in the application, enabled traffic shares for one source endpoint cannot exceed 100 percent, and deletion affects future reports without rewriting persisted usage.

Each topology report loads one consistent read model containing instances, enabled and disabled relationships, NewAPI channels, collection-stream health, upstream resource capacity, and usage slices for the requested window. The application then builds route chains and keeps a quality state on every derived metric:

- `observed`: both required values belong directly to the configured endpoint.
- `estimated`: a shared upstream total is allocated by observed entry-request weight.
- `partial`: only part of the configured relationship set could be covered.
- `unavailable`: the required metric or dimension is absent.

NewAPI detail rows are joined to channels only through a real, non-zero channel external ID. Instance totals or rows with `channel_id = 0` are never copied onto named channels. Entry and upstream success rates require both success and error counters. Retry amplification is attributed upstream attempts divided by edge requests. Cost difference is attributed upstream cost minus edge billed cost.

Fault localization evaluates routing configuration, edge instance and channel state, upstream instance and resource-pool health, collection freshness, attribution coverage, and CPAMP management coverage as separate stages. Capacity reports expose available, unavailable, unknown, and attention resource counts plus attempts per available resource when that numerator exists. These diagnostics remain monitoring output; topology configuration does not execute an upstream management action.

## Connector safety

- Connectors use fixed read and write endpoint allowlists. No API accepts an arbitrary upstream method, path, header, or payload.
- Redirects are disabled so authentication headers cannot move to a different host.
- Responses are capped at 2 MiB.
- Instance timeouts are bounded between 1 and 60 seconds.
- CPA `/v0/management/usage-queue` is absent by design because a read consumes records.
- NewAPI secret/token retrieval and unrestricted channel edits are absent by design. The only editable channel settings are the weight, priority, models, and groups exposed by the fixed `channel-routing` form.
- RelayCtl has no arbitrary upstream bulk request surface. Persistent tasks compose an already allowlisted single-resource action and never accept an upstream method, path, headers, or payload.
- A CPA `401` is not automatically retried. Repeated invalid keys can trigger the upstream IP ban.
- Every API write requires a literal loopback Host and an absent or allowlisted loopback Origin. `APIM_OPERATOR_TOKEN` can additionally require a session-scoped operator header without storing that token in PostgreSQL.

## Management action path

Resource detail advertises contextual actions generated by the owning connector. The browser submits only the resource ID and advertised action ID to `POST /api/v1/resources/{id}/actions/{action}`. The application reloads the resource, checks the action against the connector allowlist, decrypts the credential server-side, and writes a `running` audit record before making the official upstream request.

Only one action may run for a resource at a time. Remote HTTP runs outside a database transaction. Completion atomically changes the audit to `succeeded` or `failed`, stores an optional upstream HTTP status and allowlisted result fields, then schedules the resource collector immediately. The UI keeps the resource locked and polls until the collector reports a successful snapshot at or after the schedule time, so stale action descriptors cannot be submitted again. Upstream response text, request payloads, credential fragments, cookies, and tokens are not stored in the audit table.

Completion writes use bounded retries for transient storage failures. A `running` operation older than two minutes is recovered as `failed` with `operation_abandoned` when audit history is read or a new operation starts, preventing a crashed process from leaving a permanent running state.

NewAPI channel tests are explicit operator actions because they send a real inference request and may cost money. CLIProxyAPI resources retain only an HMAC identity; when an action needs the official auth-file name or index, the connector rereads the auth-file inventory and resolves the HMAC entirely in server memory.

Editable resources use a separate versioned-form path. A form is built from freshly read upstream state and contains a canonical revision plus fixed field definitions and options. Preview requires that revision and reports changed fields and bounded impact data. Execution rereads the state, rejects a stale revision, sends only the connector-owned payload, and reads the result back before marking the operation successful. NewAPI limits this path to routing weight, priority, model selection, and group selection; Sub2API limits it to group status or account group membership with the official mixed-channel preflight; CLIProxyAPI limits it to eight safe runtime fields and client-key lifecycle commands. CPAMP is collection-only in this milestone and does not advertise a writable form.

CLIProxyAPI key creation and rotation use a random 32-byte base64url value. The plaintext is returned only once as `oneTimeSecret` after a successful write and read-back verification. It is not written to PostgreSQL, operation audits, logs, resource snapshots, or management tasks; later inventory uses only a masked label and an HMAC identity.

Bulk management is a RelayCtl orchestration feature rather than an upstream bulk endpoint. `POST /api/v1/management/previews` validates one action against every selected resource and requires a single platform/resource-kind/action scope. Task creation repeats that preview, requires `confirmed=true`, rejects any blocked item, accepts at most 100 unique resources, and bounds concurrency to 1 through 8. A background worker leases the task and its items for 60 seconds, runs the existing single-resource action path, and records only safe error codes. Expired running items return to the queue only for the explicit replay-safe action set. Non-idempotent actions such as channel tests and credential refreshes fail with `execution_outcome_unknown`; an operator must inspect upstream state before explicitly retrying failed items.

Cancellation is a state transition, not a claim that an accepted remote request was revoked. Queued items are finalized as canceled immediately. If an item is already running, the task becomes `cancel_requested`, remains on the worker's active polling/recovery path, and accepts no second UI cancel action. The in-flight HTTP request completes normally and records its real success or failure. Only after no queued or running items remain does the store derive a terminal `succeeded`, `partial`, `failed`, or `canceled` task state from the item summary.

Every management task item captures immutable resource/instance IDs and display names, platform, and resource kind at creation. Its live `resource_id` reference is nullable and uses `ON DELETE SET NULL`; deleting a resource or its instance therefore cannot erase the operator-visible scope or prior safe outcome. A queued orphan is finalized without executing against a replacement resource, while an expired running orphan retains `execution_outcome_unknown` when its remote outcome cannot be proven.

## Tenant billing and approval path

NewAPI and Sub2API tenant collectors append normalized `tenant_user`, `tenant_token`, `tenant_subscription`, `redemption_code`, `subscription_plan`, and `platform_quota` resources to the same atomic resource snapshot as channels, accounts, and groups. Raw Token, API Key, and redemption values are reduced to masked display values before persistence. The NewAPI Token source is explicitly administrator-self scoped; it is not presented as a complete cross-user directory.

Tenant economics reads only persisted `request_observations` and `usage_buckets`. `tenant_key` and `credential_key` are bounded upstream numeric identifiers, while charge and cost are non-negative integer microunits with an uppercase currency code. Aggregate tenant-margin windows take authority over overlapping detailed rows so revenue, cost, and request counts are not double counted. Missing charge or cost evidence remains an unavailable metric and propagates to gross margin.

Tenant budgets are local control-plane rows linked to live `tenant_user` resources. Budget creation and update lock the resource and current budget row in one short transaction, derive the instance and tenant identity from the resource, and reject a stale revision. They do not call or change the upstream platform.

Every upstream-changing tenant form declares `requiresApproval`. Submission first produces the normal connector-owned revision and impact preview, rejects unchanged requests and secret-shaped fields, and stores one pending approval. A partial unique index permits only one open `pending`, `approved`, or `executing` approval for the same resource and form. Approve, reject, execution start, and execution completion are separate short transactions with append-only events. The approved execution rereads the resource and form, verifies the stored revision, performs remote HTTP without holding a database lock, verifies the upstream state by GET, and records a terminal `succeeded` or `failed` result. Plaintext credentials and one-time secrets are excluded from approval values, results, and events.

## Configuration governance path

Configuration governance reuses connector-owned management forms as both the observation schema and the only write schema:

```text
successful resource collection / manual capture
  -> fixed-form values + field coverage
  -> immutable configuration snapshot
  -> field-level diff from the previous target/form snapshot
  -> desired-state reconciliation
  -> open/resolved drift
  -> non-executing automation suggestion
  -> operator submission
  -> explicit operator approval
  -> scheduled/maintenance-window claim
  -> fixed form/action execution
  -> read-back verification
  -> optional rollback + verification
```

Snapshot capture runs after a successful `resources` stream completes, so it follows each instance's existing collection schedule without introducing a second upstream polling loop. A manual capture endpoint can snapshot all instances or one instance. Unsupported forms, incomplete field coverage, and deleted resources are not treated as permission to infer values.

Desired-state templates are revisioned and scoped by platform, optional instance, resource kind, and form ID. Reconciliation compares only validated template fields, maintains one drift identity per template/resource/field, resolves recovered or disabled policy state, and reactivates a suggestion if the drift later recurs. PostgreSQL reconciliation scans the full eligible resource set rather than the paginated UI read model.

Suggestions and changes are separate durable records. The only automatic transitions before human action are observation, drift reconciliation, and suggestion creation. Submission produces `pending_approval`; only a separate approval call can move the change into the execution queue. The worker uses a 60-second database lease and supports the following state families:

```text
pending_approval -> approved -> scheduled -> executing -> succeeded
       |                                         |
       +-> rejected                              +-> failed
                                                        |
                                                        +-> rollback_pending -> rolled_back
                                                                              \-> rollback_failed
```

Maintenance windows are evaluated in their IANA timezone and may be global or instance-scoped. A due change outside its enabled window is deferred to the next occurrence. Form execution rereads the form revision and can roll back from a complete before-value snapshot. An expired `executing` lease for a fixed action is completed as `execution_state_unknown`, because retrying an action whose remote result is unknown could duplicate an external side effect.

Runbook bindings are allowlisted mappings from an alert rule/platform/resource kind to an action ID already advertised by that connector. Alert evaluation creates suggestions only. Failure notification reuses the alert notification delivery pipeline and contains sanitized context, never connector credentials or raw upstream responses.

`APIM_GOVERNANCE_WORKER_ENABLED=false` stops claims and rollback execution without deleting or hiding governance data. Deployments should run one scheduler/alert/management/governance worker set per production database unless the operator intentionally enables and validates leased horizontal workers.

## Security, operations, and integration plane

Phase eight adds a local identity boundary in front of every existing API route. Passwords use Argon2id with per-password salts; browser sessions use random opaque tokens whose SHA-256 hashes are stored in PostgreSQL. Session cookies are HttpOnly and SameSite=Strict, can be marked Secure, and have independent idle and absolute expirations. Password resets, account disablement, and password changes revoke affected sessions. Initial-owner creation and protection of the last enabled owner are serialized in PostgreSQL so concurrent requests cannot create two bootstrap owners or remove the final recovery account.

Six built-in roles map to stable permissions such as `resources.manage`, `approvals.approve`, and `backups.read`. The HTTP authorization table is fail closed: a registered API route without a policy returns an internal configuration error instead of inheriting access. User and API Client credentials are deliberately separate. Cookie authentication accepts only user sessions, Bearer authentication accepts only API Clients, and API Clients can receive only `*.read` or `integrations.publish`. Integration events use a per-client idempotency key, bounded attributes, and a fixed request-rate limit.

The retention worker moves complete UTC hours out of the raw table with one `DELETE ... RETURNING` statement, aggregates exactly that returned set into `request_rollups_hourly`, and independently retains rollups, collection runs, configuration snapshots, security audits, and integration events. Counts, error classes, and a fixed 24-bucket latency histogram form an associative state, so a later batch for an already closed hour can be merged without adding percentile scalars. A row arriving outside the statement snapshot remains visible in the raw tier alongside the older rollup until the next merge; it is never deleted without being counted. The reliability read model combines these non-overlapping evidence sets and only rollup hours wholly contained in the requested range; partial boundary buckets are omitted, and historical latency results are marked as estimates. A PostgreSQL advisory transaction lock permits only one retention run across replicas. Backup runs use `pg_dump` custom format, write a SHA-256 sidecar manifest, keep a configured minimum number of archives, and record sanitized results in `maintenance_runs`. Restore drills verify the archive listing and restore into a newly named isolation database that is always dropped after validation.

Prometheus uses a private registry with bounded method, route, status, and authentication-rejection labels. OTLP/HTTP traces propagate W3C trace context and export sampled server spans; no user, credential, upstream URL, or resource identifier is used as a metric label. Grafana provisioning consumes the Prometheus endpoint. The version checker performs an ETag-aware, redirect-disabled metadata request to the configured GitHub Releases repository and never downloads or installs code.

Third-party automation is contract-first: `docs/openapi-phase8.yaml` defines the integration surface, the Go SDK handles Bearer authentication and typed errors, and webhook consumers can verify versioned HMAC signatures before decoding a bounded payload. Production assets keep PostgreSQL and the API on internal networks, publish the web tier through a reverse proxy, and require explicit remote access, exact HTTPS origins, secure cookies, stable encryption material, and a one-time bootstrap owner.

## Credential encryption

Each credential receives a random 256-bit data encryption key. AES-256-GCM encrypts the credential JSON, then a master key wraps the data key with a separate AES-GCM nonce. Additional authenticated data binds the encrypted record to the instance ID and platform kind.

The API returns only `credentialConfigured`; it never returns a key fragment.

Notification channel configuration follows the same envelope-encryption model with additional authenticated data bound to the channel ID and immutable channel type. List and delivery APIs expose only a display name, channel type, configured flag, and sanitized target. Webhook URLs, signing secrets, Telegram bot tokens/chat IDs, and SMTP credentials are never returned.

## Alert lifecycle

The alert worker evaluates enabled rules every 30 seconds against normalized instance snapshots, collection-stream state, database-side resource-risk groups, and usage aggregates. A SHA-256 fingerprint binds each signal to its rule and stable scope. PostgreSQL enforces one unresolved incident per fingerprint with a partial unique index, so repeated evaluations update one occurrence counter instead of opening duplicate incidents.

Incident status follows `open → acknowledged/silenced → resolved`. Timed silence expires automatically, preserving acknowledgement when present. A condition disappearing from the next successful rule evaluation resolves the incident and queues a recovery notification. Every open, repeat, acknowledgement, silence, unsilence, recovery, and terminal notification result is written to an append-only timeline in the same transaction as its state change.

Unavailable resources are grouped by instance and resource kind. Each incident stores a count and at most three safe display-name samples; RelayCtl does not create thousands of incidents for a large account pool. The PostgreSQL risk query filters and counts candidates before returning samples, keeping recurring evaluation bounded.

Notification deliveries use a leased PostgreSQL queue. Remote calls run outside database transactions with a 10-second timeout, disabled redirects, bounded response reads, and at most three attempts. Webhooks receive a versioned JSON payload and optional `X-RelayCtl-Signature` HMAC. Telegram uses the fixed Bot API host. SMTP supports TLS, STARTTLS, or explicit unencrypted local delivery. Only response status and classified error codes are stored; remote response bodies are discarded.

## Persistence path

PostgreSQL is the default runtime store. The application embeds and verifies numbered migrations, serializes migration execution with an advisory lock, and rejects a changed checksum. Instance configuration and encrypted credentials are committed atomically. Collection workers claim due health, resource, usage, and request rows with `FOR UPDATE SKIP LOCKED`, perform remote HTTP outside database transactions, then persist each result in one short transaction. Notification and management-task workers use the same short leased-queue pattern. Management operation start and completion are also short standalone writes; partial unique indexes prevent concurrent `running` actions for the same resource, duplicate unresolved alert fingerprints, and duplicate open approvals for the same resource form.

`management_tasks` stores the operator-visible task state and concurrency limit, while `management_task_items` stores ordered per-resource state, attempts, leases, safe error codes, and immutable resource/instance scope snapshots. The optional live-resource link is cleared on deletion without deleting the item history. Task data remains readable when `APIM_MANAGEMENT_WORKER_ENABLED=false`; enabling the worker resumes queued work, continues `cancel_requested` finalization, and recovers expired leases according to replay safety.

Resource collection uses an atomic mark-and-sweep snapshot: incoming identities are upserted and resources missing from a successful full snapshot are soft deleted. A failed or `304 Not Modified` collection never retires resources. Usage buckets use `(instance_id, source_stream, source_key)` as the idempotency boundary so replay updates an existing bucket instead of duplicating it. Process-local rolling counters can opt into a conservative maximum merge, while reports aggregate both daily and subdaily buckets into UTC days. `total_tokens` is stored independently from provider-specific input/output/cache splits so aggregate-only sources such as NewAPI are not mislabeled.

Detail usage buckets use dedicated source streams. Top-level summaries explicitly exclude `usage_dimensions`, so a NewAPI request is not counted once in the daily total and again in a model or optional channel/group row. Standard NewAPI builds normally supply model-only detail; missing optional dimensions remain honest no-data states. Each successful NewAPI usage response atomically replaces `usage_dimensions` rows inside its declared time window, including empty snapshots, while `304 Not Modified` leaves the prior snapshot untouched. Breakdown queries aggregate only their allowlisted source stream and dimension, compute the equal-length previous period in PostgreSQL, and hash public row keys before returning them. CLIProxyAPI breakdowns expose only the already persisted short API-key fingerprint, never the raw `source_key`.

The HTTP layer exposes purpose-built read models rather than raw database rows. Resource detail includes the normalized resources collector state; monitoring streams expose safe status and latest-run fields; usage reports distinguish `available`, `partial`, `supported_no_data`, and `unavailable`; topology reports independently distinguish `observed`, `estimated`, `partial`, and `unavailable`. This lets the UI show a real zero separately from a missing upstream metric.

Every configuration or credential change increments `config_revision`. A probe result only updates the latest instance snapshot when its expected revision still matches, preventing a slow request from overwriting newer settings.
