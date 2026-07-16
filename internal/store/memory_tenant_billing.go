package store

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func (m *Memory) CreateManagementApproval(_ context.Context, approval domain.ManagementApproval) (domain.ManagementApproval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.approvals[approval.ID]; exists {
		return domain.ManagementApproval{}, ErrConflict
	}
	if _, exists := m.instances[approval.InstanceID]; !exists {
		return domain.ManagementApproval{}, ErrNotFound
	}
	if !m.resourceIDExistsLocked(approval.ResourceID) {
		return domain.ManagementApproval{}, ErrNotFound
	}
	for _, current := range m.approvals {
		if current.ResourceID == approval.ResourceID && current.FormID == approval.FormID && approvalOpen(current.Status) {
			return domain.ManagementApproval{}, ErrConflict
		}
	}
	approval.Status = domain.ManagementApprovalPending
	approval.Revision = 1
	approval.Values = cloneMap(approval.Values)
	approval.Preview = cloneManagementMutationPreview(approval.Preview)
	approval.Result = map[string]any{}
	approval.Timeline = []domain.ManagementApprovalEvent{}
	m.appendApprovalEventLocked(&approval, domain.ManagementApprovalRequested, approval.RequestedBy, "已提交审批", approval.RequestedAt, nil)
	m.approvals[approval.ID] = cloneManagementApproval(approval)
	return cloneManagementApproval(approval), nil
}

func (m *Memory) ListManagementApprovals(_ context.Context, filter domain.ManagementApprovalFilter) ([]domain.ManagementApproval, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	result := make([]domain.ManagementApproval, 0)
	for _, approval := range m.approvals {
		if filter.Status != "" && approval.Status != filter.Status {
			continue
		}
		if filter.InstanceID != "" && approval.InstanceID != filter.InstanceID {
			continue
		}
		result = append(result, m.decorateApprovalLocked(approval))
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].RequestedAt.After(result[j].RequestedAt)
	})
	if len(result) > limit {
		result = result[:limit]
	}
	return result, nil
}

func (m *Memory) GetManagementApproval(_ context.Context, id string) (domain.ManagementApproval, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	approval, exists := m.approvals[strings.TrimSpace(id)]
	if !exists {
		return domain.ManagementApproval{}, ErrNotFound
	}
	return m.decorateApprovalLocked(approval), nil
}

func (m *Memory) DecideManagementApproval(_ context.Context, id, decision, actor string, decidedAt time.Time) (domain.ManagementApproval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	approval, exists := m.approvals[strings.TrimSpace(id)]
	if !exists {
		return domain.ManagementApproval{}, ErrNotFound
	}
	if approval.Status != domain.ManagementApprovalPending {
		return domain.ManagementApproval{}, ErrConflict
	}
	if decision != domain.ManagementApprovalApproved && decision != domain.ManagementApprovalRejected {
		return domain.ManagementApproval{}, ErrConflict
	}
	decidedAt = nonZeroTime(decidedAt)
	approval.Status = decision
	approval.DecidedBy = strings.TrimSpace(actor)
	approval.DecidedAt = &decidedAt
	approval.Revision++
	message := "审批已通过"
	if decision == domain.ManagementApprovalRejected {
		message = "审批已拒绝"
	}
	m.appendApprovalEventLocked(&approval, decision, actor, message, decidedAt, nil)
	m.approvals[approval.ID] = cloneManagementApproval(approval)
	return m.decorateApprovalLocked(approval), nil
}

func (m *Memory) BeginManagementApprovalExecution(_ context.Context, id, actor string, startedAt time.Time) (domain.ManagementApproval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	approval, exists := m.approvals[strings.TrimSpace(id)]
	if !exists {
		return domain.ManagementApproval{}, ErrNotFound
	}
	if approval.Status != domain.ManagementApprovalApproved {
		return domain.ManagementApproval{}, ErrConflict
	}
	startedAt = nonZeroTime(startedAt)
	approval.Status = domain.ManagementApprovalExecuting
	approval.StartedAt = &startedAt
	approval.Revision++
	m.appendApprovalEventLocked(&approval, domain.ManagementApprovalExecuting, actor, "开始执行已批准变更", startedAt, nil)
	m.approvals[approval.ID] = cloneManagementApproval(approval)
	return m.decorateApprovalLocked(approval), nil
}

