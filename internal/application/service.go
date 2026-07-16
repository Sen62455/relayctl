package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
	"github.com/Sen62455/relayctl/internal/secretbox"
	"github.com/Sen62455/relayctl/internal/store"
)

type Service struct {
	store          store.Store
	secretBox      *secretbox.Box
	connectors     *connectors.Registry
	demoMode       bool
	now            func() time.Time
	sessionTTL     time.Duration
	sessionIdleTTL time.Duration
	upgrade        *upgradeChecker
}

const schedulerProbeTimeout = 75 * time.Second
const manualProbeTimeout = 22 * time.Second
const manualProbeSaveTimeout = 5 * time.Second
const manualActionTimeout = 25 * time.Second
const managementCompletionTimeout = 5 * time.Second
const managementCompletionAttempts = 3
const managementCompletionRetryDelay = 25 * time.Millisecond
const usageHistoryDays = 30
const requestHistoryInitialLookback = 24 * time.Hour

type ResourceActionExecution struct {
	Operation        domain.ManagementOperation `json:"operation"`
	RefreshScheduled bool                       `json:"refreshScheduled"`
	ScheduledAt      *time.Time                 `json:"scheduledAt,omitempty"`
}

type ManagementActionError struct {
	Code       string
	Message    string
	HTTPStatus int
	cause      error
}

func (e *ManagementActionError) Error() string { return e.Message }

func (e *ManagementActionError) Unwrap() error { return e.cause }

type CreateInstanceInput struct {
	Kind                      domain.PlatformKind   `json:"kind"`
	Name                      string                `json:"name"`
	BaseURL                   string                `json:"baseUrl"`
	Enabled                   *bool                 `json:"enabled,omitempty"`
	VerifyTLS                 *bool                 `json:"verifyTls,omitempty"`
	TimeoutMS                 int                   `json:"timeoutMs,omitempty"`
	CollectionIntervalSeconds int                   `json:"collectionIntervalSeconds,omitempty"`
	Credential                connectors.Credential `json:"credential,omitempty"`
}

type UpdateInstanceInput struct {
	Name                      *string `json:"name,omitempty"`
	BaseURL                   *string `json:"baseUrl,omitempty"`
	Enabled                   *bool   `json:"enabled,omitempty"`
	VerifyTLS                 *bool   `json:"verifyTls,omitempty"`
	TimeoutMS                 *int    `json:"timeoutMs,omitempty"`
	CollectionIntervalSeconds *int    `json:"collectionIntervalSeconds,omitempty"`
}

func NewService(dataStore store.Store, box *secretbox.Box, registry *connectors.Registry, demoMode bool) *Service {
	return &Service{
		store:          dataStore,
		secretBox:      box,
		connectors:     registry,
		demoMode:       demoMode,
		now:            func() time.Time { return time.Now().UTC() },
		sessionTTL:     7 * 24 * time.Hour,
		sessionIdleTTL: 12 * time.Hour,
		upgrade:        newUpgradeChecker(),
	}
}

func (s *Service) DemoMode() bool { return s.demoMode }

func (s *Service) StoreName() string { return s.store.Name() }

func (s *Service) Ready(ctx context.Context) error { return s.store.Ping(ctx) }

func (s *Service) Providers() []domain.ProviderDefinition {
	return []domain.ProviderDefinition{
		{
			Kind:             domain.PlatformNewAPI,
			Label:            "NewAPI",
			Description:      "边缘网关、渠道监控与单渠道管理",
			CredentialFields: []string{"access_token", "user_id"},
			Capabilities:     []string{"health", "channels", "log_stats", "logs", "data_flow", "channel_management", "channel_configuration", "channel_test", "channel_balance", "recoverable_tasks"},
		},
		{
			Kind:             domain.PlatformCPAMP,
			Label:            "CPA Manager Plus",
			Description:      "CLIProxyAPI 的持久化管理与统计层",
			CredentialFields: []string{"admin_key"},
			Capabilities:     []string{"health", "version", "collector_status", "dashboard_summary", "analytics", "usage"},
		},
		{
			Kind:             domain.PlatformCLIProxyAPI,
			Label:            "CLIProxyAPI",
			Description:      "核心代理凭证、用量与配额状态管理",
			CredentialFields: []string{"management_key"},
			Capabilities:     []string{"health", "version", "auth_files", "api_key_usage", "client_keys", "safe_config", "logs", "auth_file_management", "client_key_lifecycle", "quota_reset", "recoverable_tasks"},
		},
		{
			Kind:             domain.PlatformSub2API,
			Label:            "Sub2API",
			Description:      "账号池、使用量、调度与运行态管理",
			CredentialFields: []string{"api_key"},
			Capabilities:     []string{"health", "dashboard_snapshot", "accounts", "groups", "usage", "account_management", "account_group_management", "group_management", "scheduling_management", "account_recovery", "credential_refresh", "recoverable_tasks"},
		},
	}
}

func (s *Service) ListInstances(ctx context.Context) ([]domain.Instance, error) {
	return s.store.ListInstances(ctx)
}

func (s *Service) GetInstance(ctx context.Context, id string) (domain.Instance, error) {
	return s.store.GetInstance(ctx, id)
}

func (s *Service) ListResources(ctx context.Context, filter domain.ResourceFilter) (domain.ResourcePage, error) {
	return s.store.ListResources(ctx, filter)
}

func (s *Service) GetResourceDetail(ctx context.Context, id string) (domain.ResourceDetail, error) {
	detail, err := s.store.GetResourceDetail(ctx, id)
	if err != nil {
		return domain.ResourceDetail{}, err
	}
	detail.Actions = []domain.ResourceAction{}
	detail.Forms = []domain.ResourceFormDefinition{}
	detail.Operations, err = s.store.ListManagementOperations(ctx, detail.Resource.ID, 10)
	if err != nil {
		return domain.ResourceDetail{}, err
	}
	if !detail.Instance.Enabled || !detail.Instance.CredentialConfigured || detail.Resource.DeletedAt != nil || s.connectors == nil {
		return detail, nil
	}
	connector, ok := s.connectors.Get(detail.Instance.Kind)
	if !ok {
		return detail, nil
	}
	executor, ok := connector.(connectors.ResourceActionExecutor)
	actionContext := connectors.ResourceActionContext{
		InstanceVersion: detail.Instance.Version,
		Capabilities:    append([]string(nil), detail.Instance.Capabilities...),
	}
	if ok {
		detail.Actions = executor.ResourceActions(actionContext, detail.Resource)
	}
	if manager, supported := connector.(connectors.ResourceMutationManager); supported {
		detail.Forms = manager.ResourceForms(actionContext, detail.Resource)
	}
	return detail, nil
}

