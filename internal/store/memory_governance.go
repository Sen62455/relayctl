package store

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func (m *Memory) seedGovernance(now time.Time) {
	binding := domain.RunbookBinding{
		ID: "00000000-0000-4000-9000-000000001701", Name: "Sub2API 账号不可调度恢复",
		AlertRuleType: domain.AlertRuleResourceUnavailable, Platform: domain.PlatformSub2API,
		ResourceKind: "account", ActionID: "recover_state",
		Steps:           []domain.RunbookStep{{Order: 1, Label: "刷新账号运行态", Action: "recover_state"}, {Order: 2, Label: "失败后通知人工", Action: "notify_on_failure"}},
		NotifyOnFailure: true, Enabled: true, Revision: 1,
		CreatedBy: "system", UpdatedBy: "system", CreatedAt: now, UpdatedAt: now,
	}
	m.runbookBindings[binding.ID] = binding
}

func (m *Memory) CaptureConfigSnapshots(_ context.Context, instanceID, source string, at time.Time) ([]domain.ConfigSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	at = nonZeroTime(at)
	source = strings.TrimSpace(source)
	if source == "" {
		source = "collection"
	}
	instances := make([]domain.Instance, 0)
	if instanceID != "" {
		instance, exists := m.instances[instanceID]
		if !exists {
			return nil, ErrNotFound
		}
		instances = append(instances, instance)
	} else {
		for _, instance := range m.instances {
			instances = append(instances, instance)
		}
	}
	created := make([]domain.ConfigSnapshot, 0)
	for _, instance := range instances {
		for _, resource := range m.resources {
			if resource.InstanceID != instance.ID {
				continue
			}
			for _, target := range configTargetsForResource(instance, resource) {
				checksum := governanceChecksum(target.Values)
				var previous domain.ConfigSnapshot
				for _, snapshot := range m.configSnapshots {
					if snapshot.ResourceID == target.ResourceID && snapshot.FormID == target.FormID &&
						(previous.ID == "" || snapshot.ObservedAt.After(previous.ObservedAt)) {
						previous = snapshot
					}
				}
				if previous.ID != "" && previous.Checksum == checksum && at.Sub(previous.ObservedAt) < unchangedConfigSnapshotInterval {
					continue
				}
				snapshot := domain.ConfigSnapshot{
					ID: memoryGovernanceID("snapshot", len(m.configSnapshots)+1), InstanceID: instance.ID,
					InstanceName: instance.Name, Platform: instance.Kind, ResourceID: resource.ID,
					ResourceName: target.ResourceName, ResourceKind: target.ResourceKind, FormID: target.FormID,
					Source: source, Values: target.Values, Checksum: checksum,
					FieldCoverage: target.FieldCoverage, MissingFields: target.MissingFields, ObservedAt: at, CreatedAt: at,
				}
				m.configSnapshots[snapshot.ID] = cloneConfigSnapshot(snapshot)
				if previous.ID != "" {
					diffs := buildConfigDiffs(snapshot, previous)
					for index := range diffs {
						m.governanceEventSequence++
						diffs[index].ID = m.governanceEventSequence
					}
					m.configDiffs[snapshot.ID] = diffs
				}
				created = append(created, cloneConfigSnapshot(snapshot))
			}
		}
	}
	return created, nil
}

func (m *Memory) ListConfigSnapshots(_ context.Context, filter domain.ConfigSnapshotFilter) ([]domain.ConfigSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.ConfigSnapshot, 0)
	for _, value := range m.configSnapshots {
		if filter.InstanceID != "" && value.InstanceID != filter.InstanceID || filter.ResourceID != "" && value.ResourceID != filter.ResourceID || filter.FormID != "" && value.FormID != filter.FormID {
			continue
		}
		result = append(result, cloneConfigSnapshot(value))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ObservedAt.After(result[j].ObservedAt) })
	return governanceLimit(result, filter.Limit), nil
}

