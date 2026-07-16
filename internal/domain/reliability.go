package domain

import (
	"encoding/json"
	"time"
)

const (
	RequestSourceSub2APIOps = "sub2api_ops"
	RequestSourceNewAPILogs = "newapi_logs"
	RequestSourceCPALogs    = "cliproxyapi_logs"
)

const (
	RequestOutcomeSuccess = "success"
	RequestOutcomeError   = "error"
	RequestOutcomeUnknown = "unknown"
)

const (
	ErrorClassNone      = "none"
	ErrorClassClient    = "client"
	ErrorClassChannel   = "channel"
	ErrorClassAccount   = "account"
	ErrorClassRateLimit = "rate_limit"
	ErrorClassQuota     = "quota"
	ErrorClassModel     = "model"
	ErrorClassUpstream  = "upstream"
	ErrorClassUnknown   = "unknown"
)

const (
	ConfidenceExact  = "exact"
	ConfidenceHigh   = "high"
	ConfidenceMedium = "medium"
	ConfidenceLow    = "low"
)

// RequestObservation is a sanitized request-level signal. SourceKey and the
// fingerprints are persistence-only fields and are never exposed by the API.
type RequestObservation struct {
	ID                       int64            `json:"id,omitempty"`
	InstanceID               string           `json:"instanceId"`
	InstanceName             string           `json:"instanceName,omitempty"`
	Kind                     PlatformKind     `json:"kind,omitempty"`
	MeasurementLayer         MeasurementLayer `json:"measurementLayer"`
	Source                   string           `json:"source"`
	SourceKey                string           `json:"-"`
	OccurredAt               time.Time        `json:"occurredAt"`
	Outcome                  string           `json:"outcome"`
	StatusCode               int              `json:"statusCode,omitempty"`
	ErrorClass               string           `json:"errorClass"`
	ErrorCode                string           `json:"errorCode,omitempty"`
	ClassificationConfidence string           `json:"classificationConfidence"`
	LatencyMS                *int64           `json:"latencyMs,omitempty"`
	TTFTMS                   *int64           `json:"ttftMs,omitempty"`
	Model                    string           `json:"model,omitempty"`
	Channel                  string           `json:"channel,omitempty"`
	Account                  string           `json:"account,omitempty"`
	Group                    string           `json:"group,omitempty"`
	TenantKey                string           `json:"tenantKey,omitempty"`
	CredentialKey            string           `json:"credentialKey,omitempty"`
	ChargeMicrounits         *int64           `json:"chargeMicrounits,omitempty"`
	CostMicrounits           *int64           `json:"costMicrounits,omitempty"`
	Currency                 string           `json:"currency,omitempty"`
	RequestFingerprint       string           `json:"-"`
	UpstreamFingerprint      string           `json:"-"`
	InputTokens              int64            `json:"inputTokens,omitempty"`
	OutputTokens             int64            `json:"outputTokens,omitempty"`
	Dimensions               map[string]any   `json:"dimensions"`
}

type RequestCollection struct {
	Observations []RequestObservation
	CollectedAt  time.Time
	Cursor       json.RawMessage
	CursorReset  bool
}

type RequestObservationFilter struct {
	InstanceID string
	From       time.Time
	To         time.Time
}

// RequestRollupHourly is the mergeable statistical read model retained after
// request-level evidence expires. Histogram buckets are stable schema data;
// callers must use the shared bucket boundaries when estimating percentiles.
type RequestRollupHourly struct {
	InstanceID       string
	InstanceName     string
	Kind             PlatformKind
	MeasurementLayer MeasurementLayer
	Source           string
	BucketStart      time.Time
	Requests         int64
	Successes        int64
	Errors           int64
	Unknowns         int64
	LatencySamples   int64
	LatencyHistogram []int64
	ErrorClassCounts []int64
}