func (s *Service) ExecuteResourceAction(ctx context.Context, resourceID, actionID string) (ResourceActionExecution, error) {
	actionID = strings.TrimSpace(actionID)
	if actionID == "" || len(actionID) > 64 {
		return ResourceActionExecution{}, errors.New("management action is invalid")
	}
	detail, err := s.store.GetResourceDetail(ctx, resourceID)
	if err != nil {
		return ResourceActionExecution{}, err
	}
	if detail.Resource.DeletedAt != nil {
		return ResourceActionExecution{}, errors.New("retired resources cannot be managed")
	}
	if !detail.Instance.Enabled {
		return ResourceActionExecution{}, errors.New("instance must be enabled before managing resources")
	}
	if !detail.Instance.CredentialConfigured {
		return ResourceActionExecution{}, errors.New("instance management credential is not configured")
	}
	if s.connectors == nil {
		return ResourceActionExecution{}, errors.New("connector registry is not configured")
	}
	connector, ok := s.connectors.Get(detail.Instance.Kind)
	if !ok {
		return ResourceActionExecution{}, errors.New("connector is not registered")
	}
	executor, ok := connector.(connectors.ResourceActionExecutor)
	if !ok {
		return ResourceActionExecution{}, errors.New("resource management is not supported for this platform")
	}
	actionContext := connectors.ResourceActionContext{
		InstanceVersion: detail.Instance.Version,
		Capabilities:    append([]string(nil), detail.Instance.Capabilities...),
	}
	availableActions := executor.ResourceActions(actionContext, detail.Resource)
	var action *domain.ResourceAction
	for index := range availableActions {
		candidate := availableActions[index]
		if candidate.ID == actionID {
			action = &candidate
			break
		}
	}
	if action == nil {
		return ResourceActionExecution{}, errors.New("management action is not available for this resource")
	}
	credential, err := s.loadCredential(ctx, detail.Instance)
	if err != nil {
		return ResourceActionExecution{}, err
	}

	startedAt := s.now()
	operation := domain.ManagementOperation{
		ID:          newID(),
		InstanceID:  detail.Instance.ID,
		ResourceID:  detail.Resource.ID,
		Actor:       identity.Actor(ctx),
		Action:      action.ID,
		ActionLabel: action.Label,
		Status:      "running",
		StartedAt:   startedAt,
		Result:      domain.ManagementActionResult{},
	}
	if err := s.store.StartManagementOperation(ctx, operation); err != nil {
		return ResourceActionExecution{}, err
	}

	actionCtx, cancelAction := context.WithTimeout(ctx, manualActionTimeout)
	response, actionErr := executor.ExecuteResourceAction(actionCtx, connectors.Target{
		BaseURL:   detail.Instance.BaseURL,
		VerifyTLS: detail.Instance.VerifyTLS,
		Timeout:   minDuration(time.Duration(detail.Instance.TimeoutMS)*time.Millisecond, manualActionTimeout),
	}, credential, actionContext, detail.Resource, action.ID)
	cancelAction()
	finishedAt := s.now()
	operation.FinishedAt = &finishedAt
	durationMS := max(finishedAt.Sub(startedAt).Milliseconds(), 0)
	operation.DurationMS = &durationMS
	if response.HTTPStatus > 0 {
		httpStatus := response.HTTPStatus
		operation.HTTPStatus = &httpStatus
	}
	operation.Result = response.Result
	completion := domain.ManagementOperationCompletion{
		OperationID: operation.ID,
		FinishedAt:  finishedAt,
		Result:      response.Result,
	}
	if response.HTTPStatus > 0 {
		httpStatus := response.HTTPStatus
		completion.HTTPStatus = &httpStatus
	}
	if actionErr != nil {
		failure := classifyManagementActionError(actionErr)
		operation.Status = "failed"
		operation.ErrorCode = failure.Code
		completion.Status = "failed"
		completion.ErrorCode = failure.Code
		if remoteStatus := managementRemoteStatus(actionErr); remoteStatus > 0 {
			operation.HTTPStatus = &remoteStatus
			completion.HTTPStatus = &remoteStatus
		}
		if err := s.completeManagementOperation(completion); err != nil {
			return ResourceActionExecution{}, err
		}
		return ResourceActionExecution{Operation: operation}, failure
	}

	operation.Status = "succeeded"
	completion.Status = "succeeded"
	if err := s.completeManagementOperation(completion); err != nil {
		return ResourceActionExecution{}, err
	}
	execution := ResourceActionExecution{Operation: operation}
	scheduledAt := s.now()
	refreshCtx, cancelRefresh := context.WithTimeout(context.Background(), 3*time.Second)
	refreshErr := s.store.ScheduleCollections(refreshCtx, detail.Instance.ID, []string{domain.CollectionStreamResources}, scheduledAt)
	cancelRefresh()
	if refreshErr == nil {
		execution.RefreshScheduled = true
		execution.ScheduledAt = &scheduledAt
	}
	return execution, nil
}

func (s *Service) ListCollectionStreams(ctx context.Context, filter domain.CollectionStreamFilter) ([]domain.CollectionStreamStatus, error) {
	return s.store.ListCollectionStreams(ctx, filter)
}

func (s *Service) UsageReport(ctx context.Context, filter domain.UsageFilter) (domain.UsageReport, error) {
	if filter.From.IsZero() || filter.To.IsZero() || !filter.From.Before(filter.To) {
		return domain.UsageReport{}, errors.New("usage range is invalid")
	}
	duration := filter.To.Sub(filter.From)
	filter.PreviousTo = filter.From
	filter.PreviousFrom = filter.From.Add(-duration)
	report, err := s.store.AggregateUsage(ctx, filter)
	if err != nil {
		return domain.UsageReport{}, err
	}
	report.GeneratedAt = s.now()
	report.From = filter.From
	report.To = filter.To
	report.PreviousFrom = filter.PreviousFrom
	report.PreviousTo = filter.PreviousTo
	finalizeUsageAvailability(&report)
	return report, nil
}