func (m *Memory) ListConfigSnapshotDiffs(_ context.Context, snapshotID string) ([]domain.ConfigSnapshotDiff, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, exists := m.configSnapshots[snapshotID]; !exists {
		return nil, ErrNotFound
	}
	return append([]domain.ConfigSnapshotDiff(nil), m.configDiffs[snapshotID]...), nil
}

func (m *Memory) ListDesiredStateTemplates(_ context.Context) ([]domain.DesiredStateTemplate, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.DesiredStateTemplate, 0, len(m.desiredTemplates))
	for _, value := range m.desiredTemplates {
		result = append(result, m.decorateDesiredTemplateLocked(value))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

func (m *Memory) GetDesiredStateTemplate(_ context.Context, id string) (domain.DesiredStateTemplate, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	value, exists := m.desiredTemplates[strings.TrimSpace(id)]
	if !exists {
		return domain.DesiredStateTemplate{}, ErrNotFound
	}
	return m.decorateDesiredTemplateLocked(value), nil
}

func (m *Memory) CreateDesiredStateTemplate(_ context.Context, value domain.DesiredStateTemplate) (domain.DesiredStateTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.desiredTemplates[value.ID]; exists {
		return domain.DesiredStateTemplate{}, ErrConflict
	}
	value.Revision = 1
	m.desiredTemplates[value.ID] = cloneDesiredStateTemplate(value)
	return m.decorateDesiredTemplateLocked(value), nil
}

func (m *Memory) UpdateDesiredStateTemplate(_ context.Context, value domain.DesiredStateTemplate) (domain.DesiredStateTemplate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, exists := m.desiredTemplates[value.ID]
	if !exists {
		return domain.DesiredStateTemplate{}, ErrNotFound
	}
	if current.Revision != value.Revision {
		return domain.DesiredStateTemplate{}, ErrConflict
	}
	value.CreatedAt, value.CreatedBy, value.Revision = current.CreatedAt, current.CreatedBy, current.Revision+1
	m.desiredTemplates[value.ID] = cloneDesiredStateTemplate(value)
	return m.decorateDesiredTemplateLocked(value), nil
}

func (m *Memory) DeleteDesiredStateTemplate(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.desiredTemplates[id]; !exists {
		return ErrNotFound
	}
	delete(m.desiredTemplates, id)
	for driftID, drift := range m.configDrifts {
		if drift.TemplateID == id {
			for suggestionID, suggestion := range m.automationSuggestions {
				if suggestion.SourceType == "config_drift" && suggestion.SourceID == drift.ID && (suggestion.Status == domain.GovernanceSuggestionSuggested || suggestion.Status == domain.GovernanceSuggestionDismissed) {
					suggestion.Status, suggestion.UpdatedAt = domain.GovernanceSuggestionExpired, time.Now().UTC()
					m.automationSuggestions[suggestionID] = suggestion
				}
			}
			delete(m.configDrifts, driftID)
		}
	}
	return nil
}

func (m *Memory) ReconcileConfigDrifts(_ context.Context, templateID string, at time.Time) ([]domain.ConfigDrift, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	at = nonZeroTime(at)
	evaluated := map[string]bool{}
	openKeys := map[string]bool{}
	activeResources := make(map[string]bool, len(m.resources))
	for _, resource := range m.resources {
		if resource.DeletedAt == nil {
			activeResources[resource.ID] = true
		}
	}
	for _, template := range m.desiredTemplates {
		if templateID != "" && template.ID != templateID {
			continue
		}
		evaluated[template.ID] = true
		if !template.Enabled {
			continue
		}
		latest := map[string]domain.ConfigSnapshot{}
		for _, snapshot := range m.configSnapshots {
			if !activeResources[snapshot.ResourceID] || snapshot.Platform != template.Platform || snapshot.ResourceKind != template.ResourceKind || snapshot.FormID != template.FormID || template.InstanceID != "" && snapshot.InstanceID != template.InstanceID {
				continue
			}
			key := snapshot.ResourceID + "\x00" + snapshot.FormID
			if current, exists := latest[key]; !exists || snapshot.ObservedAt.After(current.ObservedAt) {
				latest[key] = snapshot
			}
		}
		for _, snapshot := range latest {
			for field, expected := range template.DesiredValues {
				actual, exists := snapshot.Values[field]
				if exists && governanceValueEqual(actual, expected) {
					continue
				}
				key := template.ID + "\x00" + snapshot.ResourceID + "\x00" + field
				openKeys[key] = true
				var drift domain.ConfigDrift
				for _, candidate := range m.configDrifts {
					if candidate.TemplateID == template.ID && candidate.ResourceID == snapshot.ResourceID && candidate.FieldPath == field {
						drift = candidate
						break
					}
				}
				if drift.ID == "" {
					drift.ID = memoryGovernanceID("drift", len(m.configDrifts)+1)
					drift.FirstDetectedAt = at
				}
				drift.TemplateID, drift.TemplateName, drift.SnapshotID = template.ID, template.Name, snapshot.ID
				drift.InstanceID, drift.InstanceName, drift.Platform = snapshot.InstanceID, snapshot.InstanceName, snapshot.Platform
				drift.ResourceID, drift.ResourceName, drift.ResourceKind = snapshot.ResourceID, snapshot.ResourceName, snapshot.ResourceKind
				drift.FormID, drift.FieldPath, drift.Severity, drift.Status = snapshot.FormID, field, template.Severity, "open"
				drift.ExpectedValue, drift.ActualValue = expected, actual
				drift.LastDetectedAt, drift.ResolvedAt, drift.UpdatedAt = at, nil, at
				m.configDrifts[drift.ID] = drift
				m.upsertAutomationSuggestionLocked(domain.AutomationSuggestion{
					ID: memoryGovernanceID("suggestion", len(m.automationSuggestions)+1), SourceType: "config_drift", SourceID: drift.ID,
					InstanceID: snapshot.InstanceID, InstanceName: snapshot.InstanceName, Platform: snapshot.Platform,
					ResourceID: snapshot.ResourceID, ResourceName: snapshot.ResourceName, ResourceKind: snapshot.ResourceKind,
					ActionType: "resource_form", FormID: snapshot.FormID, Title: "修复配置漂移：" + snapshot.ResourceName,
					Reason: "字段 " + field + " 与期望状态不一致", ProposedValues: cloneMap(template.DesiredValues),
					Confidence: "exact", Status: domain.GovernanceSuggestionSuggested, CreatedAt: at, UpdatedAt: at,
				})
			}
		}
	}
	for id, drift := range m.configDrifts {
		if !evaluated[drift.TemplateID] || openKeys[drift.TemplateID+"\x00"+drift.ResourceID+"\x00"+drift.FieldPath] || drift.Status != "open" {
			continue
		}
		drift.Status, drift.ResolvedAt, drift.UpdatedAt = "resolved", &at, at
		m.configDrifts[id] = drift
	}
	m.expireResolvedDriftSuggestionsLocked(at)
	return m.listConfigDriftsLocked(domain.ConfigDriftFilter{TemplateID: templateID, Limit: 500}), nil
}

func (m *Memory) ListConfigDrifts(_ context.Context, filter domain.ConfigDriftFilter) ([]domain.ConfigDrift, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.listConfigDriftsLocked(filter), nil
}

func (m *Memory) GetGovernanceSummary(_ context.Context, since time.Time) (domain.GovernanceSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var result domain.GovernanceSummary
	for _, snapshot := range m.configSnapshots {
		if !snapshot.ObservedAt.Before(since) {
			result.Snapshots24H++
		}
	}
	for _, drift := range m.configDrifts {
		if drift.Status == "open" {
			result.OpenDrifts++
			if drift.Severity == domain.AlertSeverityCritical {
				result.CriticalDrifts++
			}
		}
	}
	for _, suggestion := range m.automationSuggestions {
		if suggestion.Status == domain.GovernanceSuggestionSuggested {
			result.Suggestions++
		}
	}
	for _, change := range m.governanceChanges {
		switch change.Status {
		case domain.GovernanceChangePendingApproval:
			result.PendingApprovals++
		case domain.GovernanceChangeApproved, domain.GovernanceChangeScheduled:
			result.ScheduledChanges++
		case domain.GovernanceChangeFailed, domain.GovernanceChangeRollbackFailed:
			result.FailedChanges++
		}
	}
	return result, nil
}

func (m *Memory) listConfigDriftsLocked(filter domain.ConfigDriftFilter) []domain.ConfigDrift {
	result := make([]domain.ConfigDrift, 0)
	for _, value := range m.configDrifts {
		if filter.Status != "" && value.Status != filter.Status || filter.Severity != "" && value.Severity != filter.Severity || filter.InstanceID != "" && value.InstanceID != filter.InstanceID || filter.TemplateID != "" && value.TemplateID != filter.TemplateID {
			continue
		}
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].LastDetectedAt.After(result[j].LastDetectedAt) })
	return governanceLimit(result, filter.Limit)
}

