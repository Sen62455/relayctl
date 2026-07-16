package store

import (
	"context"
	"errors"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

var (
	ErrNotFound       = errors.New("not found")
	ErrConflict       = errors.New("conflict")
	ErrUnavailable    = errors.New("store unavailable")
	ErrOutcomeUnknown = errors.New("transaction outcome unknown")
	ErrLeaseLost      = errors.New("collector lease lost")
)

type Store interface {
	Name() string
	Ping(context.Context) error
	ListInstances(context.Context) ([]domain.Instance, error)
	GetInstance(context.Context, string) (domain.Instance, error)
	CreateInstance(context.Context, domain.Instance, *domain.EncryptedCredential) (domain.Instance, error)
	UpdateInstanceConfig(context.Context, domain.Instance) (domain.Instance, error)
	DeleteInstance(context.Context, string) error
	SetCredential(context.Context, string, domain.EncryptedCredential, time.Time) (domain.Instance, error)
	GetCredential(context.Context, string) (domain.EncryptedCredential, error)
	SaveProbeResult(context.Context, domain.ProbeRecord) (bool, error)
	ListInstanceCapabilities(context.Context, string) ([]domain.InstanceCapability, error)
	ListResources(context.Context, domain.ResourceFilter) (domain.ResourcePage, error)
	GetResourceDetail(context.Context, string) (domain.ResourceDetail, error)
	StartManagementOperation(context.Context, domain.ManagementOperation) error
	CompleteManagementOperation(context.Context, domain.ManagementOperationCompletion) error
	ListManagementOperations(context.Context, string, int) ([]domain.ManagementOperation, error)
	CreateManagementApproval(context.Context, domain.ManagementApproval) (domain.ManagementApproval, error)
	ListManagementApprovals(context.Context, domain.ManagementApprovalFilter) ([]domain.ManagementApproval, error)
	GetManagementApproval(context.Context, string) (domain.ManagementApproval, error)
	DecideManagementApproval(context.Context, string, string, string, time.Time) (domain.ManagementApproval, error)
	BeginManagementApprovalExecution(context.Context, string, string, time.Time) (domain.ManagementApproval, error)
	CompleteManagementApproval(context.Context, domain.ManagementApprovalCompletion) (domain.ManagementApproval, error)
	CreateManagementTask(context.Context, domain.ManagementTask, []domain.ManagementTaskItem) (domain.ManagementTask, error)
	ListManagementTasks(context.Context, int) ([]domain.ManagementTask, error)
	GetManagementTask(context.Context, string) (domain.ManagementTask, error)
	ClaimManagementTask(context.Context, string, time.Duration) (domain.ManagementTask, error)
	ClaimManagementTaskItems(context.Context, string, string, int, time.Duration) ([]domain.ManagementTaskItem, error)
	CompleteManagementTaskItem(context.Context, domain.ManagementTaskItemCompletion) error
	RetryManagementTask(context.Context, string, time.Time) (domain.ManagementTask, error)
	CancelManagementTask(context.Context, string, time.Time) (domain.ManagementTask, error)
	ListUsageBuckets(context.Context, domain.UsageFilter) ([]domain.UsageBucket, error)
	AggregateUsage(context.Context, domain.UsageFilter) (domain.UsageReport, error)
	AggregateUsageBreakdown(context.Context, domain.UsageBreakdownFilter) (domain.UsageBreakdownReport, error)
	ListRequestObservations(context.Context, domain.RequestObservationFilter) ([]domain.RequestObservation, error)
	ListRequestRollups(context.Context, domain.RequestObservationFilter) ([]domain.RequestRollupHourly, error)
	ListTenantEconomicSignals(context.Context, domain.TenantOperationsFilter) ([]domain.TenantEconomicSignal, error)
	ListTenantBudgets(context.Context, string) ([]domain.TenantBudget, error)
	UpsertTenantBudget(context.Context, domain.TenantBudget) (domain.TenantBudget, error)
	GetSLOPolicy(context.Context) (domain.SLOPolicy, error)
	UpdateSLOPolicy(context.Context, domain.SLOPolicy) (domain.SLOPolicy, error)
	ListCollectionStreams(context.Context, domain.CollectionStreamFilter) ([]domain.CollectionStreamStatus, error)
	ScheduleCollections(context.Context, string, []string, time.Time) error
	ClaimCollectionJobs(context.Context, string, int, time.Duration) ([]domain.CollectionJob, error)
	ReleaseCollectionJobs(context.Context, []domain.CollectionJob) error
	CompleteHealthCheck(context.Context, domain.HealthCheckCompletion) error
	CompleteDataCollection(context.Context, domain.DataCollectionCompletion) error
	ListAlertRules(context.Context) ([]domain.AlertRule, error)
	GetAlertRule(context.Context, string) (domain.AlertRule, error)
	CreateAlertRule(context.Context, domain.AlertRule) (domain.AlertRule, error)
	UpdateAlertRule(context.Context, domain.AlertRule) (domain.AlertRule, error)
	ArchiveAlertRule(context.Context, string, time.Time) error
	ListResourceRiskGroups(context.Context, string, string, int) ([]domain.ResourceRiskGroup, error)
	ReconcileAlertSignals(context.Context, []string, []domain.AlertSignal, time.Time) ([]domain.AlertIncident, error)
	ListAlertIncidents(context.Context, domain.AlertIncidentFilter) (domain.AlertIncidentPage, error)
	GetAlertIncident(context.Context, string) (domain.AlertIncident, error)
	ListAlertTimeline(context.Context, string) ([]domain.AlertTimelineEvent, error)
	AcknowledgeAlertIncident(context.Context, string, string, time.Time) (domain.AlertIncident, error)
	SilenceAlertIncident(context.Context, string, string, time.Time, time.Time) (domain.AlertIncident, error)
	ResolveAlertIncident(context.Context, string, string, time.Time) (domain.AlertIncident, error)
	ListNotificationChannels(context.Context) ([]domain.NotificationChannel, error)
	GetNotificationChannelConfig(context.Context, string) (domain.NotificationChannel, domain.EncryptedCredential, error)
	CreateNotificationChannel(context.Context, domain.NotificationChannel, domain.EncryptedCredential) (domain.NotificationChannel, error)
	UpdateNotificationChannel(context.Context, domain.NotificationChannel, *domain.EncryptedCredential) (domain.NotificationChannel, error)
	ArchiveNotificationChannel(context.Context, string, time.Time) error
	QueueTestNotification(context.Context, string, time.Time) (domain.NotificationDelivery, error)
	ListNotificationDeliveries(context.Context, domain.NotificationDeliveryFilter) ([]domain.NotificationDelivery, error)
	ClaimNotificationDeliveries(context.Context, string, int, time.Duration) ([]domain.NotificationDelivery, error)
	CompleteNotificationDelivery(context.Context, domain.NotificationDeliveryCompletion) error
	ListTopologyRelations(context.Context) ([]domain.TopologyRelation, error)
	GetTopologyRelation(context.Context, string) (domain.TopologyRelation, error)
	CreateTopologyRelation(context.Context, domain.TopologyRelation) (domain.TopologyRelation, error)
	UpdateTopologyRelation(context.Context, domain.TopologyRelation) (domain.TopologyRelation, error)
	DeleteTopologyRelation(context.Context, string) error
	GetTopologySnapshot(context.Context, domain.TopologyFilter) (domain.TopologySnapshot, error)
	CaptureConfigSnapshots(context.Context, string, string, time.Time) ([]domain.ConfigSnapshot, error)
	ListConfigSnapshots(context.Context, domain.ConfigSnapshotFilter) ([]domain.ConfigSnapshot, error)
	ListConfigSnapshotDiffs(context.Context, string) ([]domain.ConfigSnapshotDiff, error)
	ListDesiredStateTemplates(context.Context) ([]domain.DesiredStateTemplate, error)
	GetDesiredStateTemplate(context.Context, string) (domain.DesiredStateTemplate, error)
	CreateDesiredStateTemplate(context.Context, domain.DesiredStateTemplate) (domain.DesiredStateTemplate, error)
	UpdateDesiredStateTemplate(context.Context, domain.DesiredStateTemplate) (domain.DesiredStateTemplate, error)
	DeleteDesiredStateTemplate(context.Context, string) error
	ReconcileConfigDrifts(context.Context, string, time.Time) ([]domain.ConfigDrift, error)
	ListConfigDrifts(context.Context, domain.ConfigDriftFilter) ([]domain.ConfigDrift, error)
	GetGovernanceSummary(context.Context, time.Time) (domain.GovernanceSummary, error)
	ListMaintenanceWindows(context.Context) ([]domain.MaintenanceWindow, error)
	GetMaintenanceWindow(context.Context, string) (domain.MaintenanceWindow, error)
	CreateMaintenanceWindow(context.Context, domain.MaintenanceWindow) (domain.MaintenanceWindow, error)
	UpdateMaintenanceWindow(context.Context, domain.MaintenanceWindow) (domain.MaintenanceWindow, error)
	DeleteMaintenanceWindow(context.Context, string) error
	ListRunbookBindings(context.Context) ([]domain.RunbookBinding, error)
	CreateRunbookBinding(context.Context, domain.RunbookBinding) (domain.RunbookBinding, error)
	UpdateRunbookBinding(context.Context, domain.RunbookBinding) (domain.RunbookBinding, error)
	DeleteRunbookBinding(context.Context, string) error
	UpsertAutomationSuggestion(context.Context, domain.AutomationSuggestion) (domain.AutomationSuggestion, error)
	ListAutomationSuggestions(context.Context, domain.AutomationSuggestionFilter) ([]domain.AutomationSuggestion, error)
	GetAutomationSuggestion(context.Context, string) (domain.AutomationSuggestion, error)
	UpdateAutomationSuggestionStatus(context.Context, string, string, string, time.Time) (domain.AutomationSuggestion, error)
	ExpireAutomationSuggestions(context.Context, string, string, time.Time) error
	CreateGovernanceChange(context.Context, domain.GovernanceChange) (domain.GovernanceChange, error)
	ListGovernanceChanges(context.Context, domain.GovernanceChangeFilter) ([]domain.GovernanceChange, error)
	GetGovernanceChange(context.Context, string) (domain.GovernanceChange, error)
	DecideGovernanceChange(context.Context, string, string, string, *time.Time, time.Time) (domain.GovernanceChange, error)
	ClaimGovernanceChange(context.Context, string, time.Duration, time.Time) (domain.GovernanceChange, error)
	DeferGovernanceChange(context.Context, string, string, time.Time, string, time.Time) (domain.GovernanceChange, error)
	CompleteGovernanceChange(context.Context, domain.GovernanceChangeCompletion) (domain.GovernanceChange, error)
	QueueRunbookFailureNotification(context.Context, string, time.Time) error
	CountUsers(context.Context) (int, error)
	ListRoles(context.Context) ([]domain.Role, error)
	ListUsers(context.Context) ([]domain.User, error)
	GetUser(context.Context, string) (domain.User, error)
	GetUserByUsername(context.Context, string) (domain.User, error)
	CreateInitialOwner(context.Context, domain.User) (domain.User, error)
	CreateInitialOwnerWithAudit(context.Context, domain.User, domain.SecurityAuditEvent) (domain.User, error)
	CreateUser(context.Context, domain.User) (domain.User, error)
	CreateUserWithAudit(context.Context, domain.User, domain.SecurityAuditEvent) (domain.User, error)
	UpdateUser(context.Context, domain.User) (domain.User, error)
	UpdateUserWithAudit(context.Context, domain.User, bool, domain.SecurityAuditEvent) (domain.User, error)
	UpdateUserPassword(context.Context, string, string, bool, int64, time.Time) (domain.User, error)
	UpdateUserPasswordWithAudit(context.Context, string, string, bool, int64, string, time.Time, domain.SecurityAuditEvent) (domain.User, error)
	RecordUserLogin(context.Context, string, time.Time) error
	CreateAuthSession(context.Context, domain.AuthSession) error
	CreateAuthSessionWithAudit(context.Context, domain.AuthSession, int64, domain.SecurityAuditEvent) error
	GetAuthSessionByTokenHash(context.Context, []byte, time.Time) (domain.AuthSession, domain.User, error)
	TouchAuthSession(context.Context, string, time.Time, time.Time) error
	RevokeAuthSession(context.Context, string, time.Time) error
	RevokeAuthSessionWithAudit(context.Context, string, time.Time, domain.SecurityAuditEvent) error
	RevokeUserSessions(context.Context, string, string, time.Time) error
	DeleteExpiredAuthSessions(context.Context, time.Time) (int64, error)
	ListAPIClients(context.Context) ([]domain.APIClient, error)
	GetAPIClientByTokenHash(context.Context, []byte, time.Time) (domain.APIClient, error)
	CreateAPIClient(context.Context, domain.APIClient) (domain.APIClient, error)
	CreateAPIClientWithAudit(context.Context, domain.APIClient, domain.SecurityAuditEvent) (domain.APIClient, error)
	UpdateAPIClient(context.Context, domain.APIClient) (domain.APIClient, error)
	UpdateAPIClientWithAudit(context.Context, domain.APIClient, domain.SecurityAuditEvent) (domain.APIClient, error)
	RotateAPIClientWithAudit(context.Context, domain.APIClient, domain.SecurityAuditEvent) (domain.APIClient, error)
	TouchAPIClient(context.Context, string, time.Time) error
	RecordSecurityAudit(context.Context, domain.SecurityAuditEvent) error
	ListSecurityAudits(context.Context, int) ([]domain.SecurityAuditEvent, error)
	PublishIntegrationEvents(context.Context, string, []domain.IntegrationEvent, time.Time) (domain.IntegrationPublishResult, error)
	PublishIntegrationEventsWithAudit(context.Context, string, []domain.IntegrationEvent, time.Time, domain.SecurityAuditEvent) (domain.IntegrationPublishResult, error)
	GetDataRetentionPolicy(context.Context) (domain.DataRetentionPolicy, error)
	UpdateDataRetentionPolicy(context.Context, domain.DataRetentionPolicy) (domain.DataRetentionPolicy, error)
	UpdateDataRetentionPolicyWithAudit(context.Context, domain.DataRetentionPolicy, domain.SecurityAuditEvent) (domain.DataRetentionPolicy, error)
	RunDataRetention(context.Context, time.Time) (domain.RetentionResult, error)
	RunDataRetentionWithAudit(context.Context, time.Time, domain.SecurityAuditEvent) (domain.RetentionResult, error)
	CreateMaintenanceRun(context.Context, domain.MaintenanceRun) error
	CompleteMaintenanceRun(context.Context, domain.MaintenanceRun) error
	ListMaintenanceRuns(context.Context, int) ([]domain.MaintenanceRun, error)
}