func (s *Service) UsageBreakdowns(ctx context.Context, filter domain.UsageBreakdownFilter) (domain.UsageBreakdownReport, error) {
	if filter.From.IsZero() || filter.To.IsZero() || !filter.From.Before(filter.To) {
		return domain.UsageBreakdownReport{}, errors.New("usage breakdown range is invalid")
	}
	if !validUsageBreakdownDimension(filter.Dimension) {
		return domain.UsageBreakdownReport{}, errors.New("usage breakdown dimension is invalid")
	}
	if filter.Metric == "" {
		if isCPAUsageBreakdownDimension(filter.Dimension) {
			filter.Metric = "attempts"
		} else {
			filter.Metric = "requests"
		}
	}
	if !validUsageBreakdownMetric(filter.Dimension, filter.Metric) {
		return domain.UsageBreakdownReport{}, errors.New("usage breakdown metric is invalid")
	}
	if filter.Limit <= 0 {
		filter.Limit = 10
	}
	if filter.Limit > 50 {
		return domain.UsageBreakdownReport{}, errors.New("usage breakdown limit is invalid")
	}
	duration := filter.To.Sub(filter.From)
	filter.PreviousTo = filter.From
	filter.PreviousFrom = filter.From.Add(-duration)
	report, err := s.store.AggregateUsageBreakdown(ctx, filter)
	if err != nil {
		return domain.UsageBreakdownReport{}, err
	}
	report.GeneratedAt = s.now()
	report.From = filter.From
	report.To = filter.To
	report.PreviousFrom = filter.PreviousFrom
	report.PreviousTo = filter.PreviousTo
	report.Dimension = filter.Dimension
	report.Metric = filter.Metric
	if report.AvailableMetrics == nil {
		report.AvailableMetrics = []string{}
	}
	if report.Items == nil {
		report.Items = []domain.UsageBreakdownItem{}
	}
	return report, nil
}

func validUsageBreakdownDimension(value string) bool {
	switch value {
	case "channel", "model", "group", "provider", "upstream_host", "api_key":
		return true
	default:
		return false
	}
}

func validUsageBreakdownMetric(dimension, metric string) bool {
	if isCPAUsageBreakdownDimension(dimension) {
		return metric == "attempts" || metric == "successes" || metric == "errors"
	}
	return metric == "requests" || metric == "total_tokens" || metric == "cost_microunits"
}

func isCPAUsageBreakdownDimension(value string) bool {
	return value == "provider" || value == "upstream_host" || value == "api_key"
}

func (s *Service) SyncInstance(ctx context.Context, id string) (domain.SyncRequest, error) {
	instance, err := s.store.GetInstance(ctx, id)
	if err != nil {
		return domain.SyncRequest{}, err
	}
	streams := domain.CollectionStreamsFor(instance.Kind)
	scheduledAt := s.now()
	if err := s.store.ScheduleCollections(ctx, instance.ID, streams, scheduledAt); err != nil {
		return domain.SyncRequest{}, err
	}
	return domain.SyncRequest{
		InstanceID:  instance.ID,
		Streams:     streams,
		ScheduledAt: scheduledAt,
	}, nil
}

func (s *Service) CreateInstance(ctx context.Context, input CreateInstanceInput) (domain.Instance, error) {
	if !input.Kind.Valid() {
		return domain.Instance{}, errors.New("unsupported platform kind")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return domain.Instance{}, errors.New("name is required")
	}
	baseURL, err := normalizeBaseURL(input.BaseURL)
	if err != nil {
		return domain.Instance{}, err
	}

	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	verifyTLS := true
	if input.VerifyTLS != nil {
		verifyTLS = *input.VerifyTLS
	}
	timeoutMS := input.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = 8000
	}
	if timeoutMS < 1000 || timeoutMS > 60000 {
		return domain.Instance{}, errors.New("timeoutMs must be between 1000 and 60000")
	}
	interval := input.CollectionIntervalSeconds
	if interval == 0 {
		interval = 60
	}
	if interval < 30 || interval > 86400 {
		return domain.Instance{}, errors.New("collectionIntervalSeconds must be between 30 and 86400")
	}

	now := s.now()
	instance := domain.Instance{
		ID:                  newID(),
		Kind:                input.Kind,
		MeasurementLayer:    domain.MeasurementLayerFor(input.Kind),
		Name:                name,
		BaseURL:             baseURL,
		Enabled:             enabled,
		VerifyTLS:           verifyTLS,
		TimeoutMS:           timeoutMS,
		CollectionIntervalS: interval,
		Status:              domain.HealthUnknown,
		Capabilities:        []string{},
		ConfigRevision:      1,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	var encrypted *domain.EncryptedCredential
	if len(input.Credential) > 0 {
		payload, err := json.Marshal(input.Credential)
		if err != nil {
			return domain.Instance{}, fmt.Errorf("encode credential: %w", err)
		}
		value, err := s.secretBox.Encrypt(payload, credentialAAD(instance))
		if err != nil {
			return domain.Instance{}, fmt.Errorf("encrypt credential: %w", err)
		}
		encrypted = &value
	}
	return s.store.CreateInstance(ctx, instance, encrypted)
}

func (s *Service) UpdateInstance(ctx context.Context, id string, input UpdateInstanceInput) (domain.Instance, error) {
	instance, err := s.store.GetInstance(ctx, id)
	if err != nil {
		return domain.Instance{}, err
	}
	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" {
			return domain.Instance{}, errors.New("name cannot be empty")
		}
		instance.Name = name
	}
	if input.BaseURL != nil {
		baseURL, err := normalizeBaseURL(*input.BaseURL)
		if err != nil {
			return domain.Instance{}, err
		}
		instance.BaseURL = baseURL
		instance.Status = domain.HealthUnknown
		instance.LastError = ""
	}
	if input.Enabled != nil {
		instance.Enabled = *input.Enabled
	}
	if input.VerifyTLS != nil {
		instance.VerifyTLS = *input.VerifyTLS
		instance.Status = domain.HealthUnknown
		instance.LastError = ""
	}
	if input.TimeoutMS != nil {
		if *input.TimeoutMS < 1000 || *input.TimeoutMS > 60000 {
			return domain.Instance{}, errors.New("timeoutMs must be between 1000 and 60000")
		}
		instance.TimeoutMS = *input.TimeoutMS
	}
	if input.CollectionIntervalSeconds != nil {
		if *input.CollectionIntervalSeconds < 30 || *input.CollectionIntervalSeconds > 86400 {
			return domain.Instance{}, errors.New("collectionIntervalSeconds must be between 30 and 86400")
		}
		instance.CollectionIntervalS = *input.CollectionIntervalSeconds
	}
	instance.UpdatedAt = s.now()
	return s.store.UpdateInstanceConfig(ctx, instance)
}

func (s *Service) DeleteInstance(ctx context.Context, id string) error {
	return s.store.DeleteInstance(ctx, id)
}