func (m *Memory) ListMaintenanceWindows(_ context.Context) ([]domain.MaintenanceWindow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.MaintenanceWindow, 0, len(m.maintenanceWindows))
	for _, value := range m.maintenanceWindows {
		result = append(result, m.decorateWindowLocked(value))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

func (m *Memory) GetMaintenanceWindow(_ context.Context, id string) (domain.MaintenanceWindow, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	value, exists := m.maintenanceWindows[id]
	if !exists {
		return domain.MaintenanceWindow{}, ErrNotFound
	}
	return m.decorateWindowLocked(value), nil
}

func (m *Memory) CreateMaintenanceWindow(_ context.Context, value domain.MaintenanceWindow) (domain.MaintenanceWindow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.maintenanceWindows[value.ID]; exists {
		return domain.MaintenanceWindow{}, ErrConflict
	}
	value.Revision = 1
	value.Weekdays = append([]int(nil), value.Weekdays...)
	m.maintenanceWindows[value.ID] = value
	return m.decorateWindowLocked(value), nil
}

func (m *Memory) UpdateMaintenanceWindow(_ context.Context, value domain.MaintenanceWindow) (domain.MaintenanceWindow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, exists := m.maintenanceWindows[value.ID]
	if !exists {
		return domain.MaintenanceWindow{}, ErrNotFound
	}
	if current.Revision != value.Revision {
		return domain.MaintenanceWindow{}, ErrConflict
	}
	value.CreatedAt, value.CreatedBy, value.Revision = current.CreatedAt, current.CreatedBy, current.Revision+1
	value.Weekdays = append([]int(nil), value.Weekdays...)
	m.maintenanceWindows[value.ID] = value
	return m.decorateWindowLocked(value), nil
}

func (m *Memory) DeleteMaintenanceWindow(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.maintenanceWindows[id]; !exists {
		return ErrNotFound
	}
	delete(m.maintenanceWindows, id)
	return nil
}

func (m *Memory) ListRunbookBindings(_ context.Context) ([]domain.RunbookBinding, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.RunbookBinding, 0, len(m.runbookBindings))
	for _, value := range m.runbookBindings {
		value.Steps = append([]domain.RunbookStep(nil), value.Steps...)
		result = append(result, value)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

func (m *Memory) CreateRunbookBinding(_ context.Context, value domain.RunbookBinding) (domain.RunbookBinding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.runbookBindings[value.ID]; exists {
		return domain.RunbookBinding{}, ErrConflict
	}
	value.Revision = 1
	value.Steps = append([]domain.RunbookStep(nil), value.Steps...)
	m.runbookBindings[value.ID] = value
	return value, nil
}

func (m *Memory) UpdateRunbookBinding(_ context.Context, value domain.RunbookBinding) (domain.RunbookBinding, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, exists := m.runbookBindings[value.ID]
	if !exists {
		return domain.RunbookBinding{}, ErrNotFound
	}
	if current.Revision != value.Revision {
		return domain.RunbookBinding{}, ErrConflict
	}
	value.CreatedAt, value.CreatedBy, value.Revision = current.CreatedAt, current.CreatedBy, current.Revision+1
	value.Steps = append([]domain.RunbookStep(nil), value.Steps...)
	m.runbookBindings[value.ID] = value
	return value, nil
}

func (m *Memory) DeleteRunbookBinding(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.runbookBindings[id]; !exists {
		return ErrNotFound
	}
	delete(m.runbookBindings, id)
	return nil
}

func (m *Memory) UpsertAutomationSuggestion(_ context.Context, value domain.AutomationSuggestion) (domain.AutomationSuggestion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.upsertAutomationSuggestionLocked(value), nil
}

func (m *Memory) upsertAutomationSuggestionLocked(value domain.AutomationSuggestion) domain.AutomationSuggestion {
	value = m.decorateAutomationSuggestionLocked(value)
	for id, current := range m.automationSuggestions {
		if current.SourceType == value.SourceType && current.SourceID == value.SourceID && current.ResourceID == value.ResourceID && current.ActionType == value.ActionType && current.FormID == value.FormID && current.ActionID == value.ActionID {
			status, changeID := current.Status, current.ChangeID
			reactivate := current.Status == domain.GovernanceSuggestionExpired
			if current.Status == domain.GovernanceSuggestionSubmitted {
				change, exists := m.governanceChanges[current.ChangeID]
				reactivate = exists && governanceChangeAllowsResuggestion(change.Status)
			}
			if reactivate && value.Status == domain.GovernanceSuggestionSuggested {
				status, changeID = domain.GovernanceSuggestionSuggested, ""
			}
			value.ID, value.CreatedAt, value.Status, value.ChangeID = id, current.CreatedAt, status, changeID
			m.automationSuggestions[id] = cloneAutomationSuggestion(value)
			return cloneAutomationSuggestion(value)
		}
	}
	m.automationSuggestions[value.ID] = cloneAutomationSuggestion(value)
	return cloneAutomationSuggestion(value)
}

func (m *Memory) ListAutomationSuggestions(_ context.Context, filter domain.AutomationSuggestionFilter) ([]domain.AutomationSuggestion, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.AutomationSuggestion, 0)
	for _, value := range m.automationSuggestions {
		if filter.Status != "" && value.Status != filter.Status || filter.SourceType != "" && value.SourceType != filter.SourceType || filter.InstanceID != "" && value.InstanceID != filter.InstanceID {
			continue
		}
		result = append(result, m.decorateAutomationSuggestionLocked(value))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].UpdatedAt.After(result[j].UpdatedAt) })
	return governanceLimit(result, filter.Limit), nil
}

