package store

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

type memoryCollectorState struct {
	enabled       bool
	nextRun       time.Time
	leaseOwner    string
	leaseUntil    time.Time
	lastSuccess   *time.Time
	failureCount  int
	lastErrorCode string
	etag          string
	cursor        json.RawMessage
	latestRun     *domain.CollectionRunSummary
}

type Memory struct {
	mu                      sync.RWMutex
	instances               map[string]domain.Instance
	credentials             map[string]domain.EncryptedCredential
	capabilities            map[string]map[string]domain.InstanceCapability
	collectors              map[string]memoryCollectorState
	resources               map[string]domain.ExternalResource
	usage                   map[string]domain.UsageBucket
	requestObservations     map[string]domain.RequestObservation
	operations              map[string]domain.ManagementOperation
	approvals               map[string]domain.ManagementApproval
	budgets                 map[string]domain.TenantBudget
	managementTasks         map[string]domain.ManagementTask
	alertRules              map[string]domain.AlertRule
	incidents               map[string]domain.AlertIncident
	timeline                map[string][]domain.AlertTimelineEvent
	channels                map[string]domain.NotificationChannel
	channelConfigs          map[string]domain.EncryptedCredential
	deliveries              map[string]domain.NotificationDelivery
	topologyRelations       map[string]domain.TopologyRelation
	configSnapshots         map[string]domain.ConfigSnapshot
	configDiffs             map[string][]domain.ConfigSnapshotDiff
	desiredTemplates        map[string]domain.DesiredStateTemplate
	configDrifts            map[string]domain.ConfigDrift
	maintenanceWindows      map[string]domain.MaintenanceWindow
	runbookBindings         map[string]domain.RunbookBinding
	automationSuggestions   map[string]domain.AutomationSuggestion
	governanceChanges       map[string]domain.GovernanceChange
	users                   map[string]domain.User
	usernames               map[string]string
	authSessions            map[string]domain.AuthSession
	apiClients              map[string]domain.APIClient
	apiClientTokens         map[string]string
	securityAudits          []domain.SecurityAuditEvent
	integrationEvents       map[string]domain.IntegrationEvent
	maintenanceRuns         map[string]domain.MaintenanceRun
	retentionPolicy         domain.DataRetentionPolicy
	leaseSequence           uint64
	usageSequence           int64
	requestSequence         int64
	timelineSequence        int64
	governanceEventSequence int64
	sloPolicy               domain.SLOPolicy
}

func NewMemory() *Memory {
	memory := &Memory{
		instances:             make(map[string]domain.Instance),
		credentials:           make(map[string]domain.EncryptedCredential),
		capabilities:          make(map[string]map[string]domain.InstanceCapability),
		collectors:            make(map[string]memoryCollectorState),
		resources:             make(map[string]domain.ExternalResource),
		usage:                 make(map[string]domain.UsageBucket),
		requestObservations:   make(map[string]domain.RequestObservation),
		operations:            make(map[string]domain.ManagementOperation),
		approvals:             make(map[string]domain.ManagementApproval),
		budgets:               make(map[string]domain.TenantBudget),
		managementTasks:       make(map[string]domain.ManagementTask),
		alertRules:            make(map[string]domain.AlertRule),
		incidents:             make(map[string]domain.AlertIncident),
		timeline:              make(map[string][]domain.AlertTimelineEvent),
		channels:              make(map[string]domain.NotificationChannel),
		channelConfigs:        make(map[string]domain.EncryptedCredential),
		deliveries:            make(map[string]domain.NotificationDelivery),
		topologyRelations:     make(map[string]domain.TopologyRelation),
		configSnapshots:       make(map[string]domain.ConfigSnapshot),
		configDiffs:           make(map[string][]domain.ConfigSnapshotDiff),
		desiredTemplates:      make(map[string]domain.DesiredStateTemplate),
		configDrifts:          make(map[string]domain.ConfigDrift),
		maintenanceWindows:    make(map[string]domain.MaintenanceWindow),
		runbookBindings:       make(map[string]domain.RunbookBinding),
		automationSuggestions: make(map[string]domain.AutomationSuggestion),
		governanceChanges:     make(map[string]domain.GovernanceChange),
		users:                 make(map[string]domain.User),
		usernames:             make(map[string]string),
		authSessions:          make(map[string]domain.AuthSession),
		apiClients:            make(map[string]domain.APIClient),
		apiClientTokens:       make(map[string]string),
		integrationEvents:     make(map[string]domain.IntegrationEvent),
		maintenanceRuns:       make(map[string]domain.MaintenanceRun),
		retentionPolicy: domain.DataRetentionPolicy{
			Enabled: true, RawRequestDays: 30, RollupDays: 730, CollectionRunDays: 90,
			ConfigSnapshotDays: 365, SecurityAuditDays: 730, IntegrationEventDays: 180,
			Revision: 1, UpdatedBy: "system", UpdatedAt: time.Now().UTC(),
		},
		sloPolicy: domain.SLOPolicy{
			ID: "global", Name: "统一请求可用性 SLO", TargetPercent: 99,
			LatencyObjectiveMS: 3000, WindowDays: 30, Provisional: true,
			UpdatedAt: time.Now().UTC(),
		},
	}
	memory.seedAlertRules(time.Now().UTC())
	memory.seedGovernance(time.Now().UTC())
	return memory
}

