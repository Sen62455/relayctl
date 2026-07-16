# Integration API and connector contract

This document defines the RelayCtl phase 8 contract for inbound third-party
events and outbound webhooks. The normative machine-readable definition is
[`openapi-phase8.yaml`](./openapi-phase8.yaml).

## Compatibility

- The inbound API is versioned in its path: `/api/v1`.
- Outbound webhooks carry `schemaVersion: 1` and
  `X-RelayCtl-Webhook-Version: 1`.
- New optional JSON fields may be added within a version. Connectors must ignore
  unknown fields when possible.
- A field is not removed, renamed, or given a new meaning within a version.
- Breaking changes require a new API or webhook version and an overlap period.

## Authentication

Inbound connector requests use a dedicated API client token:

```http
Authorization: Bearer <api-client-token>
```

The token requires the `integrations.publish` permission. It is distinct
from an operator login session, the local operator token, and every upstream
management credential. Send it only in the Authorization header over HTTPS.
RelayCtl stores a one-way token digest and shows the plaintext only when a token
is created or rotated.

Do not put tokens in URLs, event attributes, command arguments, logs, exception
messages, or tracing baggage. The official SDK does not log requests, responses,
tokens, or webhook secrets.

### Rotate an API client token

An authenticated user with `api_clients.manage` can rotate an existing API
client in place:

```http
POST /api/v1/security/api-clients/{id}/rotate
Content-Type: application/json
X-RelayCtl-Operator-Token: <operator-token-if-configured>

{"revision": 3}
```

The request body accepts only the client's current `revision`. The normal
management-write Host/Origin boundary applies, and
`X-RelayCtl-Operator-Token` is mandatory when `APIM_OPERATOR_TOKEN` is
configured. API client Bearer tokens cannot call this user-only endpoint.

A successful response returns HTTP `200` with the same client identity, an
incremented revision, a new token prefix, and `oneTimeSecret`. The old token is
invalid as soon as this response is committed. RelayCtl clears `lastUsedAt` and
stores only the new token digest; the plaintext is never available from list or
edit endpoints and cannot be recovered after the response is dismissed.

Concurrent or stale rotation attempts return HTTP `409 Conflict` and never
return a secret. Fetch the current API client, confirm that another operator did
not already complete the intended rotation, then deliberately retry with its
new revision. Do not automatically retry a rotation after a timeout because the
outcome may be unknown; first test the old token and refresh the client record.

## Publish events

`POST /api/v1/integrations/events` accepts one atomic batch with 1 through 100
events. The exact UTF-8 encoded JSON request body must not exceed 1,048,576
bytes (1 MiB). Per-event limits are local bounds, not space reserved for every
item; a batch using several large `attributes` or text fields may need to be
split before reaching 100 events. Set `Content-Type: application/json` and
`Accept: application/json`.

```json
{
  "events": [
    {
      "idempotencyKey": "vendor-alert-7842",
      "type": "vendor.account.unavailable",
      "occurredAt": "2026-07-16T01:02:03Z",
      "severity": "critical",
      "title": "Upstream account unavailable",
      "summary": "The vendor disabled scheduling after repeated failures.",
      "attributes": {
        "accountId": "42",
        "region": "hk"
      }
    }
  ]
}
```

### Event fields

| Field | Contract |
| --- | --- |
| `idempotencyKey` | Required, 1-128 bytes, no surrounding whitespace. Unique within a request. Reuse it when retrying the same logical event. |
| `type` | Required, 1-100 bytes, no surrounding whitespace. Use a stable, namespaced value such as `vendor.account.unavailable`. |
| `occurredAt` | Required RFC 3339 timestamp with an offset. RelayCtl normalizes it to UTC. |
| `severity` | Required: `info`, `warning`, or `critical`. |
| `title` | Required, 1-200 bytes, no surrounding whitespace. |
| `summary` | Required string, up to 2,000 bytes; it may be empty. Do not include credentials or raw upstream responses. |
| `attributes` | Required JSON object, at most 16,384 bytes for each encoded object. The 1 MiB whole-request limit also applies. Use bounded identifiers and operational context only. Never include tokens, cookies, headers, prompts, or response bodies. |

The entire batch is rejected when any item is invalid. RelayCtl does not persist
the valid subset of an invalid batch. Within a valid batch, `accepted` and
`duplicate` are the only item outcomes.

### Accepted response

A valid request returns HTTP `202 Accepted`, including when every item is a
duplicate. `results` preserves request order.

```json
{
  "data": {
    "accepted": 1,
    "duplicates": 1,
    "results": [
      {"idempotencyKey": "vendor-alert-7842", "status": "accepted"},
      {"idempotencyKey": "vendor-alert-7843", "status": "duplicate"}
    ]
  }
}
```

Idempotency is scoped to `(API client, idempotencyKey)`. While the prior event is
retained, retrying with the same key does not create another event. Treat keys as
permanently assigned to their logical events and do not depend on server
retention to make a key reusable.

### Errors and retries

Errors use the common envelope:

```json
{
  "error": {
    "code": "rate_limited",
    "message": "API client rate limit exceeded"
  }
}
```

| Status | Meaning | Client action |
| --- | --- | --- |
| `400` | Invalid JSON, field, or batch | Fix the request; do not retry unchanged. |
| `401` | Missing, invalid, expired, or revoked token | Rotate or replace the token. |
| `403` | Token lacks the required permission | Change the API client role or permission. |
| `413` | Encoded request exceeds 1,048,576 bytes | Split or reduce the batch. |
| `429` | Per-client rate limit reached | Honor `Retry-After`, then retry with the same keys. |
| `503` | Storage or service temporarily unavailable | Back off with jitter and retry with the same keys. |