func (m *Memory) GetAutomationSuggestion(_ context.Context, id string) (domain.AutomationSuggestion, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	value, exists := m.automationSuggestions[id]
	if !exists {
		return domain.AutomationSuggestion{}, ErrNotFound
	}
	return m.decorateAutomationSuggestionLocked(value), nil
}

func (m *Memory) UpdateAutomationSuggestionStatus(_ context.Context, id, status, changeID string, at time.Time) (domain.AutomationSuggestion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, exists := m.automationSuggestions[id]
	if !exists {
		return domain.AutomationSuggestion{}, ErrNotFound
	}
	if value.Status != domain.GovernanceSuggestionSuggested || status != domain.GovernanceSuggestionDismissed && status != domain.GovernanceSuggestionSubmitted {
		return domain.AutomationSuggestion{}, ErrConflict
	}
	value.Status, value.ChangeID, value.UpdatedAt = status, changeID, nonZeroTime(at)
	m.automationSuggestions[id] = value
	return cloneAutomationSuggestion(value), nil
}

func (m *Memory) ExpireAutomationSuggestions(_ context.Context, sourceType, sourceID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, value := range m.automationSuggestions {
		if value.SourceType == sourceType && value.SourceID == sourceID && value.Status == domain.GovernanceSuggestionSuggested {
			value.Status, value.UpdatedAt = domain.GovernanceSuggestionExpired, nonZeroTime(at)
			m.automationSuggestions[id] = value
		}
	}
	return nil
}