type SLOPolicy struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	TargetPercent      float64   `json:"targetPercent"`
	LatencyObjectiveMS int64     `json:"latencyObjectiveMs"`
	WindowDays         int       `json:"windowDays"`
	Provisional        bool      `json:"provisional"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

type ReliabilityFilter struct {
	InstanceID string
	From       time.Time
	To         time.Time
}

type ReliabilityMetricSummary struct {
	Requests            int64    `json:"requests"`
	KnownOutcomes       int64    `json:"knownOutcomes"`
	Successes           int64    `json:"successes"`
	Errors              int64    `json:"errors"`
	ThroughputPerMinute *float64 `json:"throughputPerMinute,omitempty"`
	ErrorRatePercent    *float64 `json:"errorRatePercent,omitempty"`
	P50LatencyMS        *int64   `json:"p50LatencyMs,omitempty"`
	P95LatencyMS        *int64   `json:"p95LatencyMs,omitempty"`
	P99LatencyMS        *int64   `json:"p99LatencyMs,omitempty"`
	LatencySamples      int64    `json:"latencySamples"`
	LatencyCoverage     float64  `json:"latencyCoveragePercent"`
	OutcomeCoverage     float64  `json:"outcomeCoveragePercent"`
}

type ReliabilityPoint struct {
	Timestamp           time.Time `json:"timestamp"`
	Requests            int64     `json:"requests"`
	Errors              int64     `json:"errors"`
	ThroughputPerMinute float64   `json:"throughputPerMinute"`
	ErrorRatePercent    *float64  `json:"errorRatePercent,omitempty"`
	P95LatencyMS        *int64    `json:"p95LatencyMs,omitempty"`
}

type ErrorClassSummary struct {
	Class   string  `json:"class"`
	Count   int64   `json:"count"`
	Percent float64 `json:"percent"`
}

type SLOBurnWindow struct {
	Label              string   `json:"label"`
	WindowSeconds      int64    `json:"windowSeconds"`
	KnownOutcomes      int64    `json:"knownOutcomes"`
	Errors             int64    `json:"errors"`
	SuccessRatePercent *float64 `json:"successRatePercent,omitempty"`
	BurnRate           *float64 `json:"burnRate,omitempty"`
	State              string   `json:"state"`
}

type SLOStatus struct {
	Policy                      SLOPolicy       `json:"policy"`
	State                       string          `json:"state"`
	WindowFrom                  time.Time       `json:"windowFrom"`
	WindowTo                    time.Time       `json:"windowTo"`
	SuccessRatePercent          *float64        `json:"successRatePercent,omitempty"`
	LatencyCompliancePercent    *float64        `json:"latencyCompliancePercent,omitempty"`
	ErrorBudgetRemainingPercent *float64        `json:"errorBudgetRemainingPercent,omitempty"`
	KnownOutcomes               int64           `json:"knownOutcomes"`
	LatencySamples              int64           `json:"latencySamples"`
	Windows                     []SLOBurnWindow `json:"windows"`
}

type ReliabilitySource struct {
	InstanceID            string                   `json:"instanceId"`
	InstanceName          string                   `json:"instanceName"`
	Kind                  PlatformKind             `json:"kind"`
	MeasurementLayer      MeasurementLayer         `json:"measurementLayer"`
	Source                string                   `json:"source"`
	Requests              int64                    `json:"requests"`
	KnownOutcomes         int64                    `json:"knownOutcomes"`
	LatencySamples        int64                    `json:"latencySamples"`
	OutcomeCoverage       float64                  `json:"outcomeCoveragePercent"`
	LatencyCoverage       float64                  `json:"latencyCoveragePercent"`
	LastObservedAt        *time.Time               `json:"lastObservedAt,omitempty"`
	Freshness             string                   `json:"freshness"`
	CollectionStreamState string                   `json:"collectionStreamState"`
	Metrics               ReliabilityMetricSummary `json:"metrics"`
}

type CorrelationMember struct {
	InstanceID       string           `json:"instanceId"`
	InstanceName     string           `json:"instanceName"`
	Kind             PlatformKind     `json:"kind"`
	MeasurementLayer MeasurementLayer `json:"measurementLayer"`
	Source           string           `json:"source"`
	OccurredAt       time.Time        `json:"occurredAt"`
	OffsetMS         int64            `json:"offsetMs"`
	Outcome          string           `json:"outcome"`
	ErrorClass       string           `json:"errorClass"`
	Model            string           `json:"model,omitempty"`
	Channel          string           `json:"channel,omitempty"`
}

type RequestCorrelation struct {
	ID         string              `json:"id"`
	OccurredAt time.Time           `json:"occurredAt"`
	Confidence string              `json:"confidence"`
	Score      float64             `json:"score"`
	Estimated  bool                `json:"estimated"`
	Basis      []string            `json:"basis"`
	Members    []CorrelationMember `json:"members"`
}

type ReliabilityAnomaly struct {
	ID                  string     `json:"id"`
	Type                string     `json:"type"`
	Severity            string     `json:"severity"`
	StartedAt           time.Time  `json:"startedAt"`
	EndedAt             *time.Time `json:"endedAt,omitempty"`
	InstanceID          string     `json:"instanceId,omitempty"`
	InstanceName        string     `json:"instanceName,omitempty"`
	Title               string     `json:"title"`
	Detail              string     `json:"detail"`
	Confidence          string     `json:"confidence"`
	SampleCount         int64      `json:"sampleCount"`
	BaselineSampleCount int64      `json:"baselineSampleCount"`
	CurrentValue        *float64   `json:"currentValue,omitempty"`
	BaselineValue       *float64   `json:"baselineValue,omitempty"`
	Unit                string     `json:"unit,omitempty"`
	BaselineWindow      string     `json:"baselineWindow"`
}

type CapacityForecast struct {
	InstanceID       string     `json:"instanceId"`
	InstanceName     string     `json:"instanceName"`
	ResourceID       string     `json:"resourceId"`
	ResourceName     string     `json:"resourceName"`
	Metric           string     `json:"metric"`
	Unit             string     `json:"unit"`
	Current          float64    `json:"current"`
	Limit            float64    `json:"limit"`
	Remaining        float64    `json:"remaining"`
	Utilization      float64    `json:"utilizationPercent"`
	TrendPerHour     *float64   `json:"trendPerHour,omitempty"`
	HoursRemaining   *float64   `json:"hoursRemaining,omitempty"`
	EstimatedExhaust *time.Time `json:"estimatedExhaustAt,omitempty"`
	State            string     `json:"state"`
	Confidence       string     `json:"confidence"`
	Basis            string     `json:"basis"`
}

type ReliabilityTimelineEvent struct {
	ID           string     `json:"id"`
	OccurredAt   time.Time  `json:"occurredAt"`
	EndedAt      *time.Time `json:"endedAt,omitempty"`
	Type         string     `json:"type"`
	Severity     string     `json:"severity"`
	InstanceID   string     `json:"instanceId,omitempty"`
	InstanceName string     `json:"instanceName,omitempty"`
	Title        string     `json:"title"`
	Detail       string     `json:"detail"`
	Confidence   string     `json:"confidence"`
}

type ReliabilityReport struct {
	GeneratedAt       time.Time                  `json:"generatedAt"`
	From              time.Time                  `json:"from"`
	To                time.Time                  `json:"to"`
	PrimaryLayer      MeasurementLayer           `json:"primaryLayer"`
	Metrics           ReliabilityMetricSummary   `json:"metrics"`
	SLO               SLOStatus                  `json:"slo"`
	Points            []ReliabilityPoint         `json:"points"`
	Errors            []ErrorClassSummary        `json:"errors"`
	Sources           []ReliabilitySource        `json:"sources"`
	Correlations      []RequestCorrelation       `json:"correlations"`
	Anomalies         []ReliabilityAnomaly       `json:"anomalies"`
	CapacityForecasts []CapacityForecast         `json:"capacityForecasts"`
	Timeline          []ReliabilityTimelineEvent `json:"timeline"`
	Notes             []string                   `json:"notes"`
}