func (s *Service) SetCredential(ctx context.Context, id string, credential connectors.Credential) error {
	instance, err := s.store.GetInstance(ctx, id)
	if err != nil {
		return err
	}
	if len(credential) == 0 {
		return errors.New("credential cannot be empty")
	}
	payload, err := json.Marshal(credential)
	if err != nil {
		return fmt.Errorf("encode credential: %w", err)
	}
	encrypted, err := s.secretBox.Encrypt(payload, credentialAAD(instance))
	if err != nil {
		return fmt.Errorf("encrypt credential: %w", err)
	}
	_, err = s.store.SetCredential(ctx, id, encrypted, s.now())
	return err
}

func (s *Service) ProbeInstance(ctx context.Context, id string) (domain.ProbeResult, error) {
	startedAt := s.now()
	probeCtx, cancelProbe := context.WithTimeout(ctx, manualProbeTimeout)
	instance, err := s.store.GetInstance(probeCtx, id)
	if err != nil {
		cancelProbe()
		return domain.ProbeResult{}, err
	}
	probe, err := s.collectProbe(probeCtx, instance)
	cancelProbe()
	if errors.Is(err, context.DeadlineExceeded) {
		probe = domain.ProbeResult{
			Status:    domain.HealthDown,
			Message:   "管理 API 探测超过 22 秒限制",
			CheckedAt: s.now(),
		}
		err = nil
	}
	if err != nil {
		return domain.ProbeResult{}, err
	}
	saveCtx, cancelSave := context.WithTimeout(ctx, manualProbeSaveTimeout)
	defer cancelSave()
	applied, err := s.store.SaveProbeResult(saveCtx, domain.ProbeRecord{
		InstanceID:             instance.ID,
		ExpectedConfigRevision: instance.ConfigRevision,
		Stream:                 "health",
		StartedAt:              startedAt,
		Probe:                  probe,
	})
	if err != nil {
		return domain.ProbeResult{}, err
	}
	if !applied {
		return domain.ProbeResult{}, fmt.Errorf("%w: instance configuration changed during probe", store.ErrConflict)
	}
	return probe, nil
}

func (s *Service) RunHealthCheck(ctx context.Context, job domain.HealthCheckJob, worker string) error {
	startedAt := s.now()
	completion := domain.HealthCheckCompletion{
		Job:       job,
		Worker:    job.LeaseOwner,
		StartedAt: startedAt,
	}
	if completion.Worker == "" {
		completion.Worker = worker
	}

	probeTimeout := schedulerProbeTimeout
	if !job.LeaseUntil.IsZero() {
		leaseBudget := time.Until(job.LeaseUntil) - 5*time.Second
		if leaseBudget < probeTimeout {
			probeTimeout = leaseBudget
		}
	}
	if probeTimeout <= 0 {
		completion.FinishedAt = s.now()
		completion.CollectorError = "health check lease expired before collection started"
		return s.store.CompleteHealthCheck(ctx, completion)
	}
	probeCtx, cancelProbe := context.WithTimeout(ctx, probeTimeout)
	instance, err := s.store.GetInstance(probeCtx, job.InstanceID)
	if err == nil {
		completion.Probe, err = s.collectProbe(probeCtx, instance)
	}
	cancelProbe()
	completion.FinishedAt = s.now()
	if err != nil {
		completion.CollectorError = err.Error()
		completion.Canceled = errors.Is(err, context.Canceled)
	}

	completionCtx := ctx
	var cancelCompletion context.CancelFunc
	if ctx.Err() != nil {
		completionCtx, cancelCompletion = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelCompletion()
	}
	return s.store.CompleteHealthCheck(completionCtx, completion)
}

func (s *Service) RunCollectionJob(ctx context.Context, job domain.CollectionJob, worker string) error {
	if job.Stream == "" || job.Stream == domain.CollectionStreamHealth {
		return s.RunHealthCheck(ctx, job, worker)
	}
	startedAt := s.now()
	completion := domain.DataCollectionCompletion{
		Job:       job,
		Worker:    job.LeaseOwner,
		StartedAt: startedAt,
	}
	if completion.Worker == "" {
		completion.Worker = worker
	}

	collectionTimeout := schedulerProbeTimeout
	if !job.LeaseUntil.IsZero() {
		leaseBudget := time.Until(job.LeaseUntil) - 5*time.Second
		if leaseBudget < collectionTimeout {
			collectionTimeout = leaseBudget
		}
	}
	if collectionTimeout <= 0 {
		completion.FinishedAt = s.now()
		completion.CollectorError = "collection lease expired before collection started"
		return s.store.CompleteDataCollection(ctx, completion)
	}

	collectionCtx, cancelCollection := context.WithTimeout(ctx, collectionTimeout)
	instance, err := s.store.GetInstance(collectionCtx, job.InstanceID)
	var credential connectors.Credential
	if err == nil {
		credential, err = s.loadCredential(collectionCtx, instance)
	}
	if err == nil {
		connector, ok := s.connectors.Get(instance.Kind)
		if !ok {
			err = errors.New("connector is not registered")
		} else {
			target := connectors.Target{
				BaseURL:   instance.BaseURL,
				VerifyTLS: instance.VerifyTLS,
				Timeout:   time.Duration(instance.TimeoutMS) * time.Millisecond,
			}
			switch job.Stream {
			case domain.CollectionStreamResources:
				collector, supported := connector.(connectors.ResourceCollector)
				if !supported {
					err = errors.New("resource collection is not supported for this platform")
				} else {
					result, collectErr := collector.CollectResources(collectionCtx, target, credential, job.ETag)
					completion.Resources = &result
					err = collectErr
				}
			case domain.CollectionStreamUsage:
				collector, supported := connector.(connectors.UsageCollector)
				if !supported {
					err = errors.New("usage collection is not supported for this platform")
				} else {
					to := startOfUTCDay(s.now()).Add(24 * time.Hour)
					from := to.AddDate(0, 0, -usageHistoryDays)
					result, collectErr := collector.CollectUsage(collectionCtx, target, credential, from, to, job.ETag)
					completion.Usage = &result
					err = collectErr
				}
			case domain.CollectionStreamRequests:
				collector, supported := connector.(connectors.RequestCollector)
				if !supported {
					err = errors.New("request collection is not supported for this platform")
				} else {
					to := s.now().UTC()
					from := to.Add(-requestHistoryInitialLookback)
					result, collectErr := collector.CollectRequests(collectionCtx, target, credential, from, to, job.Cursor)
					completion.Requests = &result
					err = collectErr
				}
			default:
				err = errors.New("unsupported collection stream")
			}
		}
	}
	cancelCollection()
	completion.FinishedAt = s.now()
	if err != nil {
		completion.CollectorError = collectionError(err)
		completion.Canceled = errors.Is(err, context.Canceled)
	}

	completionCtx := ctx
	var cancelCompletion context.CancelFunc
	if ctx.Err() != nil {
		completionCtx, cancelCompletion = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelCompletion()
	}
	if err := s.store.CompleteDataCollection(completionCtx, completion); err != nil {
		return err
	}
	if job.Stream == domain.CollectionStreamResources && completion.CollectorError == "" && !completion.Canceled {
		if _, err := s.store.CaptureConfigSnapshots(completionCtx, job.InstanceID, "collection", completion.FinishedAt); err != nil {
			return fmt.Errorf("capture configuration after collection: %w", err)
		}
		if _, err := s.store.ReconcileConfigDrifts(completionCtx, "", completion.FinishedAt); err != nil {
			return fmt.Errorf("evaluate configuration drift after collection: %w", err)
		}
	}
	return nil
}

