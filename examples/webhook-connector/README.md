# Webhook connector example

This receiver verifies the RelayCtl webhook v1 signature before decoding JSON,
requires the delivery identifier, bounds request size, and configures HTTP server
timeouts. It deliberately logs only delivery metadata, never payloads or secrets.

```powershell
$env:RELAYCTL_WEBHOOK_SECRET = "replace-with-channel-secret"
$env:LISTEN_ADDR = "127.0.0.1:8090"
go run .
```

Configure the RelayCtl notification channel URL as
`https://connector.example.com/webhooks/relayctl`. Production receivers should
enqueue each delivery transactionally, deduplicate on `X-RelayCtl-Delivery`, and
return a 2xx response only after the enqueue commits.

RelayCtl rejects non-loopback HTTP webhook URLs. The example's default HTTP
listener is for loopback development only; expose a production receiver through
HTTPS.