func (m *Memory) Name() string { return "memory" }

func (m *Memory) Ping(context.Context) error { return nil }

func (m *Memory) ListInstances(_ context.Context) ([]domain.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	instances := make([]domain.Instance, 0, len(m.instances))
	for _, instance := range m.instances {
		instances = append(instances, cloneInstance(instance))
	}
	sort.Slice(instances, func(i, j int) bool {
		if instances[i].Status == instances[j].Status {
			return instances[i].Name < instances[j].Name
		}
		return statusOrder(instances[i].Status) < statusOrder(instances[j].Status)
	})
	return instances, nil
}

func (m *Memory) GetInstance(_ context.Context, id string) (domain.Instance, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	instance, ok := m.instances[id]
	if !ok {
		return domain.Instance{}, ErrNotFound
	}
	return cloneInstance(instance), nil
}

func (m *Memory) CreateInstance(_ context.Context, instance domain.Instance, credential *domain.EncryptedCredential) (domain.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.instances[instance.ID]; exists {
		return domain.Instance{}, ErrConflict
	}
	if instance.MeasurementLayer == "" {
		instance.MeasurementLayer = domain.MeasurementLayerFor(instance.Kind)
	}
	if instance.ConfigRevision < 1 {
		instance.ConfigRevision = 1
	}
	if credential != nil {
		instance.CredentialConfigured = true
		m.credentials[instance.ID] = cloneCredential(*credential)
	}
	m.instances[instance.ID] = cloneInstance(instance)
	for _, stream := range domain.CollectionStreamsFor(instance.Kind) {
		m.collectors[collectorKey(instance.ID, stream)] = memoryCollectorState{enabled: true, nextRun: instance.CreatedAt}
	}
	return cloneInstance(instance), nil
}

func (m *Memory) UpdateInstanceConfig(_ context.Context, instance domain.Instance) (domain.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, exists := m.instances[instance.ID]
	if !exists {
		return domain.Instance{}, ErrNotFound
	}
	if current.ConfigRevision != instance.ConfigRevision {
		return domain.Instance{}, ErrConflict
	}
	connectionChanged := current.BaseURL != instance.BaseURL || current.VerifyTLS != instance.VerifyTLS
	current.Name = instance.Name
	current.BaseURL = instance.BaseURL
	current.Enabled = instance.Enabled
	current.VerifyTLS = instance.VerifyTLS
	current.TimeoutMS = instance.TimeoutMS
	current.CollectionIntervalS = instance.CollectionIntervalS
	if connectionChanged {
		current.Status = domain.HealthUnknown
		current.LastError = ""
	}
	current.UpdatedAt = instance.UpdatedAt
	current.ConfigRevision++
	m.instances[instance.ID] = cloneInstance(current)
	m.scheduleCollectorsLocked(instance.ID, instance.UpdatedAt)
	return cloneInstance(current), nil
}