func (m *Memory) CreateGovernanceChange(_ context.Context, value domain.GovernanceChange) (domain.GovernanceChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.governanceChanges[value.ID]; exists {
		return domain.GovernanceChange{}, ErrConflict
	}
	if _, exists := m.findResourceByIDLocked(value.ResourceID); !exists {
		return domain.GovernanceChange{}, ErrNotFound
	}
	for _, current := range m.governanceChanges {
		if value.SuggestionID != "" && current.SuggestionID == value.SuggestionID && governanceChangeIsActive(current.Status) {
			return domain.GovernanceChange{}, ErrConflict
		}
	}
	value.Status, value.Revision = domain.GovernanceChangePendingApproval, 1
	m.appendGovernanceEventLocked(&value, "requested", value.RequestedBy, "自动化建议已提交审批", nil, value.RequestedAt)
	m.governanceChanges[value.ID] = cloneGovernanceChange(value)
	if suggestion, exists := m.automationSuggestions[value.SuggestionID]; exists {
		suggestion.Status, suggestion.ChangeID, suggestion.UpdatedAt = domain.GovernanceSuggestionSubmitted, value.ID, value.UpdatedAt
		m.automationSuggestions[suggestion.ID] = suggestion
	}
	return m.decorateGovernanceChangeLocked(value), nil
}

