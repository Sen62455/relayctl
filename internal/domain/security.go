package domain

import "time"

const (
	RoleOwner    = "owner"
	RoleAdmin    = "admin"
	RoleOperator = "operator"
	RoleApprover = "approver"
	RoleViewer   = "viewer"
	RoleAuditor  = "auditor"
)

const (
	PermissionDashboardRead     = "dashboard.read"
	PermissionInstancesRead     = "instances.read"
	PermissionInstancesManage   = "instances.manage"
	PermissionResourcesRead     = "resources.read"
	PermissionResourcesManage   = "resources.manage"
	PermissionUsageRead         = "usage.read"
	PermissionReliabilityRead   = "reliability.read"
	PermissionReliabilityManage = "reliability.manage"
	PermissionTopologyRead      = "topology.read"
	PermissionTopologyManage    = "topology.manage"
	PermissionEventsRead        = "events.read"
	PermissionEventsManage      = "events.manage"
	PermissionTenantsRead       = "tenants.read"
	PermissionTenantsManage     = "tenants.manage"
	PermissionGovernanceRead    = "governance.read"
	PermissionGovernanceManage  = "governance.manage"
	PermissionApprovalsApprove  = "approvals.approve"
	PermissionDiagnosticsRead   = "diagnostics.read"
	PermissionSettingsRead      = "settings.read"
	PermissionSettingsManage    = "settings.manage"
	PermissionUsersRead         = "users.read"
	PermissionUsersManage       = "users.manage"
	PermissionAPIClientsManage  = "api_clients.manage"
	PermissionAuditsRead        = "audits.read"
	PermissionBackupsRead       = "backups.read"
	PermissionBackupsManage     = "backups.manage"
	PermissionIntegrationsPush  = "integrations.publish"
	PermissionSystemUpgrade     = "system.upgrade"
)

type Role struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	BuiltIn     bool     `json:"builtIn"`
	Permissions []string `json:"permissions"`
}

type User struct {
	ID                 string     `json:"id"`
	Username           string     `json:"username"`
	DisplayName        string     `json:"displayName"`
	PasswordHash       string     `json:"-"`
	RoleID             string     `json:"roleId"`
	RoleName           string     `json:"roleName,omitempty"`
	Permissions        []string   `json:"permissions,omitempty"`
	Enabled            bool       `json:"enabled"`
	MustChangePassword bool       `json:"mustChangePassword"`
	Revision           int64      `json:"revision"`
	LastLoginAt        *time.Time `json:"lastLoginAt,omitempty"`
	CreatedBy          string     `json:"createdBy,omitempty"`
	CreatedAt          time.Time  `json:"createdAt"`
	UpdatedAt          time.Time  `json:"updatedAt"`
}

type AuthSession struct {
	ID            string     `json:"id"`
	UserID        string     `json:"userId"`
	TokenHash     []byte     `json:"-"`
	CreatedAt     time.Time  `json:"createdAt"`
	LastSeenAt    time.Time  `json:"lastSeenAt"`
	IdleExpiresAt time.Time  `json:"idleExpiresAt"`
	ExpiresAt     time.Time  `json:"expiresAt"`
	RevokedAt     *time.Time `json:"revokedAt,omitempty"`
}

