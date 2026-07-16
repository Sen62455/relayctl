package relayctl

import (
	"encoding/json"
	"time"
)

const (
	MaxEventsPerBatch   = 100
	MaxAttributesBytes  = 16 * 1024
	MaxRequestBodyBytes = 1 << 20
)

type Severity string

const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

// Event is a normalized third-party event submitted to RelayCtl.
// IdempotencyKey is scoped to the API client that publishes the event.
type Event struct {
	IdempotencyKey string         `json:"idempotencyKey"`
	Type           string         `json:"type"`
	OccurredAt     time.Time      `json:"occurredAt"`
	Severity       Severity       `json:"severity"`
	Title          string         `json:"title"`
	Summary        string         `json:"summary"`
	Attributes     map[string]any `json:"attributes"`
}

type EventResult struct {
	IdempotencyKey string `json:"idempotencyKey"`
	Status         string `json:"status"`
}

type PublishEventsResult struct {
	Accepted   int           `json:"accepted"`
	Duplicates int           `json:"duplicates"`
	Results    []EventResult `json:"results"`
}

// WebhookEnvelope is the stable outer envelope for RelayCtl outbound webhook v1.
// Incident remains RawMessage so receivers can tolerate additive incident fields.
type WebhookEnvelope struct {
	SchemaVersion int             `json:"schemaVersion"`
	EventType     string          `json:"eventType"`
	GeneratedAt   time.Time       `json:"generatedAt"`
	Incident      json.RawMessage `json:"incident,omitempty"`
	Test          bool            `json:"test,omitempty"`
}
