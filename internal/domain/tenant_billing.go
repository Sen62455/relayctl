package domain

import "time"

const (
	ManagementApprovalRequested = "requested"
	ManagementApprovalPending   = "pending"
	ManagementApprovalApproved  = "approved"
	ManagementApprovalRejected  = "rejected"
	ManagementApprovalExecuting = "executing"
	ManagementApprovalSucceeded = "succeeded"
	ManagementApprovalFailed    = "failed"
)

const (
	TenantResourceUser         = "tenant_user"
	TenantResourceToken        = "tenant_token"
	TenantResourceSubscription = "tenant_subscription"
	TenantResourceRedemption   = "redemption_code"
	TenantResourceQuota        = "platform_quota"
	TenantResourcePlan         = "subscription_plan"
	TenantSourceDaily          = "tenant_daily"
	TenantSourceMarginWindow   = "tenant_margin_window"
)

type ManagementApproval struct {
	ID               string                    `json:"id"`
	InstanceID       string                    `json:"instanceId"`
	InstanceName     string                    `json:"instanceName"`
	Platform         PlatformKind              `json:"platform"`
	ResourceID       string                    `json:"resourceId"`
	ResourceName     string                    `json:"resourceName"`
	FormID           string                    `json:"formId"`
	FormLabel        string                    `json:"formLabel"`
	RequestedBy      string                    `json:"requestedBy"`
	DecidedBy        string                    `json:"decidedBy,omitempty"`
	Status           string                    `json:"status"`
	ExpectedRevision string                    `json:"expectedRevision"`
	Values           map[string]any            `json:"values"`
	Preview          ManagementMutationPreview `json:"preview"`
	Result           map[string]any            `json:"result"`
	ErrorCode        string                    `json:"errorCode,omitempty"`
	ErrorMessage     string                    `json:"errorMessage,omitempty"`
	Revision         int64                     `json:"revision"`
	RequestedAt      time.Time                 `json:"requestedAt"`
	DecidedAt        *time.Time                `json:"decidedAt,omitempty"`
	StartedAt        *time.Time                `json:"startedAt,omitempty"`
	FinishedAt       *time.Time                `json:"finishedAt,omitempty"`
	Timeline         []ManagementApprovalEvent `json:"timeline"`
}

type ManagementApprovalEvent struct {
	ID         int64          `json:"id"`
	ApprovalID string         `json:"approvalId"`
	Type       string         `json:"type"`
	Actor      string         `json:"actor"`
	Message    string         `json:"message,omitempty"`
	Details    map[string]any `json:"details"`
	OccurredAt time.Time      `json:"occurredAt"`
}

type ManagementApprovalFilter struct {
	Status     string
	InstanceID string
	Limit      int
}

type ManagementApprovalCompletion struct {
	ID           string
	Status       string
	Actor        string
	Result       map[string]any
	ErrorCode    string
	ErrorMessage string
	FinishedAt   time.Time
}