func (m *Memory) DeleteInstance(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.instances[id]; !exists {
		return ErrNotFound
	}
	delete(m.instances, id)
	delete(m.credentials, id)
	for key := range m.collectors {
		instanceID, _ := splitCollectorKey(key)
		if instanceID == id {
			delete(m.collectors, key)
		}
	}
	for key, resource := range m.resources {
		if resource.InstanceID == id {
			delete(m.resources, key)
		}
	}
	for key, bucket := range m.usage {
		if bucket.InstanceID == id {
			delete(m.usage, key)
		}
	}
	for key, observation := range m.requestObservations {
		if observation.InstanceID == id {
			delete(m.requestObservations, key)
		}
	}
	for key, operation := range m.operations {
		if operation.InstanceID == id {
			delete(m.operations, key)
		}
	}
	for key, approval := range m.approvals {
		if approval.InstanceID == id {
			delete(m.approvals, key)
		}
	}
	for key, budget := range m.budgets {
		if budget.InstanceID == id {
			delete(m.budgets, key)
		}
	}
	for key, rule := range m.alertRules {
		if rule.InstanceID == id {
			rule.InstanceID = ""
			rule.InstanceName = ""
			m.alertRules[key] = rule
		}
	}
	for key, incident := range m.incidents {
		if incident.InstanceID == id {
			incident.InstanceID = ""
			incident.InstanceName = ""
			m.incidents[key] = incident
		}
	}
	for key, relation := range m.topologyRelations {
		if relation.SourceInstanceID == id || relation.TargetInstanceID == id {
			delete(m.topologyRelations, key)
		}
	}
	return nil
}

func (m *Memory) SetCredential(_ context.Context, id string, value domain.EncryptedCredential, updatedAt time.Time) (domain.Instance, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	instance, exists := m.instances[id]
	if !exists {
		return domain.Instance{}, ErrNotFound
	}
	m.credentials[id] = cloneCredential(value)
	instance.CredentialConfigured = true
	instance.ConfigRevision++
	instance.Status = domain.HealthUnknown
	instance.LastError = ""
	instance.UpdatedAt = updatedAt
	m.instances[id] = cloneInstance(instance)
	m.scheduleCollectorsLocked(id, updatedAt)
	return cloneInstance(instance), nil
}

func (m *Memory) GetCredential(_ context.Context, id string) (domain.EncryptedCredential, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	value, exists := m.credentials[id]
	if !exists {
		return domain.EncryptedCredential{}, ErrNotFound
	}
	return cloneCredential(value), nil
}

func (m *Memory) SaveProbeResult(_ context.Context, record domain.ProbeRecord) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	instance, exists := m.instances[record.InstanceID]
	if !exists {
		return false, ErrNotFound
	}
	if instance.ConfigRevision != record.ExpectedConfigRevision {
		return false, nil
	}
	applyProbe(&instance, record.Probe)
	m.replaceCapabilitiesLocked(record.InstanceID, record.Probe)
	m.instances[record.InstanceID] = cloneInstance(instance)
	return true, nil
}

func (m *Memory) ClaimHealthChecks(_ context.Context, worker string, limit int, lease time.Duration) ([]domain.HealthCheckJob, error) {
	jobs, err := m.claimCollectionJobs(worker, limit, lease, domain.CollectionStreamHealth)
	return jobs, err
}

func (m *Memory) ClaimCollectionJobs(_ context.Context, worker string, limit int, lease time.Duration) ([]domain.CollectionJob, error) {
	return m.claimCollectionJobs(worker, limit, lease, "")
}