func (s *Service) collectProbe(ctx context.Context, instance domain.Instance) (domain.ProbeResult, error) {
	connector, ok := s.connectors.Get(instance.Kind)
	if !ok {
		return domain.ProbeResult{}, errors.New("connector is not registered")
	}

	probe := domain.ProbeResult{Status: domain.HealthDown, CheckedAt: s.now()}
	credential, credentialErr := s.loadCredential(ctx, instance)

	if credentialErr != nil {
		if errors.Is(credentialErr, store.ErrUnavailable) ||
			errors.Is(credentialErr, context.Canceled) ||
			errors.Is(credentialErr, context.DeadlineExceeded) {
			return domain.ProbeResult{}, credentialErr
		}
		probe.Message = "凭证未配置或无法解密"
	} else {
		connectorProbe, connectorErr := connector.Probe(ctx, connectors.Target{
			BaseURL:   instance.BaseURL,
			VerifyTLS: instance.VerifyTLS,
			Timeout:   time.Duration(instance.TimeoutMS) * time.Millisecond,
		}, credential)
		if connectorErr != nil {
			if errors.Is(connectorErr, context.Canceled) || errors.Is(connectorErr, context.DeadlineExceeded) {
				return domain.ProbeResult{}, connectorErr
			}
			probe = domain.ProbeResult{
				Status:    domain.HealthDown,
				Message:   connectorErr.Error(),
				CheckedAt: s.now(),
			}
		} else {
			probe = connectorProbe
			if discoverer, ok := connector.(connectors.CapabilityDiscoverer); ok {
				target := connectors.Target{
					BaseURL: instance.BaseURL, VerifyTLS: instance.VerifyTLS,
					Timeout: time.Duration(instance.TimeoutMS) * time.Millisecond,
				}
				probe.CapabilityMatrix = discoverer.DiscoverCapabilities(ctx, target, credential, probe.Version)
				for _, capability := range probe.CapabilityMatrix {
					if capability.Supported() {
						probe.Capabilities = append(probe.Capabilities, capability.ID)
					}
				}
			}
		}
	}
	if probe.CheckedAt.IsZero() {
		probe.CheckedAt = s.now()
	}
	probe.Capabilities = sortedCapabilities(uniqueStrings(probe.Capabilities))
	return probe, nil
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func (s *Service) DashboardOverview(ctx context.Context) (domain.DashboardOverview, error) {
	instances, err := s.store.ListInstances(ctx)
	if err != nil {
		return domain.DashboardOverview{}, err
	}
	now := s.now()
	overview := domain.DashboardOverview{
		GeneratedAt: now,
		DemoMode:    s.demoMode,
		Summary:     summarize(instances),
		Instances:   instances,
		Metrics: []domain.DashboardMetric{
			{Label: "边缘请求", Unit: "次", Layer: "edge"},
			{Label: "上游尝试", Unit: "次", Layer: "upstream"},
			{Label: "成功率", Unit: "%", Precision: 2},
			{Label: "P95 延迟", Unit: "ms"},
			{Label: "Token", Unit: "token"},
			{Label: "预估成本", Unit: "USD", Precision: 2},
		},
		Timeseries:    []domain.TimeseriesPoint{},
		Incidents:     []domain.AlertIncident{},
		RiskResources: []domain.ResourceRiskGroup{},
	}
	if s.demoMode {
		overview.Metrics = []domain.DashboardMetric{
			{Label: "边缘请求", Value: 12840, Unit: "次", Delta: 8.4, Layer: "edge"},
			{Label: "上游尝试", Value: 13306, Unit: "次", Delta: 9.1, Layer: "upstream"},
			{Label: "成功率", Value: 99.42, Unit: "%", Delta: 0.18, Precision: 2},
			{Label: "P95 延迟", Value: 1840, Unit: "ms", Delta: -6.2},
			{Label: "Token", Value: 42700000, Unit: "token", Delta: 12.8},
			{Label: "预估成本", Value: 68.42, Unit: "USD", Delta: 5.7, Precision: 2},
		}
		overview.Timeseries = demoTimeseries(now)
	} else {
		to := startOfUTCDay(now).Add(24 * time.Hour)
		from := to.AddDate(0, 0, -usageHistoryDays)
		report, reportErr := s.UsageReport(ctx, domain.UsageFilter{From: from, To: to})
		if reportErr != nil {
			return domain.DashboardOverview{}, reportErr
		}
		var edge, upstream domain.UsageLayerSummary
		for _, summary := range report.Summaries {
			if summary.Layer == domain.MeasurementEdge {
				edge = summary
			} else if summary.Layer == domain.MeasurementUpstream {
				upstream = summary
			}
		}
		totalTokens := edge.TotalTokens + upstream.TotalTokens
		totalCost := edge.CostMicrounits + upstream.CostMicrounits
		overview.Metrics = []domain.DashboardMetric{
			{Label: "边缘请求", Value: float64(edge.Requests), Unit: "次", Layer: "edge"},
			{Label: "上游尝试", Value: float64(upstream.Attempts), Unit: "次", Layer: "upstream"},
			{Label: "成功率", Unit: "%", Precision: 2},
			{Label: "P95 延迟", Unit: "ms"},
			{Label: "Token", Value: float64(totalTokens), Unit: "token"},
			{Label: "预估成本", Value: float64(totalCost) / 1_000_000, Unit: "USD", Precision: 2},
		}
		overview.Timeseries = make([]domain.TimeseriesPoint, 0, len(report.Points))
		for _, point := range report.Points {
			overview.Timeseries = append(overview.Timeseries, domain.TimeseriesPoint{
				Timestamp:        point.Timestamp,
				EdgeRequests:     point.EdgeRequests,
				UpstreamAttempts: point.UpstreamAttempts,
				Errors:           point.Errors,
			})
		}
	}
	incidentPage, err := s.store.ListAlertIncidents(ctx, domain.AlertIncidentFilter{Status: "active", Limit: 5})
	if err != nil {
		return domain.DashboardOverview{}, err
	}
	overview.Incidents = append([]domain.AlertIncident{}, incidentPage.Items...)
	overview.AlertSummary = incidentPage.Summary
	riskResources, err := s.store.ListResourceRiskGroups(ctx, "", "", 3)
	if err != nil {
		return domain.DashboardOverview{}, err
	}
	if len(riskResources) > 6 {
		riskResources = riskResources[:6]
	}
	overview.RiskResources = append([]domain.ResourceRiskGroup{}, riskResources...)
	topologyRelations, err := s.store.ListTopologyRelations(ctx)
	if err != nil {
		return domain.DashboardOverview{}, err
	}
	overview.TopologyRelations = append([]domain.TopologyRelation{}, topologyRelations...)
	return overview, nil
}

func hasMetric(metrics []string, wanted string) bool {
	for _, metric := range metrics {
		if metric == wanted {
			return true
		}
	}
	return false
}

var usageMetrics = []string{
	"requests",
	"attempts",
	"successes",
	"errors",
	"input_tokens",
	"output_tokens",
	"cached_tokens",
	"total_tokens",
	"cost_microunits",
}

func expectedUsageMetrics(kind domain.PlatformKind) []string {
	switch kind {
	case domain.PlatformNewAPI:
		return []string{"requests", "successes", "total_tokens", "cost_microunits"}
	case domain.PlatformCLIProxyAPI:
		return []string{"attempts", "successes", "errors"}
	case domain.PlatformSub2API:
		return []string{"attempts", "input_tokens", "output_tokens", "cached_tokens", "total_tokens", "cost_microunits"}
	case domain.PlatformCPAMP:
		return []string{"attempts", "successes", "errors", "input_tokens", "output_tokens", "cached_tokens", "total_tokens", "cost_microunits"}
	default:
		return []string{}
	}
}

func finalizeUsageAvailability(report *domain.UsageReport) {
	if report.Sources == nil {
		report.Sources = []domain.UsageSourceSummary{}
	}
	for index := range report.Sources {
		source := &report.Sources[index]
		observed := append([]string(nil), source.AvailableMetrics...)
		expected := expectedUsageMetrics(source.Kind)
		source.AvailableMetrics = sortedUniqueStrings(append(observed, expected...))
		if source.QualityFlags == nil {
			source.QualityFlags = map[string]any{}
		}
		switch {
		case source.CurrentBuckets > 0:
			source.DataState = "available"
			for _, metric := range expected {
				if source.MetricBuckets[metric] == 0 {
					source.DataState = "partial"
					break
				}
			}
		case source.FailureCount > 0:
			source.DataState = "collector_error"
		case source.LastSuccessAt != nil:
			source.DataState = "supported_no_data"
		default:
			source.DataState = "never_collected"
		}
	}

	coverage := make([]domain.UsageMetricCoverage, 0, len(usageMetrics)*2)
	for _, layer := range []domain.MeasurementLayer{domain.MeasurementEdge, domain.MeasurementUpstream} {
		for _, metric := range usageMetrics {
			item := domain.UsageMetricCoverage{Layer: layer, Metric: metric, State: "unavailable"}
			supportedSources := 0
			complete := true
			for index := range report.Sources {
				source := &report.Sources[index]
				if source.Layer != layer {
					continue
				}
				item.TotalSources++
				item.TotalBuckets += source.CurrentBuckets
				availableBuckets := source.MetricBuckets[metric]
				item.AvailableBuckets += availableBuckets
				if availableBuckets > 0 {
					item.AvailableSources++
				}
				if hasMetric(expectedUsageMetrics(source.Kind), metric) {
					supportedSources++
				}
				if source.CurrentBuckets == 0 || availableBuckets != source.CurrentBuckets {
					complete = false
				}
			}
			switch {
			case item.TotalSources == 0:
				item.State = "unavailable"
			case item.AvailableSources == item.TotalSources && complete:
				item.State = "available"
			case item.AvailableSources > 0:
				item.State = "partial"
			case supportedSources > 0:
				item.State = "supported_no_data"
			default:
				item.State = "unavailable"
			}
			coverage = append(coverage, item)
		}
	}
	report.MetricCoverage = coverage
}

func sortedUniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			seen[value] = struct{}{}
		}
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func (s *Service) SeedDemo(ctx context.Context) error {
	now := s.now()
	values := []struct {
		id           string
		kind         domain.PlatformKind
		name         string
		baseURL      string
		version      string
		latency      int64
		capabilities []string
		credential   connectors.Credential
	}{
		{"00000000-0000-4000-8000-000000000101", domain.PlatformNewAPI, "NewAPI Edge", "https://newapi.example.invalid", "0.9.6", 86, []string{"health", "channels", "log_stats", "logs", "data_flow"}, connectors.Credential{"access_token": "demo", "user_id": "1"}},
		{"00000000-0000-4000-8000-000000000102", domain.PlatformCPAMP, "CPAMP Primary", "https://cpamp.example.invalid", "1.11.0", 112, []string{"health", "collector_status", "dashboard_summary", "analytics", "usage"}, connectors.Credential{"admin_key": "demo"}},
		{"00000000-0000-4000-8000-000000000103", domain.PlatformCLIProxyAPI, "CPA Node 01", "https://cpa.example.invalid", "7.2.72", 139, []string{"health", "version", "auth_files", "api_key_usage", "logs"}, connectors.Credential{"management_key": "demo"}},
		{"00000000-0000-4000-8000-000000000104", domain.PlatformSub2API, "Sub2API HK", "https://sub2api.example.invalid", "0.1.153", 174, []string{"health", "dashboard_snapshot", "accounts", "usage"}, connectors.Credential{"api_key": "demo"}},
	}
	for index, value := range values {
		if _, err := s.store.GetInstance(ctx, value.id); err == nil {
			continue
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		seenAt := now.Add(-time.Duration(index+1) * 18 * time.Second)
		instance := domain.Instance{
			ID:                   value.id,
			Kind:                 value.kind,
			MeasurementLayer:     domain.MeasurementLayerFor(value.kind),
			Name:                 value.name,
			BaseURL:              value.baseURL,
			Enabled:              true,
			VerifyTLS:            true,
			TimeoutMS:            8000,
			CollectionIntervalS:  60,
			Status:               domain.HealthHealthy,
			LatencyMS:            value.latency,
			Version:              value.version,
			LastSeenAt:           &seenAt,
			Capabilities:         value.capabilities,
			CredentialConfigured: true,
			ConfigRevision:       1,
			CreatedAt:            now.Add(-30 * 24 * time.Hour),
			UpdatedAt:            seenAt,
		}
		payload, _ := json.Marshal(value.credential)
		encrypted, err := s.secretBox.Encrypt(payload, credentialAAD(instance))
		if err != nil {
			return err
		}
		if _, err := s.store.CreateInstance(ctx, instance, &encrypted); err != nil {
			if errors.Is(err, store.ErrConflict) {
				if _, lookupErr := s.store.GetInstance(ctx, instance.ID); lookupErr == nil {
					continue
				}
			}
			return err
		}
	}
	return s.seedDemoRequestObservations(ctx, now)
}

func (s *Service) seedDemoRequestObservations(ctx context.Context, now time.Time) error {
	demoKinds := map[string]domain.PlatformKind{
		"00000000-0000-4000-8000-000000000101": domain.PlatformNewAPI,
		"00000000-0000-4000-8000-000000000103": domain.PlatformCLIProxyAPI,
		"00000000-0000-4000-8000-000000000104": domain.PlatformSub2API,
	}
	for instanceID := range demoKinds {
		if err := s.store.ScheduleCollections(ctx, instanceID, []string{domain.CollectionStreamRequests}, now.Add(-time.Second)); err != nil {
			return err
		}
	}
	jobs, err := s.store.ClaimCollectionJobs(ctx, "demo-request-seed", 64, time.Minute)
	if err != nil {
		return err
	}
	defer func() { _ = s.store.ReleaseCollectionJobs(context.Background(), jobs) }()

	seeded := 0
	for _, job := range jobs {
		kind, expected := demoKinds[job.InstanceID]
		if !expected || job.Stream != domain.CollectionStreamRequests {
			continue
		}
		if err := s.store.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
			Job: job, Worker: job.LeaseOwner, StartedAt: now.Add(-250 * time.Millisecond), FinishedAt: now,
			Requests: &domain.RequestCollection{
				Observations: demoRequestObservations(job.InstanceID, kind, now),
				CollectedAt:  now,
				Cursor:       json.RawMessage(`{}`),
			},
		}); err != nil {
			return err
		}
		seeded++
	}
	if seeded != len(demoKinds) {
		return fmt.Errorf("seed demo request streams: completed %d of %d", seeded, len(demoKinds))
	}
	return nil
}

