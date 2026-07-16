package domain

import "time"

const (
	AlertRuleInstanceDown        = "instance_down"
	AlertRuleCollectorStale      = "collector_stale"
	AlertRuleResourceUnavailable = "resource_unavailable"
	AlertRuleCollectionFailures  = "collection_failures"
	AlertRuleUsageThreshold      = "usage_threshold"
	AlertRuleCostBudget          = "cost_budget"

	AlertSeverityInfo     = "info"
	AlertSeverityWarning  = "warning"
	AlertSeverityCritical = "critical"

	AlertIncidentOpen         = "open"
	AlertIncidentAcknowledged = "acknowledged"
	AlertIncidentSilenced     = "silenced"
	AlertIncidentResolved     = "resolved"

	NotificationWebhook  = "webhook"
	NotificationTelegram = "telegram"
	NotificationEmail    = "email"
)

type AlertRule struct {
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	Type                string     `json:"type"`
	Severity            string     `json:"severity"`
	Enabled             bool       `json:"enabled"`
	Builtin             bool       `json:"builtin"`
	InstanceID          string     `json:"instanceId,omitempty"`
	InstanceName        string     `json:"instanceName,omitempty"`
	Stream              string     `json:"stream,omitempty"`
	ResourceKind        string     `json:"resourceKind,omitempty"`
	Metric              string     `json:"metric,omitempty"`
	Threshold           float64    `json:"threshold"`
	WindowSeconds       int        `json:"windowSeconds"`
	ConsecutiveFailures int        `json:"consecutiveFailures"`
	StaleAfterSeconds   int        `json:"staleAfterSeconds"`
	CreatedAt           time.Time  `json:"createdAt"`
	UpdatedAt           time.Time  `json:"updatedAt"`
	DeletedAt           *time.Time `json:"-"`
}

type AlertSignal struct {
	Fingerprint  string         `json:"-"`
	RuleID       string         `json:"-"`
	Severity     string         `json:"-"`
	Title        string         `json:"-"`
	Detail       string         `json:"-"`
	InstanceID   string         `json:"-"`
	ResourceKind string         `json:"-"`
	Value        float64        `json:"-"`
	Threshold    float64        `json:"-"`
	Context      map[string]any `json:"-"`
}

type AlertIncident struct {
	ID               string         `json:"id"`
	RuleID           string         `json:"ruleId"`
	RuleName         string         `json:"ruleName"`
	RuleType         string         `json:"ruleType"`
	Fingerprint      string         `json:"-"`
	Severity         string         `json:"severity"`
	Status           string         `json:"status"`
	Title            string         `json:"title"`
	Detail           string         `json:"detail"`
	InstanceID       string         `json:"instanceId,omitempty"`
	InstanceName     string         `json:"instanceName,omitempty"`
	ResourceKind     string         `json:"resourceKind,omitempty"`
	Value            float64        `json:"value"`
	Threshold        float64        `json:"threshold"`
	Context          map[string]any `json:"context"`
	FirstTriggeredAt time.Time      `json:"firstTriggeredAt"`
	LastTriggeredAt  time.Time      `json:"lastTriggeredAt"`
	OccurrenceCount  int            `json:"occurrenceCount"`
	AcknowledgedAt   *time.Time     `json:"acknowledgedAt,omitempty"`
	AcknowledgedBy   string         `json:"acknowledgedBy,omitempty"`
	SilencedUntil    *time.Time     `json:"silencedUntil,omitempty"`
	SilencedBy       string         `json:"silencedBy,omitempty"`
	ResolvedAt       *time.Time     `json:"resolvedAt,omitempty"`
	UpdatedAt        time.Time      `json:"updatedAt"`
}

type AlertIncidentFilter struct {
	Status     string
	Severity   string
	RuleType   string
	InstanceID string
	Query      string
	Offset     int
	Limit      int
}

type AlertIncidentSummary struct {
	Active       int `json:"active"`
	Open         int `json:"open"`
	Acknowledged int `json:"acknowledged"`
	Silenced     int `json:"silenced"`
	Resolved     int `json:"resolved"`
	Critical     int `json:"critical"`
	Warning      int `json:"warning"`
	Info         int `json:"info"`
}

type AlertIncidentPage struct {
	Items      []AlertIncident      `json:"items"`
	Summary    AlertIncidentSummary `json:"summary"`
	Pagination Pagination           `json:"pagination"`
}

type AlertTimelineEvent struct {
	ID         int64          `json:"id"`
	IncidentID string         `json:"incidentId"`
	Type       string         `json:"type"`
	Actor      string         `json:"actor"`
	Message    string         `json:"message"`
	Details    map[string]any `json:"details"`
	OccurredAt time.Time      `json:"occurredAt"`
}

type ResourceRiskGroup struct {
	InstanceID   string             `json:"instanceId"`
	InstanceName string             `json:"instanceName"`
	Kind         string             `json:"kind"`
	Count        int                `json:"count"`
	Samples      []ExternalResource `json:"samples"`
}

type NotificationChannel struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Type       string     `json:"type"`
	Enabled    bool       `json:"enabled"`
	Configured bool       `json:"configured"`
	Target     string     `json:"target"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
	DeletedAt  *time.Time `json:"-"`
}

type NotificationDelivery struct {
	ID             string     `json:"id"`
	IncidentID     string     `json:"incidentId,omitempty"`
	ChannelID      string     `json:"channelId"`
	ChannelName    string     `json:"channelName"`
	ChannelType    string     `json:"channelType"`
	EventType      string     `json:"eventType"`
	Status         string     `json:"status"`
	AttemptCount   int        `json:"attemptCount"`
	NextAttemptAt  time.Time  `json:"nextAttemptAt"`
	LastAttemptAt  *time.Time `json:"lastAttemptAt,omitempty"`
	DeliveredAt    *time.Time `json:"deliveredAt,omitempty"`
	ResponseStatus *int       `json:"responseStatus,omitempty"`
	ErrorCode      string     `json:"errorCode,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
	LeaseOwner     string     `json:"-"`
	LeaseUntil     time.Time  `json:"-"`
}

type NotificationDeliveryFilter struct {
	Status    string
	ChannelID string
	Limit     int
}

type NotificationDeliveryCompletion struct {
	DeliveryID     string
	Worker         string
	AttemptedAt    time.Time
	Delivered      bool
	ResponseStatus int
	ErrorCode      string
	RetryAt        *time.Time
}