func (m *Memory) CompleteManagementApproval(_ context.Context, completion domain.ManagementApprovalCompletion) (domain.ManagementApproval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	approval, exists := m.approvals[strings.TrimSpace(completion.ID)]
	if !exists {
		return domain.ManagementApproval{}, ErrNotFound
	}
	if approval.Status != domain.ManagementApprovalExecuting || (completion.Status != domain.ManagementApprovalSucceeded && completion.Status != domain.ManagementApprovalFailed) {
		return domain.ManagementApproval{}, ErrConflict
	}
	completion.FinishedAt = nonZeroTime(completion.FinishedAt)
	approval.Status = completion.Status
	approval.Result = cloneMap(completion.Result)
	approval.ErrorCode = strings.TrimSpace(completion.ErrorCode)
	approval.ErrorMessage = strings.TrimSpace(completion.ErrorMessage)
	approval.FinishedAt = &completion.FinishedAt
	approval.Revision++
	message := "审批变更执行成功"
	if completion.Status == domain.ManagementApprovalFailed {
		message = "审批变更执行失败"
	}
	m.appendApprovalEventLocked(&approval, completion.Status, completion.Actor, message, completion.FinishedAt, map[string]any{"errorCode": approval.ErrorCode})
	m.approvals[approval.ID] = cloneManagementApproval(approval)
	return m.decorateApprovalLocked(approval), nil
}

func (m *Memory) ListTenantBudgets(_ context.Context, instanceID string) ([]domain.TenantBudget, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.TenantBudget, 0)
	for _, budget := range m.budgets {
		if instanceID == "" || budget.InstanceID == instanceID {
			result = append(result, budget)
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].InstanceID == result[j].InstanceID {
			return result[i].TenantExternalID < result[j].TenantExternalID
		}
		return result[i].InstanceID < result[j].InstanceID
	})
	return result, nil
}

func (m *Memory) UpsertTenantBudget(_ context.Context, budget domain.TenantBudget) (domain.TenantBudget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var resource *domain.ExternalResource
	for _, candidate := range m.resources {
		if candidate.ID == budget.ResourceID {
			copy := candidate
			resource = &copy
			break
		}
	}
	if resource == nil || resource.DeletedAt != nil || resource.Kind != "tenant_user" {
		return domain.TenantBudget{}, ErrNotFound
	}
	if (budget.InstanceID != "" && budget.InstanceID != resource.InstanceID) ||
		(budget.TenantExternalID != "" && budget.TenantExternalID != resource.ExternalID) {
		return domain.TenantBudget{}, ErrConflict
	}
	budget.InstanceID = resource.InstanceID
	budget.TenantExternalID = resource.ExternalID
	current, exists := m.budgets[budget.ResourceID]
	if exists {
		if current.Revision != budget.Revision {
			return domain.TenantBudget{}, ErrConflict
		}
		budget.Revision = current.Revision + 1
	} else {
		if budget.Revision != 0 {
			return domain.TenantBudget{}, ErrConflict
		}
		budget.Revision = 1
	}
	budget.UpdatedAt = nonZeroTime(budget.UpdatedAt)
	m.budgets[budget.ResourceID] = budget
	return budget, nil
}