A network timeout has an unknown outcome. Retry the same batch with the same
idempotency keys. Do not generate new keys. Bound retries, use exponential
backoff with jitter, and stop retrying permanent 4xx errors.

Example without exposing the token in process arguments:

```sh
curl --fail-with-body \
  --header "Authorization: Bearer ${RELAYCTL_API_TOKEN}" \
  --header 'Content-Type: application/json' \
  --data @events.json \
  https://relayctl.example.com/api/v1/integrations/events
```

## Outbound webhook v1

RelayCtl alert notification channels send an HTTP POST with these headers:

| Header | Value |
| --- | --- |
| `Content-Type` | `application/json` |
| `User-Agent` | `RelayCtl-Notifier/1.0` |
| `X-RelayCtl-Webhook-Version` | `1` |
| `X-RelayCtl-Delivery` | Stable delivery ID. It does not change when RelayCtl retries the delivery. |
| `X-RelayCtl-Timestamp` | RFC 3339 UTC time at which this attempt was generated. |
| `X-RelayCtl-Signature` | `sha256=` followed by 64 lowercase hexadecimal characters. Present when a channel secret is configured. |

The signature is calculated over the exact HTTP request-body bytes:

```text
signature = "sha256=" + hex_lower(HMAC_SHA256(UTF8(secret), raw_body))
```

Do not parse and reserialize JSON before verification. Decode the hexadecimal
digest, require exactly 32 bytes, calculate HMAC-SHA256 over the raw body, and
compare digests in constant time. Reject a missing signature when the channel is
configured with a secret.

The timestamp and delivery headers are delivery metadata; webhook v1 signs the
body only for compatibility with existing RelayCtl receivers. The timestamp
header equals the signed payload's `generatedAt`. Reject a missing, malformed,
or mismatched timestamp. For replay control, validate signed `generatedAt`
against an appropriate window and persist `X-RelayCtl-Delivery` as a unique
processing key. RelayCtl requires HTTPS for non-loopback receivers; loopback
HTTP is available only for local development. Rotate secrets if captured
delivery traffic may have been exposed.

### Payload

```json
{
  "schemaVersion": 1,
  "eventType": "opened",
  "generatedAt": "2026-07-16T01:02:03Z",
  "incident": {
    "id": "8f8dd034-852f-4a3e-8bbd-150e689f53f4",
    "ruleId": "7f60b1d0-f69c-4d7c-8134-da315f0c7475",
    "ruleName": "Instance offline",
    "ruleType": "instance_down",
    "severity": "critical",
    "status": "open",
    "title": "CPA is offline",
    "detail": "The latest health probe failed.",
    "context": {},
    "firstTriggeredAt": "2026-07-16T01:01:30Z",
    "lastTriggeredAt": "2026-07-16T01:01:30Z",
    "occurrenceCount": 1,
    "updatedAt": "2026-07-16T01:01:30Z"
  }
}
```

Current `eventType` values are `opened`, `acknowledged`, `silenced`, `resolved`,
`automation_failed`, and `test`. Test deliveries set `test: true` and omit
`incident`. Receivers must branch on `eventType` and tolerate additive incident
fields.

RelayCtl treats every 2xx response as success. Redirects are not followed.
Timeouts, `408`, `429`, and 5xx responses are retryable up to the bounded
notification attempt limit; other 4xx responses are permanent. Receivers should
enqueue durably and return 2xx quickly instead of performing slow work inline.

## Go SDK

The dependency-free module is located at `sdk/go/relayctl`:

```go
client, err := relayctl.NewClient(
    relayCtlURL,
    os.Getenv("RELAYCTL_API_TOKEN"),
    relayctl.WithTimeout(10*time.Second),
)
result, err := client.PublishEvents(ctx, events)
```

- `errors.Is(err, relayctl.ErrRateLimited)` identifies HTTP 429.
- `errors.As(err, *relayctl.APIError)` exposes status, safe error code,
  `RetryAfter`, and an optional request ID.
- `errors.Is(err, relayctl.ErrTimeout)` identifies client or context deadlines.
- `relayctl.VerifyWebhook(body, signature, secret)` verifies webhook v1 without
  logging or transforming the body.
- `PublishEvents` rejects an encoded body over 1 MiB before sending it. Split
  the batch and reuse each event's original idempotency key.
- The SDK requires HTTPS except for loopback HTTP development endpoints.

See `examples/webhook-connector` for a bounded receiver with HTTP server
timeouts and safe logging.

## Connector release checklist

1. Create a dedicated least-privilege API client; never reuse an administrator
   or upstream management credential.
2. Keep the API token and webhook secret in a secret store or protected
   environment variable.
3. Use stable event types and durable idempotency keys.
4. Strip secrets and raw payloads before creating attributes or summaries.
5. Bound connect, TLS, response-header, and total request timeouts.
6. Honor `Retry-After` and retry only with the original idempotency keys.
7. Verify webhooks before decoding, bound request bodies, and deduplicate
   delivery IDs in durable storage.
8. Return 2xx only after durable acceptance; monitor rejected and delayed
   deliveries without recording their secret-bearing bodies.
9. Test token revocation, secret rotation, 429 handling, timeout recovery, and
   duplicate delivery behavior before production rollout.