func (m *Memory) claimCollectionJobs(worker string, limit int, lease time.Duration, onlyStream string) ([]domain.CollectionJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 {
		return []domain.CollectionJob{}, nil
	}
	now := time.Now().UTC()
	keys := make([]string, 0, len(m.collectors))
	for key := range m.collectors {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	jobs := make([]domain.CollectionJob, 0, limit)
	for _, key := range keys {
		id, stream := splitCollectorKey(key)
		if onlyStream != "" && stream != onlyStream {
			continue
		}
		instance, exists := m.instances[id]
		state := m.collectors[key]
		if !exists || !instance.Enabled || state.nextRun.After(now) || (state.leaseOwner != "" && state.leaseUntil.After(now)) {
			continue
		}
		m.leaseSequence++
		state.leaseOwner = worker + ":" + strconv.FormatUint(m.leaseSequence, 10)
		state.leaseUntil = now.Add(lease)
		m.collectors[key] = state
		jobs = append(jobs, domain.CollectionJob{
			InstanceID:             id,
			Stream:                 stream,
			ExpectedConfigRevision: instance.ConfigRevision,
			LeaseOwner:             state.leaseOwner,
			LeaseUntil:             state.leaseUntil,
			ETag:                   state.etag,
			Cursor:                 append(json.RawMessage(nil), state.cursor...),
		})
		if len(jobs) == limit {
			break
		}
	}
	return jobs, nil
}

func (m *Memory) ReleaseHealthChecks(_ context.Context, jobs []domain.HealthCheckJob) error {
	return m.releaseCollectionJobs(jobs)
}

func (m *Memory) ReleaseCollectionJobs(_ context.Context, jobs []domain.CollectionJob) error {
	return m.releaseCollectionJobs(jobs)
}

func (m *Memory) releaseCollectionJobs(jobs []domain.CollectionJob) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	for _, job := range jobs {
		key := collectorKey(job.InstanceID, healthStream(job.Stream))
		state, exists := m.collectors[key]
		if !exists || state.leaseOwner != job.LeaseOwner {
			continue
		}
		state.leaseOwner = ""
		state.leaseUntil = time.Time{}
		state.nextRun = now
		m.collectors[key] = state
	}
	return nil
}

func (m *Memory) CompleteHealthCheck(_ context.Context, completion domain.HealthCheckCompletion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	instance, exists := m.instances[completion.Job.InstanceID]
	if !exists {
		return ErrNotFound
	}
	key := collectorKey(completion.Job.InstanceID, healthStream(completion.Job.Stream))
	state := m.collectors[key]
	if state.leaseOwner != completion.Worker || !state.leaseUntil.After(time.Now().UTC()) {
		return ErrLeaseLost
	}
	state.leaseOwner = ""
	state.leaseUntil = time.Time{}
	if completion.Canceled {
		state.nextRun = completion.FinishedAt
	} else if instance.ConfigRevision != completion.Job.ExpectedConfigRevision {
		state.failureCount = 0
		state.lastErrorCode = ""
		state.nextRun = completion.FinishedAt
		state.latestRun = memoryRunSummary("not_modified", completion.StartedAt, completion.FinishedAt, 0, "stale_configuration")
	} else if completion.CollectorError != "" {
		state.failureCount++
		state.lastErrorCode = "collector_error"
		backoff := time.Minute * time.Duration(1<<min(state.failureCount-1, 6))
		state.nextRun = completion.FinishedAt.Add(backoff)
		state.latestRun = memoryRunSummary("failed", completion.StartedAt, completion.FinishedAt, 0, "collector_error")
	} else {
		state.failureCount = 0
		state.lastErrorCode = ""
		state.nextRun = completion.FinishedAt.Add(time.Duration(instance.CollectionIntervalS) * time.Second)
		finishedAt := nonZeroTime(completion.FinishedAt)
		state.lastSuccess = &finishedAt
		state.latestRun = memoryRunSummary("succeeded", completion.StartedAt, completion.FinishedAt, 1, "")
		applyProbe(&instance, completion.Probe)
		m.replaceCapabilitiesLocked(instance.ID, completion.Probe)
		m.instances[instance.ID] = cloneInstance(instance)
	}
	m.collectors[key] = state
	return nil
}