func (m *Memory) ListGovernanceChanges(_ context.Context, filter domain.GovernanceChangeFilter) ([]domain.GovernanceChange, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]domain.GovernanceChange, 0)
	for _, value := range m.governanceChanges {
		if filter.Status != "" && value.Status != filter.Status || filter.InstanceID != "" && value.InstanceID != filter.InstanceID {
			continue
		}
		result = append(result, m.decorateGovernanceChangeLocked(value))
	}
	sort.Slice(result, func(i, j int) bool { return result[i].RequestedAt.After(result[j].RequestedAt) })
	return governanceLimit(result, filter.Limit), nil
}

func (m *Memory) GetGovernanceChange(_ context.Context, id string) (domain.GovernanceChange, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	value, exists := m.governanceChanges[id]
	if !exists {
		return domain.GovernanceChange{}, ErrNotFound
	}
	return m.decorateGovernanceChangeLocked(value), nil
}

func (m *Memory) DecideGovernanceChange(_ context.Context, id, decision, actor string, scheduledFor *time.Time, at time.Time) (domain.GovernanceChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, exists := m.governanceChanges[id]
	if !exists {
		return domain.GovernanceChange{}, ErrNotFound
	}
	if value.Status != domain.GovernanceChangePendingApproval {
		return domain.GovernanceChange{}, ErrConflict
	}
	at = nonZeroTime(at)
	value.DecidedAt, value.Revision, value.UpdatedAt = &at, value.Revision+1, at
	if decision == domain.GovernanceChangeRejected {
		value.Status, value.RejectedBy = decision, actor
		m.appendGovernanceEventLocked(&value, "rejected", actor, "治理变更已拒绝", nil, at)
	} else if decision == domain.GovernanceChangeApproved {
		value.Status, value.ApprovedBy = decision, actor
		if scheduledFor != nil {
			value.ScheduledFor = scheduledFor
		}
		if value.ScheduledFor != nil && value.ScheduledFor.After(at) {
			value.Status = domain.GovernanceChangeScheduled
		}
		m.appendGovernanceEventLocked(&value, "approved", actor, "治理变更已批准，等待执行窗口", map[string]any{"scheduledFor": value.ScheduledFor}, at)
	} else {
		return domain.GovernanceChange{}, ErrConflict
	}
	m.governanceChanges[id] = cloneGovernanceChange(value)
	return m.decorateGovernanceChangeLocked(value), nil
}

