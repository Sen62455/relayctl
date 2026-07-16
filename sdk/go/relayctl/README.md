# RelayCtl Go SDK

This dependency-free SDK publishes normalized third-party events and verifies
RelayCtl outbound webhook v1 signatures.

```go
client, err := relayctl.NewClient(
    "https://relayctl.example.com",
    os.Getenv("RELAYCTL_API_TOKEN"),
    relayctl.WithTimeout(10*time.Second),
)
if err != nil {
    return err
}

result, err := client.PublishEvents(ctx, []relayctl.Event{{
    IdempotencyKey: "vendor-alert-7842",
    Type:           "vendor.account.unavailable",
    OccurredAt:     time.Now(),
    Severity:       relayctl.SeverityCritical,
    Title:          "Upstream account unavailable",
    Summary:        "The vendor disabled scheduling after repeated failures.",
    Attributes:     map[string]any{"accountId": "42"},
}})
```

Rate limits and timeouts are inspectable without parsing error strings:

```go
if errors.Is(err, relayctl.ErrRateLimited) {
    var apiErr *relayctl.APIError
    if errors.As(err, &apiErr) {
        // Retry no earlier than apiErr.RetryAfter.
    }
}
if errors.Is(err, relayctl.ErrTimeout) {
    // The idempotency key makes a later retry safe.
}
```

Verify a webhook against the exact bytes read from the request body:

```go
err := relayctl.VerifyWebhook(
    body,
    request.Header.Get(relayctl.WebhookSignatureHeader),
    webhookSecret,
)
```

The SDK does not log requests, responses, API tokens, or webhook secrets. Never
put an API token in a URL or an event attribute. Non-loopback endpoints must use
HTTPS. `PublishEvents` validates the 1 MiB encoded request limit before sending;
split larger batches while preserving each event's idempotency key. See
`docs/integration-api.md` in the RelayCtl repository for the complete wire
contract.