func (m *Memory) ListInstanceCapabilities(_ context.Context, instanceID string) ([]domain.InstanceCapability, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if instanceID != "" {
		if _, exists := m.instances[instanceID]; !exists {
			return nil, ErrNotFound
		}
	}
	result := make([]domain.InstanceCapability, 0)
	for id, values := range m.capabilities {
		if instanceID != "" && id != instanceID {
			continue
		}
		for _, capability := range values {
			result = append(result, capability)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].InstanceID == result[j].InstanceID {
			return result[i].ID < result[j].ID
		}
		return result[i].InstanceID < result[j].InstanceID
	})
	return result, nil
}

func (m *Memory) replaceCapabilitiesLocked(instanceID string, probe domain.ProbeResult) {
	records := domain.ProbeCapabilityRecords(probe)
	if len(records) == 0 {
		return
	}
	values := make(map[string]domain.InstanceCapability, len(records))
	for _, capability := range records {
		capability.InstanceID = instanceID
		values[capability.ID] = capability
	}
	m.capabilities[instanceID] = values
}

func applyProbe(instance *domain.Instance, probe domain.ProbeResult) {
	instance.Status = probe.Status
	instance.LatencyMS = probe.LatencyMS
	instance.Version = probe.Version
	instance.Capabilities = append([]string(nil), probe.Capabilities...)
	instance.LastSeenAt = &probe.CheckedAt
	instance.UpdatedAt = probe.CheckedAt
	if probe.Status == domain.HealthHealthy {
		instance.LastError = ""
	} else {
		instance.LastError = probe.Message
	}
}

func cloneInstance(instance domain.Instance) domain.Instance {
	instance.Capabilities = append([]string(nil), instance.Capabilities...)
	return instance
}

func cloneCredential(value domain.EncryptedCredential) domain.EncryptedCredential {
	value.Ciphertext = append([]byte(nil), value.Ciphertext...)
	value.DataNonce = append([]byte(nil), value.DataNonce...)
	value.WrappedKey = append([]byte(nil), value.WrappedKey...)
	value.WrapNonce = append([]byte(nil), value.WrapNonce...)
	return value
}

func statusOrder(status domain.HealthStatus) int {
	switch status {
	case domain.HealthDown:
		return 0
	case domain.HealthDegraded:
		return 1
	case domain.HealthUnknown:
		return 2
	case domain.HealthHealthy:
		return 3
	default:
		return 4
	}
}

func collectorKey(instanceID, stream string) string {
	return instanceID + "\x00" + healthStream(stream)
}

func splitCollectorKey(key string) (string, string) {
	parts := strings.SplitN(key, "\x00", 2)
	if len(parts) != 2 {
		return key, domain.CollectionStreamHealth
	}
	return parts[0], parts[1]
}

func (m *Memory) scheduleCollectorsLocked(instanceID string, nextRun time.Time) {
	found := false
	for key, state := range m.collectors {
		id, _ := splitCollectorKey(key)
		if id != instanceID {
			continue
		}
		state.nextRun = nextRun
		m.collectors[key] = state
		found = true
	}
	if !found {
		m.collectors[collectorKey(instanceID, domain.CollectionStreamHealth)] = memoryCollectorState{enabled: true, nextRun: nextRun}
	}
}

func memoryRunSummary(status string, startedAt, finishedAt time.Time, rowsWritten int, errorCode string) *domain.CollectionRunSummary {
	finishedAt = nonZeroTime(finishedAt)
	startedAt = probeTime(startedAt, finishedAt)
	return &domain.CollectionRunSummary{
		Status:      status,
		StartedAt:   startedAt,
		FinishedAt:  &finishedAt,
		DurationMS:  finishedAt.Sub(startedAt).Milliseconds(),
		RowsWritten: rowsWritten,
		ErrorCode:   errorCode,
	}
}