func demoRequestObservations(instanceID string, kind domain.PlatformKind, now time.Time) []domain.RequestObservation {
	const baselineSamples = 120
	const currentSamples = 40
	result := make([]domain.RequestObservation, 0, baselineSamples+currentSamples)
	for index := 0; index < baselineSamples+currentSamples; index++ {
		occurredAt := now.Add(-7 * time.Hour).Add(time.Duration(index) * 3 * time.Minute)
		if index >= baselineSamples {
			occurredAt = now.Add(-time.Hour).Add(time.Duration(index-baselineSamples) * 90 * time.Second)
		}
		latency := int64(420 + index%8*55)
		outcome, errorClass, status := domain.RequestOutcomeSuccess, domain.ErrorClassNone, http.StatusOK
		if index == 30 || index == 90 || (index >= baselineSamples && index%5 == 0) {
			classes := []string{domain.ErrorClassRateLimit, domain.ErrorClassQuota, domain.ErrorClassModel, domain.ErrorClassUpstream}
			errorClass = classes[index%len(classes)]
			outcome, status = domain.RequestOutcomeError, http.StatusTooManyRequests
		}
		if index >= baselineSamples {
			latency = int64(1900 + index%7*420)
		}

		platformOrdinal := int64(1)
		source := domain.RequestSourceNewAPILogs
		layer := domain.MeasurementEdge
		model, channel, group := "gpt-5", "7", ""
		dimensions := map[string]any{
			"stream": true, "requestIdAvailable": true, "upstreamRequestIdAvailable": true,
			"sourceContract": "newapi_log_v1",
		}
		offset := time.Duration(0)
		switch kind {
		case domain.PlatformCLIProxyAPI:
			platformOrdinal, source, layer = 2, domain.RequestSourceCPALogs, domain.MeasurementUpstream
			model, channel, offset = "", "", 320*time.Millisecond
			dimensions = map[string]any{
				"safeSummary": true, "rawLogStored": false, "pathStored": false,
				"modelAvailable": false, "channelAvailable": false,
				"timestampTimezone": "relayctl_local", "sourceContract": "cliproxyapi_gin_summary_v1",
			}
		case domain.PlatformSub2API:
			platformOrdinal, source, layer = 3, domain.RequestSourceSub2APIOps, domain.MeasurementUpstream
			channel, group, offset = "", "1", 180*time.Millisecond
			dimensions = map[string]any{
				"platform": "openai", "stream": true, "requestIdAvailable": true,
				"sourceContract": "sub2api_ops_requests_v1",
			}
		}
		fingerprint := fmt.Sprintf("%064x", index+1)
		upstreamFingerprint := fingerprint
		inputTokens, outputTokens := int64(800+index%11*25), int64(240+index%7*20)
		if kind != domain.PlatformNewAPI {
			upstreamFingerprint = ""
			inputTokens, outputTokens = 0, 0
		}
		result = append(result, domain.RequestObservation{
			InstanceID: instanceID, MeasurementLayer: layer, Source: source,
			SourceKey: fmt.Sprintf("%064x", platformOrdinal<<32|int64(index+1)), OccurredAt: occurredAt.Add(offset),
			Outcome: outcome, StatusCode: status, ErrorClass: errorClass, ClassificationConfidence: domain.ConfidenceExact,
			LatencyMS: &latency, Model: model, Channel: channel, Group: group,
			RequestFingerprint: fingerprint, UpstreamFingerprint: upstreamFingerprint,
			InputTokens: inputTokens, OutputTokens: outputTokens, Dimensions: dimensions,
		})
	}
	return result
}