func (m *Memory) ClaimGovernanceChange(_ context.Context, worker string, lease time.Duration, at time.Time) (domain.GovernanceChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	at = nonZeroTime(at)
	ids := make([]string, 0)
	for id, value := range m.governanceChanges {
		if value.Status != domain.GovernanceChangeApproved && value.Status != domain.GovernanceChangeScheduled && value.Status != domain.GovernanceChangeRollbackPending && value.Status != domain.GovernanceChangeExecuting || value.ScheduledFor != nil && value.ScheduledFor.After(at) || value.LeaseUntil != nil && value.LeaseUntil.After(at) {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return domain.GovernanceChange{}, ErrNotFound
	}
	sort.Slice(ids, func(i, j int) bool {
		return m.governanceChanges[ids[i]].RequestedAt.Before(m.governanceChanges[ids[j]].RequestedAt)
	})
	value := m.governanceChanges[ids[0]]
	mode := value.Status
	until := at.Add(lease)
	value.LeaseOwner, value.LeaseUntil, value.UpdatedAt = worker, &until, at
	if mode != domain.GovernanceChangeRollbackPending {
		value.Status = domain.GovernanceChangeExecuting
		if value.StartedAt == nil {
			value.StartedAt = &at
		}
	}
	value.Revision++
	m.appendGovernanceEventLocked(&value, "executing", "system", "治理 worker 已领取任务", map[string]any{"mode": mode}, at)
	m.governanceChanges[value.ID] = cloneGovernanceChange(value)
	claimed := m.decorateGovernanceChangeLocked(value)
	claimed.ClaimMode = mode
	if mode == domain.GovernanceChangeRollbackPending {
		claimed.Status = mode
	}
	return claimed, nil
}

func (m *Memory) DeferGovernanceChange(_ context.Context, id, worker string, next time.Time, reason string, at time.Time) (domain.GovernanceChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, exists := m.governanceChanges[id]
	if !exists {
		return domain.GovernanceChange{}, ErrNotFound
	}
	if value.LeaseOwner != worker {
		return domain.GovernanceChange{}, ErrLeaseLost
	}
	value.Status, value.ScheduledFor, value.LeaseOwner, value.LeaseUntil = domain.GovernanceChangeScheduled, &next, "", nil
	value.Revision, value.UpdatedAt = value.Revision+1, at
	m.appendGovernanceEventLocked(&value, "deferred", "system", reason, map[string]any{"scheduledFor": next}, at)
	m.governanceChanges[id] = cloneGovernanceChange(value)
	return m.decorateGovernanceChangeLocked(value), nil
}

func (m *Memory) CompleteGovernanceChange(_ context.Context, completion domain.GovernanceChangeCompletion) (domain.GovernanceChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	value, exists := m.governanceChanges[completion.ID]
	if !exists {
		return domain.GovernanceChange{}, ErrNotFound
	}
	if value.LeaseOwner != completion.Worker {
		return domain.GovernanceChange{}, ErrLeaseLost
	}
	value.Status, value.Result = completion.Status, cloneMap(completion.Result)
	value.ErrorCode, value.ErrorMessage = completion.ErrorCode, completion.ErrorMessage
	value.LeaseOwner, value.LeaseUntil, value.Revision, value.UpdatedAt = "", nil, value.Revision+1, completion.FinishedAt
	if completion.Status != domain.GovernanceChangeRollbackPending {
		value.FinishedAt = &completion.FinishedAt
	}
	m.appendGovernanceEventLocked(&value, completion.Status, completion.Actor, governanceCompletionMessage(completion.Status), map[string]any{"errorCode": completion.ErrorCode}, completion.FinishedAt)
	m.governanceChanges[value.ID] = cloneGovernanceChange(value)
	return m.decorateGovernanceChangeLocked(value), nil
}

func (m *Memory) QueueRunbookFailureNotification(_ context.Context, incidentID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if incidentID == "" {
		return nil
	}
	if _, exists := m.incidents[incidentID]; !exists {
		return ErrNotFound
	}
	for _, channel := range m.channels {
		if !channel.Enabled || channel.DeletedAt != nil {
			continue
		}
		id := memoryGovernanceID("delivery", len(m.deliveries)+1)
		m.deliveries[id] = domain.NotificationDelivery{ID: id, IncidentID: incidentID, ChannelID: channel.ID, ChannelName: channel.Name, ChannelType: channel.Type, EventType: "automation_failed", Status: "pending", NextAttemptAt: at, CreatedAt: at, UpdatedAt: at}
	}
	return nil
}

func (m *Memory) decorateDesiredTemplateLocked(value domain.DesiredStateTemplate) domain.DesiredStateTemplate {
	if instance, exists := m.instances[value.InstanceID]; exists {
		value.InstanceName = instance.Name
	}
	return cloneDesiredStateTemplate(value)
}

func (m *Memory) decorateWindowLocked(value domain.MaintenanceWindow) domain.MaintenanceWindow {
	if instance, exists := m.instances[value.InstanceID]; exists {
		value.InstanceName = instance.Name
	}
	value.Weekdays = append([]int(nil), value.Weekdays...)
	return value
}

func (m *Memory) decorateGovernanceChangeLocked(value domain.GovernanceChange) domain.GovernanceChange {
	if instance, exists := m.instances[value.InstanceID]; exists {
		value.InstanceName, value.Platform = instance.Name, instance.Kind
	}
	if resource, exists := m.findResourceByIDLocked(value.ResourceID); exists {
		value.ResourceName, value.ResourceKind = resource.DisplayName, resource.Kind
	}
	return cloneGovernanceChange(value)
}

func (m *Memory) decorateAutomationSuggestionLocked(value domain.AutomationSuggestion) domain.AutomationSuggestion {
	if instance, exists := m.instances[value.InstanceID]; exists {
		value.InstanceName, value.Platform = instance.Name, instance.Kind
	}
	if resource, exists := m.findResourceByIDLocked(value.ResourceID); exists {
		value.ResourceName, value.ResourceKind = resource.DisplayName, resource.Kind
	}
	return cloneAutomationSuggestion(value)
}

func (m *Memory) appendGovernanceEventLocked(value *domain.GovernanceChange, eventType, actor, message string, details map[string]any, at time.Time) {
	m.governanceEventSequence++
	value.Timeline = append(value.Timeline, domain.GovernanceChangeEvent{ID: m.governanceEventSequence, ChangeID: value.ID, Type: eventType, Actor: actor, Message: message, Details: cloneMap(details), OccurredAt: nonZeroTime(at)})
}

func (m *Memory) expireResolvedDriftSuggestionsLocked(at time.Time) {
	resolved := make(map[string]bool)
	for _, drift := range m.configDrifts {
		if drift.Status == "resolved" {
			resolved[drift.ID] = true
		}
	}
	for id, suggestion := range m.automationSuggestions {
		if suggestion.SourceType != "config_drift" || !resolved[suggestion.SourceID] {
			continue
		}
		expire := suggestion.Status == domain.GovernanceSuggestionSuggested || suggestion.Status == domain.GovernanceSuggestionDismissed
		if suggestion.Status == domain.GovernanceSuggestionSubmitted {
			change, exists := m.governanceChanges[suggestion.ChangeID]
			expire = exists && governanceChangeIsTerminal(change.Status)
		}
		if expire {
			suggestion.Status, suggestion.UpdatedAt = domain.GovernanceSuggestionExpired, at
			m.automationSuggestions[id] = suggestion
		}
	}
}

func governanceCompletionMessage(status string) string {
	switch status {
	case domain.GovernanceChangeSucceeded:
		return "治理变更执行成功"
	case domain.GovernanceChangeRollbackPending:
		return "执行失败，已进入自动回滚队列"
	case domain.GovernanceChangeRolledBack:
		return "治理变更已自动回滚"
	case domain.GovernanceChangeRollbackFailed:
		return "自动回滚失败，需要人工处理"
	default:
		return "治理变更执行失败"
	}
}

func memoryGovernanceID(kind string, sequence int) string {
	return strings.ToLower(kind) + "-" + time.Unix(int64(sequence), 0).UTC().Format("20060102T150405.000000000")
}

func governanceLimit[T any](values []T, limit int) []T {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if len(values) > limit {
		return values[:limit]
	}
	return values
}