type TenantBudget struct {
	ResourceID       string    `json:"resourceId"`
	InstanceID       string    `json:"instanceId"`
	TenantExternalID string    `json:"tenantExternalId"`
	AmountMicrounits int64     `json:"amountMicrounits"`
	Currency         string    `json:"currency"`
	Period           string    `json:"period"`
	WarningPercent   float64   `json:"warningPercent"`
	Revision         int64     `json:"revision"`
	UpdatedBy        string    `json:"updatedBy"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type TenantBudgetInput struct {
	AmountMicrounits int64   `json:"amountMicrounits"`
	Currency         string  `json:"currency"`
	Period           string  `json:"period"`
	WarningPercent   float64 `json:"warningPercent"`
	ExpectedRevision int64   `json:"expectedRevision"`
}

type TenantEconomicSignal struct {
	InstanceID       string
	TenantExternalID string
	CredentialID     string
	Source           string
	BucketStart      time.Time
	BucketEnd        time.Time
	Requests         int64
	Errors           int64
	ChargeMicrounits int64
	CostMicrounits   int64
	ChargeAvailable  bool
	CostAvailable    bool
	AggregateWindow  bool
	Currency         string
}

type TenantOperationsFilter struct {
	InstanceID string
	Query      string
	From       time.Time
	To         time.Time
}

type TenantMoneyMetric struct {
	State      string `json:"state"`
	Microunits int64  `json:"microunits"`
	Currency   string `json:"currency"`
	Reason     string `json:"reason,omitempty"`
}

type TenantOperationsSummary struct {
	Tenants             int               `json:"tenants"`
	ActiveTenants       int               `json:"activeTenants"`
	Credentials         int               `json:"credentials"`
	ActiveSubscriptions int               `json:"activeSubscriptions"`
	PendingApprovals    int               `json:"pendingApprovals"`
	BudgetsAtRisk       int               `json:"budgetsAtRisk"`
	Requests            int64             `json:"requests"`
	Errors              int64             `json:"errors"`
	ErrorRatePercent    *float64          `json:"errorRatePercent,omitempty"`
	Revenue             TenantMoneyMetric `json:"revenue"`
	Cost                TenantMoneyMetric `json:"cost"`
	GrossMargin         TenantMoneyMetric `json:"grossMargin"`
	GrossMarginPercent  *float64          `json:"grossMarginPercent,omitempty"`
}

type TenantOperationsPoint struct {
	Timestamp   time.Time         `json:"timestamp"`
	Revenue     TenantMoneyMetric `json:"revenue"`
	Cost        TenantMoneyMetric `json:"cost"`
	GrossMargin TenantMoneyMetric `json:"grossMargin"`
}

type TenantBudgetStatus struct {
	Budget             TenantBudget `json:"budget"`
	SpentMicrounits    int64        `json:"spentMicrounits"`
	UtilizationPercent *float64     `json:"utilizationPercent,omitempty"`
	State              string       `json:"state"`
	WindowFrom         time.Time    `json:"windowFrom"`
	WindowTo           time.Time    `json:"windowTo"`
}

type TenantOperationsTenant struct {
	ResourceID              string              `json:"resourceId"`
	InstanceID              string              `json:"instanceId"`
	InstanceName            string              `json:"instanceName"`
	Platform                PlatformKind        `json:"platform"`
	ExternalID              string              `json:"externalId"`
	Name                    string              `json:"name"`
	Status                  string              `json:"status"`
	BalanceMicrounits       *int64              `json:"balanceMicrounits,omitempty"`
	Currency                string              `json:"currency"`
	CredentialCount         int                 `json:"credentialCount"`
	ActiveSubscriptionCount int                 `json:"activeSubscriptionCount"`
	Requests                int64               `json:"requests"`
	Errors                  int64               `json:"errors"`
	ErrorRatePercent        *float64            `json:"errorRatePercent,omitempty"`
	Revenue                 TenantMoneyMetric   `json:"revenue"`
	Cost                    TenantMoneyMetric   `json:"cost"`
	GrossMargin             TenantMoneyMetric   `json:"grossMargin"`
	GrossMarginPercent      *float64            `json:"grossMarginPercent,omitempty"`
	BurnRate7dMicrounits    *int64              `json:"burnRate7dMicrounits,omitempty"`
	EstimatedExhaustionAt   *time.Time          `json:"estimatedExhaustionAt,omitempty"`
	Budget                  *TenantBudgetStatus `json:"budget,omitempty"`
	AnomalyScore            float64             `json:"anomalyScore"`
	LastActivityAt          *time.Time          `json:"lastActivityAt,omitempty"`
	Coverage                []string            `json:"coverage"`
}

type TenantCatalogItem struct {
	ResourceID       string         `json:"resourceId"`
	InstanceID       string         `json:"instanceId"`
	InstanceName     string         `json:"instanceName"`
	Platform         PlatformKind   `json:"platform"`
	Kind             string         `json:"kind"`
	ExternalID       string         `json:"externalId"`
	TenantExternalID string         `json:"tenantExternalId,omitempty"`
	Name             string         `json:"name"`
	Status           string         `json:"status"`
	Attributes       map[string]any `json:"attributes"`
	LastSeenAt       time.Time      `json:"lastSeenAt"`
}

type TenantDataCoverage struct {
	InstanceID    string       `json:"instanceId"`
	InstanceName  string       `json:"instanceName"`
	Platform      PlatformKind `json:"platform"`
	Users         string       `json:"users"`
	Credentials   string       `json:"credentials"`
	Subscriptions string       `json:"subscriptions"`
	Revenue       string       `json:"revenue"`
	Cost          string       `json:"cost"`
	Reason        string       `json:"reason,omitempty"`
	LastSeenAt    *time.Time   `json:"lastSeenAt,omitempty"`
}

type TenantOperationsReport struct {
	GeneratedAt time.Time                `json:"generatedAt"`
	From        time.Time                `json:"from"`
	To          time.Time                `json:"to"`
	Summary     TenantOperationsSummary  `json:"summary"`
	Points      []TenantOperationsPoint  `json:"points"`
	Tenants     []TenantOperationsTenant `json:"tenants"`
	Catalog     []TenantCatalogItem      `json:"catalog"`
	Coverage    []TenantDataCoverage     `json:"coverage"`
}