func (m *Memory) ListTenantEconomicSignals(_ context.Context, filter domain.TenantOperationsFilter) ([]domain.TenantEconomicSignal, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.TenantEconomicSignal, 0)
	for _, observation := range m.requestObservations {
		if observation.TenantKey == "" || (filter.InstanceID != "" && observation.InstanceID != filter.InstanceID) || observation.OccurredAt.Before(filter.From) || !observation.OccurredAt.Before(filter.To) {
			continue
		}
		signal := domain.TenantEconomicSignal{
			InstanceID: observation.InstanceID, TenantExternalID: observation.TenantKey,
			CredentialID: observation.CredentialKey, Source: observation.Source,
			BucketStart: observation.OccurredAt, BucketEnd: observation.OccurredAt.Add(time.Nanosecond),
			Requests: 1, Currency: observation.Currency,
		}
		if observation.Outcome == domain.RequestOutcomeError {
			signal.Errors = 1
		}
		if observation.ChargeMicrounits != nil {
			signal.ChargeAvailable = true
			signal.ChargeMicrounits = *observation.ChargeMicrounits
		}
		if observation.CostMicrounits != nil {
			signal.CostAvailable = true
			signal.CostMicrounits = *observation.CostMicrounits
		}
		result = append(result, signal)
	}
	for _, bucket := range m.usage {
		if bucket.TenantKey == "" || (filter.InstanceID != "" && bucket.InstanceID != filter.InstanceID) || !bucket.BucketEnd.After(filter.From) || !bucket.BucketStart.Before(filter.To) {
			continue
		}
		signal := domain.TenantEconomicSignal{
			InstanceID: bucket.InstanceID, TenantExternalID: bucket.TenantKey,
			CredentialID: bucket.CredentialKey, Source: bucket.SourceStream,
			BucketStart: bucket.BucketStart, BucketEnd: bucket.BucketEnd,
			Requests: max(bucket.Requests, bucket.Attempts), Errors: bucket.Errors,
			ChargeMicrounits: bucket.ChargeMicrounits, CostMicrounits: bucket.CostMicrounits,
			ChargeAvailable: metricAvailable(bucket.AvailableMetrics, "charge_microunits"),
			CostAvailable:   metricAvailable(bucket.AvailableMetrics, "cost_microunits"),
			AggregateWindow: bucket.SourceStream == "tenant_margin_window", Currency: bucket.Currency,
		}
		result = append(result, signal)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].BucketStart.Before(result[j].BucketStart) })
	return result, nil
}

func (m *Memory) resourceIDExistsLocked(id string) bool {
	for _, resource := range m.resources {
		if resource.ID == id {
			return true
		}
	}
	return false
}

func (m *Memory) appendApprovalEventLocked(approval *domain.ManagementApproval, eventType, actor, message string, occurredAt time.Time, details map[string]any) {
	m.timelineSequence++
	approval.Timeline = append(approval.Timeline, domain.ManagementApprovalEvent{
		ID: m.timelineSequence, ApprovalID: approval.ID, Type: eventType,
		Actor: strings.TrimSpace(actor), Message: message, Details: cloneMap(details), OccurredAt: nonZeroTime(occurredAt),
	})
}

func (m *Memory) decorateApprovalLocked(approval domain.ManagementApproval) domain.ManagementApproval {
	if instance, exists := m.instances[approval.InstanceID]; exists {
		approval.InstanceName = instance.Name
		approval.Platform = instance.Kind
	}
	return cloneManagementApproval(approval)
}

func cloneManagementApproval(value domain.ManagementApproval) domain.ManagementApproval {
	value.Values = cloneMap(value.Values)
	value.Preview = cloneManagementMutationPreview(value.Preview)
	value.Result = cloneMap(value.Result)
	value.Timeline = append([]domain.ManagementApprovalEvent(nil), value.Timeline...)
	for index := range value.Timeline {
		value.Timeline[index].Details = cloneMap(value.Timeline[index].Details)
	}
	return value
}

func cloneManagementMutationPreview(value domain.ManagementMutationPreview) domain.ManagementMutationPreview {
	value.ChangedFields = append([]string(nil), value.ChangedFields...)
	value.Before = cloneMap(value.Before)
	value.After = cloneMap(value.After)
	value.Impact = cloneMap(value.Impact)
	value.Warnings = append([]string(nil), value.Warnings...)
	return value
}

func approvalOpen(status string) bool {
	return status == domain.ManagementApprovalPending || status == domain.ManagementApprovalApproved || status == domain.ManagementApprovalExecuting
}

func metricAvailable(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
