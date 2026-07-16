package domain

import "time"

const (
	ManagementOperationRunning   = "running"
	ManagementOperationSucceeded = "succeeded"
	ManagementOperationFailed    = "failed"

	ManagementTaskQueued          = "queued"
	ManagementTaskRunning         = "running"
	ManagementTaskCancelRequested = "cancel_requested"
	ManagementTaskSucceeded       = "succeeded"
	ManagementTaskPartial         = "partial"
	ManagementTaskFailed          = "failed"
	ManagementTaskCanceled        = "canceled"

	ManagementTaskItemQueued    = "queued"
	ManagementTaskItemRunning   = "running"
	ManagementTaskItemSucceeded = "succeeded"
	ManagementTaskItemFailed    = "failed"
	ManagementTaskItemCanceled  = "canceled"
)

type ResourceAction struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Confirmation string `json:"confirmation"`
	Tone         string `json:"tone"`
}

type ResourceFormDefinition struct {
	ID               string `json:"id"`
	Label            string `json:"label"`
	Description      string `json:"description,omitempty"`
	Tone             string `json:"tone"`
	RequiresApproval bool   `json:"requiresApproval,omitempty"`
}

type ManagementFormOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type ManagementFormField struct {
	ID       string                 `json:"id"`
	Label    string                 `json:"label"`
	Type     string                 `json:"type"`
	Required bool                   `json:"required,omitempty"`
	Multiple bool                   `json:"multiple,omitempty"`
	Min      *float64               `json:"min,omitempty"`
	Max      *float64               `json:"max,omitempty"`
	Options  []ManagementFormOption `json:"options,omitempty"`
}

type ManagementForm struct {
	ID               string                `json:"id"`
	Label            string                `json:"label"`
	Description      string                `json:"description,omitempty"`
	Revision         string                `json:"revision"`
	RequiresApproval bool                  `json:"requiresApproval,omitempty"`
	Fields           []ManagementFormField `json:"fields"`
	Values           map[string]any        `json:"values"`
	Warnings         []string              `json:"warnings"`
}

type ResourceMutationRequest struct {
	ExpectedRevision string         `json:"expectedRevision"`
	Values           map[string]any `json:"values"`
}

type ManagementMutationPreview struct {
	FormID        string         `json:"formId"`
	ActionLabel   string         `json:"actionLabel"`
	Revision      string         `json:"revision"`
	Changed       bool           `json:"changed"`
	ChangedFields []string       `json:"changedFields"`
	Before        map[string]any `json:"before"`
	After         map[string]any `json:"after"`
	Impact        map[string]any `json:"impact"`
	Warnings      []string       `json:"warnings"`
}

type ManagementActionResult struct {
	Changed     *bool    `json:"changed,omitempty"`
	LatencyMS   *int64   `json:"latencyMs,omitempty"`
	Balance     *float64 `json:"balance,omitempty"`
	BalanceUnit string   `json:"balanceUnit,omitempty"`
	// BalanceUSD is retained for compatibility and is populated only when BalanceUnit is USD.
	BalanceUSD *float64 `json:"balanceUsd,omitempty"`
}

type ManagementOperation struct {
	ID          string                 `json:"id"`
	InstanceID  string                 `json:"instanceId"`
	ResourceID  string                 `json:"resourceId"`
	Actor       string                 `json:"actor"`
	Action      string                 `json:"action"`
	ActionLabel string                 `json:"actionLabel"`
	Status      string                 `json:"status"`
	HTTPStatus  *int                   `json:"httpStatus,omitempty"`
	StartedAt   time.Time              `json:"startedAt"`
	FinishedAt  *time.Time             `json:"finishedAt,omitempty"`
	DurationMS  *int64                 `json:"durationMs,omitempty"`
	ErrorCode   string                 `json:"errorCode,omitempty"`
	Result      ManagementActionResult `json:"result"`
}

type ManagementOperationCompletion struct {
	OperationID string                 `json:"operationId"`
	Status      string                 `json:"status"`
	HTTPStatus  *int                   `json:"httpStatus,omitempty"`
	FinishedAt  time.Time              `json:"finishedAt"`
	ErrorCode   string                 `json:"errorCode,omitempty"`
	Result      ManagementActionResult `json:"result"`
}

type ManagementPreviewItem struct {
	ResourceID   string `json:"resourceId"`
	ResourceName string `json:"resourceName"`
	InstanceID   string `json:"instanceId"`
	InstanceName string `json:"instanceName"`
	Platform     string `json:"platform"`
	ResourceKind string `json:"resourceKind"`
	Eligible     bool   `json:"eligible"`
	Reason       string `json:"reason,omitempty"`
}

type ManagementImpact struct {
	ResourceCount int            `json:"resourceCount"`
	InstanceCount int            `json:"instanceCount"`
	Platforms     map[string]int `json:"platforms"`
	ResourceKinds map[string]int `json:"resourceKinds"`
}

type ManagementPreview struct {
	Action      string                  `json:"action"`
	ActionLabel string                  `json:"actionLabel,omitempty"`
	Eligible    int                     `json:"eligible"`
	Blocked     int                     `json:"blocked"`
	Impact      ManagementImpact        `json:"impact"`
	Items       []ManagementPreviewItem `json:"items"`
}

type ManagementTaskSummary struct {
	Total     int `json:"total"`
	Queued    int `json:"queued"`
	Running   int `json:"running"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Canceled  int `json:"canceled"`
}

type ManagementTask struct {
	ID               string                `json:"id"`
	Actor            string                `json:"actor"`
	Action           string                `json:"action"`
	ActionLabel      string                `json:"actionLabel"`
	Status           string                `json:"status"`
	ConcurrencyLimit int                   `json:"concurrencyLimit"`
	Summary          ManagementTaskSummary `json:"summary"`
	CreatedAt        time.Time             `json:"createdAt"`
	StartedAt        *time.Time            `json:"startedAt,omitempty"`
	FinishedAt       *time.Time            `json:"finishedAt,omitempty"`
	Items            []ManagementTaskItem  `json:"items,omitempty"`
	LeaseOwner       string                `json:"-"`
	LeaseUntil       *time.Time            `json:"-"`
}

type ManagementTaskItem struct {
	ID           string     `json:"id"`
	TaskID       string     `json:"taskId"`
	ResourceID   string     `json:"resourceId"`
	ResourceName string     `json:"resourceName"`
	InstanceID   string     `json:"instanceId"`
	InstanceName string     `json:"instanceName"`
	Platform     string     `json:"platform"`
	ResourceKind string     `json:"resourceKind"`
	Position     int        `json:"position"`
	Status       string     `json:"status"`
	Attempts     int        `json:"attempts"`
	StartedAt    *time.Time `json:"startedAt,omitempty"`
	FinishedAt   *time.Time `json:"finishedAt,omitempty"`
	ErrorCode    string     `json:"errorCode,omitempty"`
	LeaseOwner   string     `json:"-"`
	LeaseUntil   *time.Time `json:"-"`
}

type ManagementTaskItemCompletion struct {
	ItemID     string
	Worker     string
	Status     string
	FinishedAt time.Time
	ErrorCode  string
}