type APIClient struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"tokenPrefix"`
	TokenHash   []byte     `json:"-"`
	Permissions []string   `json:"permissions"`
	Enabled     bool       `json:"enabled"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	LastUsedAt  *time.Time `json:"lastUsedAt,omitempty"`
	Revision    int64      `json:"revision"`
	CreatedBy   string     `json:"createdBy,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

type Principal struct {
	Type               string   `json:"type"`
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	DisplayName        string   `json:"displayName"`
	RoleID             string   `json:"roleId,omitempty"`
	Permissions        []string `json:"permissions"`
	MustChangePassword bool     `json:"mustChangePassword,omitempty"`
	SessionID          string   `json:"-"`
}

func (p Principal) HasPermission(permission string) bool {
	for _, candidate := range p.Permissions {
		if candidate == permission {
			return true
		}
	}
	return false
}

type SecurityAuditEvent struct {
	ID         int64          `json:"id"`
	ActorType  string         `json:"actorType"`
	ActorID    string         `json:"actorId,omitempty"`
	ActorName  string         `json:"actorName"`
	Action     string         `json:"action"`
	TargetType string         `json:"targetType,omitempty"`
	TargetID   string         `json:"targetId,omitempty"`
	Outcome    string         `json:"outcome"`
	Details    map[string]any `json:"details"`
	OccurredAt time.Time      `json:"occurredAt"`
}

type IntegrationEvent struct {
	ID             string         `json:"id,omitempty"`
	APIClientID    string         `json:"-"`
	IdempotencyKey string         `json:"idempotencyKey"`
	Type           string         `json:"type"`
	OccurredAt     time.Time      `json:"occurredAt"`
	Severity       string         `json:"severity"`
	Title          string         `json:"title"`
	Summary        string         `json:"summary,omitempty"`
	Attributes     map[string]any `json:"attributes"`
	ReceivedAt     time.Time      `json:"receivedAt,omitempty"`
}

type IntegrationEventResult struct {
	IdempotencyKey string `json:"idempotencyKey"`
	Status         string `json:"status"`
}

type IntegrationPublishResult struct {
	Accepted   int                      `json:"accepted"`
	Duplicates int                      `json:"duplicates"`
	Results    []IntegrationEventResult `json:"results"`
}

type DataRetentionPolicy struct {
	Enabled              bool      `json:"enabled"`
	RawRequestDays       int       `json:"rawRequestDays"`
	RollupDays           int       `json:"rollupDays"`
	CollectionRunDays    int       `json:"collectionRunDays"`
	ConfigSnapshotDays   int       `json:"configSnapshotDays"`
	SecurityAuditDays    int       `json:"securityAuditDays"`
	IntegrationEventDays int       `json:"integrationEventDays"`
	Revision             int64     `json:"revision"`
	UpdatedBy            string    `json:"updatedBy"`
	UpdatedAt            time.Time `json:"updatedAt"`
}

type RetentionResult struct {
	Skipped                   bool  `json:"skipped"`
	RollupsWritten            int64 `json:"rollupsWritten"`
	RequestObservationsPurged int64 `json:"requestObservationsPurged"`
	RollupsPurged             int64 `json:"rollupsPurged"`
	CollectionRunsPurged      int64 `json:"collectionRunsPurged"`
	ConfigSnapshotsPurged     int64 `json:"configSnapshotsPurged"`
	SecurityAuditsPurged      int64 `json:"securityAuditsPurged"`
	IntegrationEventsPurged   int64 `json:"integrationEventsPurged"`
}

type MaintenanceRun struct {
	ID             string         `json:"id"`
	Type           string         `json:"type"`
	Status         string         `json:"status"`
	ArtifactName   string         `json:"artifactName,omitempty"`
	ArtifactBytes  *int64         `json:"artifactBytes,omitempty"`
	ChecksumSHA256 string         `json:"checksumSha256,omitempty"`
	Result         map[string]any `json:"result"`
	ErrorCode      string         `json:"errorCode,omitempty"`
	StartedAt      time.Time      `json:"startedAt"`
	FinishedAt     *time.Time     `json:"finishedAt,omitempty"`
}

type OperationsOverview struct {
	GeneratedAt     time.Time            `json:"generatedAt"`
	Users           []User               `json:"users"`
	Roles           []Role               `json:"roles"`
	APIClients      []APIClient          `json:"apiClients"`
	AuditEvents     []SecurityAuditEvent `json:"auditEvents"`
	RetentionPolicy DataRetentionPolicy  `json:"retentionPolicy"`
	MaintenanceRuns []MaintenanceRun     `json:"maintenanceRuns"`
}

type UpgradeStatus struct {
	Status          string     `json:"status"`
	CurrentVersion  string     `json:"currentVersion"`
	LatestVersion   string     `json:"latestVersion,omitempty"`
	UpdateAvailable bool       `json:"updateAvailable"`
	ReleaseName     string     `json:"releaseName,omitempty"`
	ReleaseURL      string     `json:"releaseUrl,omitempty"`
	PublishedAt     *time.Time `json:"publishedAt,omitempty"`
	CheckedAt       *time.Time `json:"checkedAt,omitempty"`
	ErrorCode       string     `json:"errorCode,omitempty"`
	Source          string     `json:"source"`
}