func summarize(instances []domain.Instance) domain.DashboardSummary {
	summary := domain.DashboardSummary{Total: len(instances), Overall: domain.HealthUnknown}
	for _, instance := range instances {
		switch instance.Status {
		case domain.HealthHealthy:
			summary.Healthy++
		case domain.HealthDegraded:
			summary.Degraded++
		case domain.HealthDown:
			summary.Down++
		}
	}
	switch {
	case summary.Down > 0:
		summary.Overall = domain.HealthDown
	case summary.Degraded > 0:
		summary.Overall = domain.HealthDegraded
	case summary.Total > 0 && summary.Healthy == summary.Total:
		summary.Overall = domain.HealthHealthy
	}
	return summary
}

func demoTimeseries(now time.Time) []domain.TimeseriesPoint {
	edge := []int64{540, 430, 380, 610, 840, 1120, 1380, 1240, 1080, 990, 730, 560}
	upstream := []int64{568, 451, 403, 638, 871, 1168, 1441, 1292, 1115, 1028, 757, 588}
	errors := []int64{4, 3, 2, 5, 8, 7, 12, 10, 8, 6, 5, 4}
	points := make([]domain.TimeseriesPoint, 0, len(edge))
	start := now.Truncate(2 * time.Hour).Add(-22 * time.Hour)
	for index := range edge {
		points = append(points, domain.TimeseriesPoint{
			Timestamp:        start.Add(time.Duration(index) * 2 * time.Hour),
			EdgeRequests:     edge[index],
			UpstreamAttempts: upstream[index],
			Errors:           errors[index],
		})
	}
	return points
}

func normalizeBaseURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", errors.New("baseUrl is invalid")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", errors.New("baseUrl must use http or https")
	}
	if parsed.Host == "" {
		return "", errors.New("baseUrl must include a host")
	}
	if parsed.User != nil {
		return "", errors.New("baseUrl must not contain credentials")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

func credentialAAD(instance domain.Instance) []byte {
	return []byte("relayctl|" + instance.ID + "|" + string(instance.Kind))
}

func newID() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	hexValue := hex.EncodeToString(bytes)
	return strings.Join([]string{
		hexValue[0:8], hexValue[8:12], hexValue[12:16], hexValue[16:20], hexValue[20:32],
	}, "-")
}

func minDuration(left, right time.Duration) time.Duration {
	if left < right {
		return left
	}
	return right
}

func (s *Service) completeManagementOperation(completion domain.ManagementOperationCompletion) error {
	completionCtx, cancelCompletion := context.WithTimeout(context.Background(), managementCompletionTimeout)
	defer cancelCompletion()
	var lastErr error
	for attempt := 0; attempt < managementCompletionAttempts; attempt++ {
		lastErr = s.store.CompleteManagementOperation(completionCtx, completion)
		if lastErr == nil || !retryableManagementCompletionError(lastErr) {
			return lastErr
		}
		if attempt == managementCompletionAttempts-1 || completionCtx.Err() != nil {
			break
		}
		delay := managementCompletionRetryDelay * time.Duration(1<<attempt)
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-completionCtx.Done():
			timer.Stop()
			return completionCtx.Err()
		}
	}
	return lastErr
}

func retryableManagementCompletionError(err error) bool {
	return errors.Is(err, store.ErrUnavailable) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

func managementRemoteStatus(err error) int {
	var remoteErr *connectors.RemoteError
	if errors.As(err, &remoteErr) {
		return remoteErr.StatusCode
	}
	return 0
}

func classifyManagementActionError(err error) *ManagementActionError {
	failure := &ManagementActionError{
		Code:       "upstream_contract_error",
		Message:    "上游管理接口返回了无法识别的结果",
		HTTPStatus: http.StatusBadGateway,
		cause:      err,
	}
	if errors.Is(err, context.DeadlineExceeded) {
		failure.Code = "upstream_timeout"
		failure.Message = "上游管理操作超时"
		failure.HTTPStatus = http.StatusGatewayTimeout
		return failure
	}
	if errors.Is(err, context.Canceled) {
		failure.Code = "request_canceled"
		failure.Message = "管理操作已取消"
		failure.HTTPStatus = http.StatusRequestTimeout
		return failure
	}
	if errors.Is(err, connectors.ErrRemoteUnreachable) {
		failure.Code = "upstream_unreachable"
		failure.Message = "无法连接上游管理接口"
		failure.HTTPStatus = http.StatusBadGateway
		return failure
	}
	if errors.Is(err, connectors.ErrResourceMissing) {
		failure.Code = "upstream_resource_missing"
		failure.Message = "上游资源已不存在，请先刷新资源快照"
		failure.HTTPStatus = http.StatusConflict
		return failure
	}
	if errors.Is(err, connectors.ErrRevisionConflict) {
		failure.Code = "revision_conflict"
		failure.Message = "上游资源在预览后已发生变化，请重新载入表单"
		failure.HTTPStatus = http.StatusConflict
		return failure
	}
	var remoteErr *connectors.RemoteError
	if !errors.As(err, &remoteErr) {
		return failure
	}
	switch remoteErr.StatusCode {
	case http.StatusUnauthorized:
		failure.Code = "upstream_credential_rejected"
		failure.Message = "上游拒绝了当前管理凭据"
		failure.HTTPStatus = http.StatusBadGateway
	case http.StatusForbidden:
		failure.Code = "upstream_permission_denied"
		failure.Message = "当前管理凭据没有执行此操作的权限"
		failure.HTTPStatus = http.StatusBadGateway
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		failure.Code = "upstream_action_not_supported"
		failure.Message = "当前上游实例版本不支持此管理操作"
		failure.HTTPStatus = http.StatusConflict
	case http.StatusLocked:
		failure.Code = "upstream_compliance_required"
		failure.Message = "Sub2API 需要先完成管理员合规确认"
		failure.HTTPStatus = http.StatusLocked
	case http.StatusTooManyRequests:
		failure.Code = "upstream_rate_limited"
		failure.Message = "上游管理接口触发了速率限制"
		failure.HTTPStatus = http.StatusTooManyRequests
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		failure.Code = "upstream_unavailable"
		failure.Message = "上游管理接口暂时不可用"
		failure.HTTPStatus = http.StatusBadGateway
	default:
		failure.Code = "upstream_rejected"
		failure.Message = "上游拒绝执行此管理操作"
		failure.HTTPStatus = http.StatusBadGateway
	}
	return failure
}

func sortedCapabilities(values []string) []string {
	result := append([]string(nil), values...)
	sort.Strings(result)
	return result
}

func (s *Service) loadCredential(ctx context.Context, instance domain.Instance) (connectors.Credential, error) {
	encrypted, err := s.store.GetCredential(ctx, instance.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errors.New("stored credential is not configured")
	}
	if err != nil {
		return nil, err
	}
	plaintext, err := s.secretBox.Decrypt(encrypted, credentialAAD(instance))
	if err != nil {
		return nil, errors.New("stored credential cannot be decrypted")
	}
	credential := connectors.Credential{}
	if err := json.Unmarshal(plaintext, &credential); err != nil {
		return nil, errors.New("stored credential is invalid")
	}
	return credential, nil
}

func startOfUTCDay(value time.Time) time.Time {
	value = value.UTC()
	return time.Date(value.Year(), value.Month(), value.Day(), 0, 0, 0, 0, time.UTC)
}

func collectionError(err error) string {
	message := strings.TrimSpace(err.Error())
	if len(message) > 1000 {
		return message[:1000]
	}
	return message
}
