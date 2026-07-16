package domain

import "time"

const (
	GovernanceSuggestionSuggested = "suggested"
	GovernanceSuggestionSubmitted = "submitted"
	GovernanceSuggestionDismissed = "dismissed"
	GovernanceSuggestionExpired   = "expired"

	GovernanceChangePendingApproval = "pending_approval"
	GovernanceChangeApproved        = "approved"
	GovernanceChangeScheduled       = "scheduled"
	GovernanceChangeExecuting       = "executing"
	GovernanceChangeSucceeded       = "succeeded"
	GovernanceChangeFailed          = "failed"
	GovernanceChangeRollbackPending = "rollback_pending"
	GovernanceChangeRolledBack      = "rolled_back"
	GovernanceChangeRollbackFailed  = "rollback_failed"
	GovernanceChangeRejected        = "rejected"
	GovernanceChangeCanceled        = "canceled"
)

type ConfigSnapshot struct {
	ID            string         `json:"id"`
	InstanceID    string         `json:"instanceId"`
	InstanceName  string         `json:"instanceName"`
	Platform      PlatformKind   `json:"platform"`
	ResourceID    string         `json:"resourceId"`
	ResourceName  string         `json:"resourceName"`
	ResourceKind  string         `json:"resourceKind"`
	FormID        string         `json:"formId"`
	Source        string         `json:"source"`
	Values        map[string]any `json:"values"`
	Checksum      string         `json:"checksum"`
	FieldCoverage []string       `json:"fieldCoverage"`
	MissingFields []string       `json:"missingFields"`
	ObservedAt    time.Time      `json:"observedAt"`
	CreatedAt     time.Time      `json:"createdAt"`
}

type ConfigSnapshotDiff struct {
	ID                 int64     `json:"id"`
	SnapshotID         string    `json:"snapshotId"`
	PreviousSnapshotID string    `json:"previousSnapshotId,omitempty"`
	FieldPath          string    `json:"fieldPath"`
	ChangeType         string    `json:"changeType"`
	BeforeValue        any       `json:"beforeValue"`
	AfterValue         any       `json:"afterValue"`
	DetectedAt         time.Time `json:"detectedAt"`
}

type ConfigSnapshotFilter struct {
	InstanceID string
	ResourceID string
	FormID     string
	Limit      int
}

type DesiredStateTemplate struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Platform      PlatformKind   `json:"platform"`
	InstanceID    string         `json:"instanceId,omitempty"`
	InstanceName  string         `json:"instanceName,omitempty"`
	ResourceKind  string         `json:"resourceKind"`
	FormID        string         `json:"formId"`
	DesiredValues map[string]any `json:"desiredValues"`
	Severity      string         `json:"severity"`
	Enabled       bool           `json:"enabled"`
	Revision      int64          `json:"revision"`
	CreatedBy     string         `json:"createdBy"`
	UpdatedBy     string         `json:"updatedBy"`
	CreatedAt     time.Time      `json:"createdAt"`
	UpdatedAt     time.Time      `json:"updatedAt"`
}

type ConfigDrift struct {
	ID              string       `json:"id"`
	TemplateID      string       `json:"templateId"`
	TemplateName    string       `json:"templateName"`
	SnapshotID      string       `json:"snapshotId"`
	InstanceID      string       `json:"instanceId"`
	InstanceName    string       `json:"instanceName"`
	Platform        PlatformKind `json:"platform"`
	ResourceID      string       `json:"resourceId"`
	ResourceName    string       `json:"resourceName"`
	ResourceKind    string       `json:"resourceKind"`
	FormID          string       `json:"formId"`
	FieldPath       string       `json:"fieldPath"`
	Severity        string       `json:"severity"`
	Status          string       `json:"status"`
	ExpectedValue   any          `json:"expectedValue"`
	ActualValue     any          `json:"actualValue"`
	FirstDetectedAt time.Time    `json:"firstDetectedAt"`
	LastDetectedAt  time.Time    `json:"lastDetectedAt"`
	ResolvedAt      *time.Time   `json:"resolvedAt,omitempty"`
	UpdatedAt       time.Time    `json:"updatedAt"`
}

type ConfigDriftFilter struct {
	Status     string
	Severity   string
	InstanceID string
	TemplateID string
	Limit      int
}

type MaintenanceWindow struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	InstanceID      string    `json:"instanceId,omitempty"`
	InstanceName    string    `json:"instanceName,omitempty"`
	Timezone        string    `json:"timezone"`
	Weekdays        []int     `json:"weekdays"`
	StartMinute     int       `json:"startMinute"`
	DurationMinutes int       `json:"durationMinutes"`
	Enabled         bool      `json:"enabled"`
	Revision        int64     `json:"revision"`
	CreatedBy       string    `json:"createdBy"`
	UpdatedBy       string    `json:"updatedBy"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type RunbookStep struct {
	Order  int    `json:"order"`
	Label  string `json:"label"`
	Action string `json:"action"`
}

type RunbookBinding struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	AlertRuleType   string         `json:"alertRuleType"`
	Platform        PlatformKind   `json:"platform"`
	ResourceKind    string         `json:"resourceKind"`
	ActionID        string         `json:"actionId"`
	Steps           []RunbookStep  `json:"steps"`
	NotifyOnFailure bool           `json:"notifyOnFailure"`
	Enabled         bool           `json:"enabled"`
	Revision        int64          `json:"revision"`
	CreatedBy       string         `json:"createdBy"`
	UpdatedBy       string         `json:"updatedBy"`
	CreatedAt       time.Time      `json:"createdAt"`
	UpdatedAt       time.Time      `json:"updatedAt"`
	Metadata        map[string]any `json:"metadata,omitempty"`
}

type AutomationSuggestion struct {
	ID             string         `json:"id"`
	SourceType     string         `json:"sourceType"`
	SourceID       string         `json:"sourceId"`
	IncidentID     string         `json:"incidentId,omitempty"`
	InstanceID     string         `json:"instanceId"`
	InstanceName   string         `json:"instanceName"`
	Platform       PlatformKind   `json:"platform"`
	ResourceID     string         `json:"resourceId"`
	ResourceName   string         `json:"resourceName"`
	ResourceKind   string         `json:"resourceKind"`
	ActionType     string         `json:"actionType"`
	FormID         string         `json:"formId,omitempty"`
	ActionID       string         `json:"actionId,omitempty"`
	Title          string         `json:"title"`
	Reason         string         `json:"reason"`
	ProposedValues map[string]any `json:"proposedValues"`
	Confidence     string         `json:"confidence"`
	Status         string         `json:"status"`
	ChangeID       string         `json:"changeId,omitempty"`
	CreatedAt      time.Time      `json:"createdAt"`
	UpdatedAt      time.Time      `json:"updatedAt"`
}

type AutomationSuggestionFilter struct {
	Status     string
	SourceType string
	InstanceID string
	Limit      int
}

type GovernanceChange struct {
	ID                  string                  `json:"id"`
	SuggestionID        string                  `json:"suggestionId,omitempty"`
	IncidentID          string                  `json:"incidentId,omitempty"`
	InstanceID          string                  `json:"instanceId"`
	InstanceName        string                  `json:"instanceName"`
	Platform            PlatformKind            `json:"platform"`
	ResourceID          string                  `json:"resourceId"`
	ResourceName        string                  `json:"resourceName"`
	ResourceKind        string                  `json:"resourceKind"`
	ActionType          string                  `json:"actionType"`
	FormID              string                  `json:"formId,omitempty"`
	ActionID            string                  `json:"actionId,omitempty"`
	ActionLabel         string                  `json:"actionLabel"`
	ExpectedRevision    string                  `json:"expectedRevision,omitempty"`
	Values              map[string]any          `json:"values"`
	BeforeValues        map[string]any          `json:"beforeValues"`
	AfterValues         map[string]any          `json:"afterValues"`
	RollbackValues      map[string]any          `json:"rollbackValues"`
	Status              string                  `json:"status"`
	ScheduledFor        *time.Time              `json:"scheduledFor,omitempty"`
	MaintenanceWindowID string                  `json:"maintenanceWindowId,omitempty"`
	AutoRollback        bool                    `json:"autoRollback"`
	RequestedBy         string                  `json:"requestedBy"`
	ApprovedBy          string                  `json:"approvedBy,omitempty"`
	RejectedBy          string                  `json:"rejectedBy,omitempty"`
	Revision            int64                   `json:"revision"`
	ErrorCode           string                  `json:"errorCode,omitempty"`
	ErrorMessage        string                  `json:"errorMessage,omitempty"`
	Result              map[string]any          `json:"result"`
	RequestedAt         time.Time               `json:"requestedAt"`
	DecidedAt           *time.Time              `json:"decidedAt,omitempty"`
	StartedAt           *time.Time              `json:"startedAt,omitempty"`
	FinishedAt          *time.Time              `json:"finishedAt,omitempty"`
	UpdatedAt           time.Time               `json:"updatedAt"`
	Timeline            []GovernanceChangeEvent `json:"timeline"`
	LeaseOwner          string                  `json:"-"`
	LeaseUntil          *time.Time              `json:"-"`
	ClaimMode           string                  `json:"-"`
}

type GovernanceChangeEvent struct {
	ID         int64          `json:"id"`
	ChangeID   string         `json:"changeId"`
	Type       string         `json:"type"`
	Actor      string         `json:"actor"`
	Message    string         `json:"message"`
	Details    map[string]any `json:"details"`
	OccurredAt time.Time      `json:"occurredAt"`
}

type GovernanceChangeFilter struct {
	Status     string
	InstanceID string
	Limit      int
}

type GovernanceChangeCompletion struct {
	ID           string
	Worker       string
	Status       string
	Actor        string
	Result       map[string]any
	ErrorCode    string
	ErrorMessage string
	FinishedAt   time.Time
}

type GovernanceSummary struct {
	Snapshots24H     int `json:"snapshots24h"`
	OpenDrifts       int `json:"openDrifts"`
	CriticalDrifts   int `json:"criticalDrifts"`
	Suggestions      int `json:"suggestions"`
	PendingApprovals int `json:"pendingApprovals"`
	ScheduledChanges int `json:"scheduledChanges"`
	FailedChanges    int `json:"failedChanges"`
}

type GovernanceOverview struct {
	GeneratedAt time.Time              `json:"generatedAt"`
	Summary     GovernanceSummary      `json:"summary"`
	Snapshots   []ConfigSnapshot       `json:"snapshots"`
	Drifts      []ConfigDrift          `json:"drifts"`
	Templates   []DesiredStateTemplate `json:"templates"`
	Suggestions []AutomationSuggestion `json:"suggestions"`
	Changes     []GovernanceChange     `json:"changes"`
	Windows     []MaintenanceWindow    `json:"maintenanceWindows"`
	Runbooks    []RunbookBinding       `json:"runbooks"`
}
