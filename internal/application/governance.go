package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
	"github.com/Sen62455/relayctl/internal/store"
)

const (
	governanceChangeLease        = 60 * time.Second
	governanceWorkerPollInterval = time.Second
	governanceMaxScheduleHorizon = 366 * 24 * time.Hour
)

type DesiredStateTemplateInput struct {
	Name          string              `json:"name"`
	Platform      domain.PlatformKind `json:"platform"`
	InstanceID    string              `json:"instanceId,omitempty"`
	ResourceKind  string              `json:"resourceKind"`
	FormID        string              `json:"formId"`
	DesiredValues map[string]any      `json:"desiredValues"`
	Severity      string              `json:"severity"`
	Enabled       *bool               `json:"enabled,omitempty"`
	Revision      int64               `json:"revision,omitempty"`
}

type MaintenanceWindowInput struct {
	Name            string `json:"name"`
	InstanceID      string `json:"instanceId,omitempty"`
	Timezone        string `json:"timezone"`
	Weekdays        []int  `json:"weekdays"`
	StartMinute     int    `json:"startMinute"`
	DurationMinutes int    `json:"durationMinutes"`
	Enabled         *bool  `json:"enabled,omitempty"`
	Revision        int64  `json:"revision,omitempty"`
}

type RunbookBindingInput struct {
	Name            string              `json:"name"`
	AlertRuleType   string              `json:"alertRuleType"`
	Platform        domain.PlatformKind `json:"platform"`
	ResourceKind    string              `json:"resourceKind"`
	ActionID        string              `json:"actionId"`
	NotifyOnFailure *bool               `json:"notifyOnFailure,omitempty"`
	Enabled         *bool               `json:"enabled,omitempty"`
	Revision        int64               `json:"revision,omitempty"`
}

type SubmitAutomationSuggestionInput struct {
	ScheduledFor        *time.Time `json:"scheduledFor,omitempty"`
	MaintenanceWindowID string     `json:"maintenanceWindowId,omitempty"`
	AutoRollback        bool       `json:"autoRollback"`
}

func (s *Service) GovernanceOverview(ctx context.Context) (domain.GovernanceOverview, error) {
	result := domain.GovernanceOverview{GeneratedAt: s.now()}
	var err error
	if result.Summary, err = s.store.GetGovernanceSummary(ctx, result.GeneratedAt.Add(-24*time.Hour)); err != nil {
		return domain.GovernanceOverview{}, err
	}
	if result.Snapshots, err = s.store.ListConfigSnapshots(ctx, domain.ConfigSnapshotFilter{Limit: 20}); err != nil {
		return domain.GovernanceOverview{}, err
	}
	if result.Drifts, err = s.store.ListConfigDrifts(ctx, domain.ConfigDriftFilter{Limit: 100}); err != nil {
		return domain.GovernanceOverview{}, err
	}
	if result.Templates, err = s.store.ListDesiredStateTemplates(ctx); err != nil {
		return domain.GovernanceOverview{}, err
	}
	if result.Suggestions, err = s.store.ListAutomationSuggestions(ctx, domain.AutomationSuggestionFilter{Limit: 100}); err != nil {
		return domain.GovernanceOverview{}, err
	}
	if result.Changes, err = s.store.ListGovernanceChanges(ctx, domain.GovernanceChangeFilter{Limit: 100}); err != nil {
		return domain.GovernanceOverview{}, err
	}
	if result.Windows, err = s.store.ListMaintenanceWindows(ctx); err != nil {
		return domain.GovernanceOverview{}, err
	}
	if result.Runbooks, err = s.store.ListRunbookBindings(ctx); err != nil {
		return domain.GovernanceOverview{}, err
	}
	return result, nil
}

func (s *Service) CaptureConfigSnapshots(ctx context.Context, instanceID string) ([]domain.ConfigSnapshot, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID != "" {
		if _, err := s.store.GetInstance(ctx, instanceID); err != nil {
			return nil, err
		}
	}
	now := s.now()
	result, err := s.store.CaptureConfigSnapshots(ctx, instanceID, "manual", now)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.ReconcileConfigDrifts(ctx, "", now); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) ListConfigSnapshots(ctx context.Context, filter domain.ConfigSnapshotFilter) ([]domain.ConfigSnapshot, error) {
	filter.InstanceID = strings.TrimSpace(filter.InstanceID)
	filter.ResourceID = strings.TrimSpace(filter.ResourceID)
	filter.FormID = strings.TrimSpace(filter.FormID)
	return s.store.ListConfigSnapshots(ctx, filter)
}

func (s *Service) ListConfigSnapshotDiffs(ctx context.Context, id string) ([]domain.ConfigSnapshotDiff, error) {
	return s.store.ListConfigSnapshotDiffs(ctx, strings.TrimSpace(id))
}

func (s *Service) ListDesiredStateTemplates(ctx context.Context) ([]domain.DesiredStateTemplate, error) {
	return s.store.ListDesiredStateTemplates(ctx)
}

func (s *Service) ListConfigDrifts(ctx context.Context, filter domain.ConfigDriftFilter) ([]domain.ConfigDrift, error) {
	filter.Status = strings.TrimSpace(filter.Status)
	filter.Severity = strings.TrimSpace(filter.Severity)
	filter.InstanceID = strings.TrimSpace(filter.InstanceID)
	filter.TemplateID = strings.TrimSpace(filter.TemplateID)
	return s.store.ListConfigDrifts(ctx, filter)
}

func (s *Service) ListMaintenanceWindows(ctx context.Context) ([]domain.MaintenanceWindow, error) {
	return s.store.ListMaintenanceWindows(ctx)
}

func (s *Service) ListRunbookBindings(ctx context.Context) ([]domain.RunbookBinding, error) {
	return s.store.ListRunbookBindings(ctx)
}

func (s *Service) ListAutomationSuggestions(ctx context.Context, filter domain.AutomationSuggestionFilter) ([]domain.AutomationSuggestion, error) {
	filter.Status = strings.TrimSpace(filter.Status)
	filter.SourceType = strings.TrimSpace(filter.SourceType)
	filter.InstanceID = strings.TrimSpace(filter.InstanceID)
	return s.store.ListAutomationSuggestions(ctx, filter)
}

func (s *Service) ListGovernanceChanges(ctx context.Context, filter domain.GovernanceChangeFilter) ([]domain.GovernanceChange, error) {
	filter.Status = strings.TrimSpace(filter.Status)
	filter.InstanceID = strings.TrimSpace(filter.InstanceID)
	return s.store.ListGovernanceChanges(ctx, filter)
}

func (s *Service) GetGovernanceChange(ctx context.Context, id string) (domain.GovernanceChange, error) {
	return s.store.GetGovernanceChange(ctx, strings.TrimSpace(id))
}

func (s *Service) CreateDesiredStateTemplate(ctx context.Context, input DesiredStateTemplateInput) (domain.DesiredStateTemplate, error) {
	value, err := s.desiredStateTemplateFromInput(ctx, input)
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	now := s.now()
	actor := identity.Actor(ctx)
	value.ID, value.Revision, value.CreatedBy, value.UpdatedBy = newID(), 1, actor, actor
	value.CreatedAt, value.UpdatedAt = now, now
	created, err := s.store.CreateDesiredStateTemplate(ctx, value)
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	_, err = s.store.ReconcileConfigDrifts(ctx, created.ID, now)
	return created, err
}

func (s *Service) UpdateDesiredStateTemplate(ctx context.Context, id string, input DesiredStateTemplateInput) (domain.DesiredStateTemplate, error) {
	current, err := s.store.GetDesiredStateTemplate(ctx, strings.TrimSpace(id))
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	if input.Revision != current.Revision {
		return domain.DesiredStateTemplate{}, fmt.Errorf("%w: desired state template revision", store.ErrConflict)
	}
	value, err := s.desiredStateTemplateFromInput(ctx, input)
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	value.ID, value.Revision, value.CreatedBy, value.CreatedAt = current.ID, current.Revision, current.CreatedBy, current.CreatedAt
	value.UpdatedBy, value.UpdatedAt = identity.Actor(ctx), s.now()
	updated, err := s.store.UpdateDesiredStateTemplate(ctx, value)
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	_, err = s.store.ReconcileConfigDrifts(ctx, updated.ID, value.UpdatedAt)
	return updated, err
}

func (s *Service) DeleteDesiredStateTemplate(ctx context.Context, id string) error {
	return s.store.DeleteDesiredStateTemplate(ctx, strings.TrimSpace(id))
}

func (s *Service) ReconcileConfigDrifts(ctx context.Context, templateID string) ([]domain.ConfigDrift, error) {
	return s.store.ReconcileConfigDrifts(ctx, strings.TrimSpace(templateID), s.now())
}

func (s *Service) desiredStateTemplateFromInput(ctx context.Context, input DesiredStateTemplateInput) (domain.DesiredStateTemplate, error) {
	name := strings.TrimSpace(input.Name)
	if len(name) < 1 || len(name) > 160 {
		return domain.DesiredStateTemplate{}, errors.New("template name must be between 1 and 160 characters")
	}
	input.InstanceID = strings.TrimSpace(input.InstanceID)
	input.ResourceKind = strings.TrimSpace(input.ResourceKind)
	input.FormID = strings.TrimSpace(input.FormID)
	if !input.Platform.Valid() {
		return domain.DesiredStateTemplate{}, errors.New("template platform is invalid")
	}
	if input.InstanceID != "" {
		instance, err := s.store.GetInstance(ctx, input.InstanceID)
		if err != nil {
			return domain.DesiredStateTemplate{}, err
		}
		if instance.Kind != input.Platform {
			return domain.DesiredStateTemplate{}, errors.New("template instance does not match platform")
		}
	}
	values, err := validateDesiredValues(input.Platform, input.ResourceKind, input.FormID, input.DesiredValues)
	if err != nil {
		return domain.DesiredStateTemplate{}, err
	}
	severity := strings.TrimSpace(input.Severity)
	if severity == "" {
		severity = domain.AlertSeverityWarning
	}
	if severity != domain.AlertSeverityInfo && severity != domain.AlertSeverityWarning && severity != domain.AlertSeverityCritical {
		return domain.DesiredStateTemplate{}, errors.New("template severity is invalid")
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	return domain.DesiredStateTemplate{
		Name: name, Platform: input.Platform, InstanceID: input.InstanceID,
		ResourceKind: input.ResourceKind, FormID: input.FormID, DesiredValues: values,
		Severity: severity, Enabled: enabled,
	}, nil
}

func (s *Service) CreateMaintenanceWindow(ctx context.Context, input MaintenanceWindowInput) (domain.MaintenanceWindow, error) {
	value, err := s.maintenanceWindowFromInput(ctx, input)
	if err != nil {
		return domain.MaintenanceWindow{}, err
	}
	now := s.now()
	actor := identity.Actor(ctx)
	value.ID, value.Revision, value.CreatedBy, value.UpdatedBy = newID(), 1, actor, actor
	value.CreatedAt, value.UpdatedAt = now, now
	return s.store.CreateMaintenanceWindow(ctx, value)
}

func (s *Service) UpdateMaintenanceWindow(ctx context.Context, id string, input MaintenanceWindowInput) (domain.MaintenanceWindow, error) {
	current, err := s.store.GetMaintenanceWindow(ctx, strings.TrimSpace(id))
	if err != nil {
		return domain.MaintenanceWindow{}, err
	}
	if current.Revision != input.Revision {
		return domain.MaintenanceWindow{}, fmt.Errorf("%w: maintenance window revision", store.ErrConflict)
	}
	value, err := s.maintenanceWindowFromInput(ctx, input)
	if err != nil {
		return domain.MaintenanceWindow{}, err
	}
	value.ID, value.Revision, value.CreatedBy, value.CreatedAt = current.ID, current.Revision, current.CreatedBy, current.CreatedAt
	value.UpdatedBy, value.UpdatedAt = identity.Actor(ctx), s.now()
	return s.store.UpdateMaintenanceWindow(ctx, value)
}

func (s *Service) DeleteMaintenanceWindow(ctx context.Context, id string) error {
	return s.store.DeleteMaintenanceWindow(ctx, strings.TrimSpace(id))
}

func (s *Service) maintenanceWindowFromInput(ctx context.Context, input MaintenanceWindowInput) (domain.MaintenanceWindow, error) {
	name := strings.TrimSpace(input.Name)
	if len(name) < 1 || len(name) > 160 {
		return domain.MaintenanceWindow{}, errors.New("maintenance window name must be between 1 and 160 characters")
	}
	input.InstanceID = strings.TrimSpace(input.InstanceID)
	if input.InstanceID != "" {
		if _, err := s.store.GetInstance(ctx, input.InstanceID); err != nil {
			return domain.MaintenanceWindow{}, err
		}
	}
	timezone := strings.TrimSpace(input.Timezone)
	if timezone == "" {
		timezone = "Asia/Hong_Kong"
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return domain.MaintenanceWindow{}, errors.New("maintenance window timezone is invalid")
	}
	if input.StartMinute < 0 || input.StartMinute > 1439 || input.DurationMinutes < 1 || input.DurationMinutes > 1440 {
		return domain.MaintenanceWindow{}, errors.New("maintenance window time range is invalid")
	}
	weekdays, err := normalizeWeekdays(input.Weekdays)
	if err != nil {
		return domain.MaintenanceWindow{}, err
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	return domain.MaintenanceWindow{Name: name, InstanceID: input.InstanceID, Timezone: timezone,
		Weekdays: weekdays, StartMinute: input.StartMinute, DurationMinutes: input.DurationMinutes, Enabled: enabled}, nil
}

func (s *Service) CreateRunbookBinding(ctx context.Context, input RunbookBindingInput) (domain.RunbookBinding, error) {
	value, err := runbookBindingFromInput(input)
	if err != nil {
		return domain.RunbookBinding{}, err
	}
	now := s.now()
	actor := identity.Actor(ctx)
	value.ID, value.Revision, value.CreatedBy, value.UpdatedBy = newID(), 1, actor, actor
	value.CreatedAt, value.UpdatedAt = now, now
	return s.store.CreateRunbookBinding(ctx, value)
}

func (s *Service) UpdateRunbookBinding(ctx context.Context, id string, input RunbookBindingInput) (domain.RunbookBinding, error) {
	bindings, err := s.store.ListRunbookBindings(ctx)
	if err != nil {
		return domain.RunbookBinding{}, err
	}
	var current *domain.RunbookBinding
	for index := range bindings {
		if bindings[index].ID == strings.TrimSpace(id) {
			current = &bindings[index]
			break
		}
	}
	if current == nil {
		return domain.RunbookBinding{}, store.ErrNotFound
	}
	if current.Revision != input.Revision {
		return domain.RunbookBinding{}, fmt.Errorf("%w: runbook revision", store.ErrConflict)
	}
	value, err := runbookBindingFromInput(input)
	if err != nil {
		return domain.RunbookBinding{}, err
	}
	value.ID, value.Revision, value.CreatedBy, value.CreatedAt = current.ID, current.Revision, current.CreatedBy, current.CreatedAt
	value.UpdatedBy, value.UpdatedAt = identity.Actor(ctx), s.now()
	return s.store.UpdateRunbookBinding(ctx, value)
}

func (s *Service) DeleteRunbookBinding(ctx context.Context, id string) error {
	return s.store.DeleteRunbookBinding(ctx, strings.TrimSpace(id))
}

func runbookBindingFromInput(input RunbookBindingInput) (domain.RunbookBinding, error) {
	name := strings.TrimSpace(input.Name)
	input.AlertRuleType = strings.TrimSpace(input.AlertRuleType)
	input.ResourceKind = strings.TrimSpace(input.ResourceKind)
	input.ActionID = strings.TrimSpace(input.ActionID)
	if len(name) < 1 || len(name) > 160 || !input.Platform.Valid() || input.ResourceKind == "" {
		return domain.RunbookBinding{}, errors.New("runbook scope is invalid")
	}
	if input.AlertRuleType != domain.AlertRuleResourceUnavailable {
		return domain.RunbookBinding{}, errors.New("runbooks currently support resource_unavailable alerts")
	}
	if !knownRunbookAction(input.ActionID) {
		return domain.RunbookBinding{}, errors.New("runbook action is not an approved fixed action")
	}
	notify := true
	if input.NotifyOnFailure != nil {
		notify = *input.NotifyOnFailure
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	steps := []domain.RunbookStep{{Order: 1, Label: "执行固定恢复动作", Action: input.ActionID}}
	if notify {
		steps = append(steps, domain.RunbookStep{Order: 2, Label: "失败后通知人工", Action: "notify_on_failure"})
	}
	return domain.RunbookBinding{Name: name, AlertRuleType: input.AlertRuleType, Platform: input.Platform,
		ResourceKind: input.ResourceKind, ActionID: input.ActionID, Steps: steps,
		NotifyOnFailure: notify, Enabled: enabled}, nil
}

func (s *Service) SubmitAutomationSuggestion(ctx context.Context, id string, input SubmitAutomationSuggestionInput) (domain.GovernanceChange, error) {
	suggestion, err := s.store.GetAutomationSuggestion(ctx, strings.TrimSpace(id))
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	if suggestion.Status != domain.GovernanceSuggestionSuggested {
		return domain.GovernanceChange{}, fmt.Errorf("%w: automation suggestion is no longer actionable", store.ErrConflict)
	}
	now := s.now()
	if input.ScheduledFor != nil {
		scheduled := input.ScheduledFor.UTC()
		if scheduled.Before(now.Add(-time.Minute)) || scheduled.After(now.Add(governanceMaxScheduleHorizon)) {
			return domain.GovernanceChange{}, errors.New("scheduledFor must be within the next 366 days")
		}
		input.ScheduledFor = &scheduled
	}
	input.MaintenanceWindowID = strings.TrimSpace(input.MaintenanceWindowID)
	if input.MaintenanceWindowID != "" {
		window, err := s.store.GetMaintenanceWindow(ctx, input.MaintenanceWindowID)
		if err != nil {
			return domain.GovernanceChange{}, err
		}
		if !window.Enabled || window.InstanceID != "" && window.InstanceID != suggestion.InstanceID {
			return domain.GovernanceChange{}, errors.New("maintenance window is not available for this instance")
		}
	}
	change := domain.GovernanceChange{
		ID: newID(), SuggestionID: suggestion.ID, IncidentID: suggestion.IncidentID,
		InstanceID: suggestion.InstanceID, ResourceID: suggestion.ResourceID,
		ActionType: suggestion.ActionType, FormID: suggestion.FormID, ActionID: suggestion.ActionID,
		ScheduledFor: input.ScheduledFor, MaintenanceWindowID: input.MaintenanceWindowID,
		AutoRollback: input.AutoRollback, RequestedBy: identity.Actor(ctx), Result: map[string]any{},
		RequestedAt: now, UpdatedAt: now,
	}
	if suggestion.ActionType == "resource_form" {
		resolved, err := s.resolveResourceMutation(ctx, suggestion.ResourceID, suggestion.FormID)
		if err != nil {
			return domain.GovernanceChange{}, err
		}
		formCtx, cancel := context.WithTimeout(ctx, manualActionTimeout)
		form, err := resolved.manager.GetResourceForm(formCtx, resolved.target, resolved.credential,
			resolved.context, resolved.detail.Resource, resolved.definition.ID)
		cancel()
		if err != nil {
			return domain.GovernanceChange{}, err
		}
		values := cloneApplicationMap(form.Values)
		allowed := make(map[string]bool, len(form.Fields))
		for _, field := range form.Fields {
			allowed[field.ID] = true
		}
		for key, value := range suggestion.ProposedValues {
			if !allowed[key] {
				return domain.GovernanceChange{}, errors.New("suggestion contains a field no longer exposed by the fixed form")
			}
			values[key] = value
		}
		previewCtx, cancelPreview := context.WithTimeout(ctx, manualActionTimeout)
		preview, err := resolved.manager.PreviewResourceMutation(previewCtx, resolved.target,
			resolved.credential, resolved.context, resolved.detail.Resource, resolved.definition.ID,
			domain.ResourceMutationRequest{ExpectedRevision: form.Revision, Values: values})
		cancelPreview()
		if err != nil {
			return domain.GovernanceChange{}, err
		}
		if !preview.Changed {
			return domain.GovernanceChange{}, errors.New("suggested configuration already matches the current state")
		}
		change.ActionLabel, change.ExpectedRevision = preview.ActionLabel, preview.Revision
		change.Values, change.BeforeValues, change.AfterValues = cloneApplicationMap(preview.After), cloneApplicationMap(preview.Before), cloneApplicationMap(preview.After)
		change.RollbackValues = cloneApplicationMap(preview.Before)
	} else if suggestion.ActionType == "resource_action" {
		detail, err := s.GetResourceDetail(ctx, suggestion.ResourceID)
		if err != nil {
			return domain.GovernanceChange{}, err
		}
		var action *domain.ResourceAction
		for index := range detail.Actions {
			if detail.Actions[index].ID == suggestion.ActionID {
				action = &detail.Actions[index]
				break
			}
		}
		if action == nil {
			return domain.GovernanceChange{}, errors.New("suggested fixed action is no longer available")
		}
		change.ActionLabel = action.Label
		change.Values, change.BeforeValues = map[string]any{}, map[string]any{}
		change.AfterValues = map[string]any{"action": action.ID}
		change.RollbackValues, change.AutoRollback = map[string]any{}, false
	} else {
		return domain.GovernanceChange{}, errors.New("automation suggestion action type is invalid")
	}
	return s.store.CreateGovernanceChange(ctx, change)
}

func (s *Service) DismissAutomationSuggestion(ctx context.Context, id string) (domain.AutomationSuggestion, error) {
	return s.store.UpdateAutomationSuggestionStatus(ctx, strings.TrimSpace(id), domain.GovernanceSuggestionDismissed, "", s.now())
}

func (s *Service) ApproveGovernanceChange(ctx context.Context, id string) (domain.GovernanceChange, error) {
	change, err := s.store.GetGovernanceChange(ctx, strings.TrimSpace(id))
	if err != nil {
		return domain.GovernanceChange{}, err
	}
	now := s.now()
	effective := change.ScheduledFor
	if effective != nil && effective.Before(now) {
		effective = nil
	}
	if change.MaintenanceWindowID != "" {
		window, err := s.store.GetMaintenanceWindow(ctx, change.MaintenanceWindowID)
		if err != nil {
			return domain.GovernanceChange{}, err
		}
		if !window.Enabled || window.InstanceID != "" && window.InstanceID != change.InstanceID {
			return domain.GovernanceChange{}, errors.New("maintenance window is no longer available for this change")
		}
		base := now
		if effective != nil && effective.After(base) {
			base = *effective
		}
		next, err := nextMaintenanceTime(window, base)
		if err != nil {
			return domain.GovernanceChange{}, err
		}
		effective = &next
	}
	return s.store.DecideGovernanceChange(ctx, change.ID, domain.GovernanceChangeApproved, identity.Actor(ctx), effective, now)
}

func (s *Service) RejectGovernanceChange(ctx context.Context, id string) (domain.GovernanceChange, error) {
	return s.store.DecideGovernanceChange(ctx, strings.TrimSpace(id), domain.GovernanceChangeRejected, identity.Actor(ctx), nil, s.now())
}

func (s *Service) GenerateRunbookSuggestions(ctx context.Context, incidents []domain.AlertIncident) error {
	bindings, err := s.store.ListRunbookBindings(ctx)
	if err != nil {
		return err
	}
	for _, incident := range incidents {
		if incident.Status == domain.AlertIncidentResolved {
			if err := s.store.ExpireAutomationSuggestions(ctx, "alert_runbook", incident.ID, s.now()); err != nil {
				return err
			}
			continue
		}
		if incident.ResourceKind == "" || incident.InstanceID == "" {
			continue
		}
		instance, err := s.store.GetInstance(ctx, incident.InstanceID)
		if err != nil {
			return err
		}
		groups, err := s.store.ListResourceRiskGroups(ctx, incident.InstanceID, incident.ResourceKind, 100)
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			if !binding.Enabled || binding.AlertRuleType != incident.RuleType || binding.Platform != instance.Kind || binding.ResourceKind != incident.ResourceKind {
				continue
			}
			for _, group := range groups {
				for _, resource := range group.Samples {
					detail, err := s.GetResourceDetail(ctx, resource.ID)
					if err != nil {
						return err
					}
					available := false
					for _, action := range detail.Actions {
						if action.ID == binding.ActionID {
							available = true
							break
						}
					}
					if !available {
						continue
					}
					now := s.now()
					_, err = s.store.UpsertAutomationSuggestion(ctx, domain.AutomationSuggestion{
						ID: newID(), SourceType: "alert_runbook", SourceID: incident.ID, IncidentID: incident.ID,
						InstanceID: instance.ID, ResourceID: resource.ID, ActionType: "resource_action",
						ActionID: binding.ActionID, Title: binding.Name + "：" + resource.DisplayName,
						Reason: incident.Detail, ProposedValues: map[string]any{}, Confidence: "high",
						Status: domain.GovernanceSuggestionSuggested, CreatedAt: now, UpdatedAt: now,
					})
					if err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

func (s *Service) RunGovernanceWorker(ctx context.Context, logger *slog.Logger) error {
	if ctx == nil {
		return errors.New("governance worker context is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	worker := "governance-" + newID()
	logger.InfoContext(ctx, "governance worker started", "worker", worker)
	defer logger.Info("governance worker stopped", "worker", worker)
	for ctx.Err() == nil {
		change, err := s.store.ClaimGovernanceChange(ctx, worker, governanceChangeLease, s.now())
		if errors.Is(err, store.ErrNotFound) {
			if !waitManagementWorker(ctx, governanceWorkerPollInterval) {
				break
			}
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			logger.ErrorContext(ctx, "claim governance change", "error", err)
			if !waitManagementWorker(ctx, governanceWorkerPollInterval) {
				break
			}
			continue
		}
		s.runGovernanceChange(ctx, logger, worker, change)
	}
	return nil
}

func (s *Service) runGovernanceChange(ctx context.Context, logger *slog.Logger, worker string, change domain.GovernanceChange) {
	if change.ClaimMode == domain.GovernanceChangeExecuting && change.ActionType == "resource_action" {
		s.completeGovernanceFailure(logger, worker, change, "execution_state_unknown", "worker 中断后无法安全确认固定动作是否已完成", false)
		return
	}
	if change.Status != domain.GovernanceChangeRollbackPending && change.MaintenanceWindowID != "" {
		window, err := s.store.GetMaintenanceWindow(ctx, change.MaintenanceWindowID)
		if err != nil || !window.Enabled {
			s.completeGovernanceFailure(logger, worker, change, "maintenance_window_unavailable", "维护窗口不可用", false)
			return
		}
		now := s.now()
		inside, err := maintenanceWindowContains(window, now)
		if err != nil {
			s.completeGovernanceFailure(logger, worker, change, "maintenance_window_invalid", err.Error(), false)
			return
		}
		if !inside {
			next, err := nextMaintenanceTime(window, now)
			if err != nil {
				s.completeGovernanceFailure(logger, worker, change, "maintenance_window_invalid", err.Error(), false)
				return
			}
			completionCtx, cancel := context.WithTimeout(context.Background(), managementCompletionTimeout)
			_, deferErr := s.store.DeferGovernanceChange(completionCtx, change.ID, worker, next, "当前不在维护窗口，任务已顺延", s.now())
			cancel()
			if deferErr != nil {
				logger.Error("defer governance change", "changeId", change.ID, "error", deferErr)
			}
			return
		}
	}
	if change.Status == domain.GovernanceChangeRollbackPending {
		s.runGovernanceRollback(ctx, logger, worker, change)
		return
	}
	var executionErr error
	result := map[string]any{}
	if change.ActionType == "resource_form" {
		resolved, err := s.resolveResourceMutation(ctx, change.ResourceID, change.FormID)
		if err == nil {
			var execution ResourceMutationExecution
			execution, err = s.executeResolvedResourceMutation(ctx, resolved, domain.ResourceMutationRequest{
				ExpectedRevision: change.ExpectedRevision, Values: cloneApplicationMap(change.Values),
			}, "governance:"+change.ID)
			if err == nil {
				result["operationId"] = execution.Operation.ID
				result["refreshScheduled"] = execution.RefreshScheduled
			}
		}
		executionErr = err
	} else {
		execution, err := s.ExecuteResourceAction(ctx, change.ResourceID, change.ActionID)
		if err == nil {
			result["operationId"] = execution.Operation.ID
			result["refreshScheduled"] = execution.RefreshScheduled
		}
		executionErr = err
	}
	if executionErr != nil {
		rollback := change.AutoRollback && change.ActionType == "resource_form" && (!errors.Is(executionErr, connectors.ErrRevisionConflict) || change.ClaimMode == domain.GovernanceChangeExecuting)
		s.completeGovernanceFailure(logger, worker, change, managementTaskErrorCode(executionErr), truncateApprovalError(executionErr.Error()), rollback)
		return
	}
	s.completeGovernanceChange(logger, domain.GovernanceChangeCompletion{ID: change.ID, Worker: worker,
		Status: domain.GovernanceChangeSucceeded, Actor: "governance-worker", Result: result, FinishedAt: s.now()})
}

func (s *Service) runGovernanceRollback(ctx context.Context, logger *slog.Logger, worker string, change domain.GovernanceChange) {
	resolved, err := s.resolveResourceMutation(ctx, change.ResourceID, change.FormID)
	if err == nil {
		formCtx, cancel := context.WithTimeout(ctx, manualActionTimeout)
		var form domain.ManagementForm
		form, err = resolved.manager.GetResourceForm(formCtx, resolved.target, resolved.credential,
			resolved.context, resolved.detail.Resource, resolved.definition.ID)
		cancel()
		if err == nil {
			_, err = s.executeResolvedResourceMutation(ctx, resolved, domain.ResourceMutationRequest{
				ExpectedRevision: form.Revision, Values: cloneApplicationMap(change.RollbackValues),
			}, "governance-rollback:"+change.ID)
		}
	}
	completion := domain.GovernanceChangeCompletion{ID: change.ID, Worker: worker,
		Status: domain.GovernanceChangeRolledBack, Actor: "governance-worker", Result: map[string]any{"rollback": "verified"}, FinishedAt: s.now()}
	if err != nil {
		completion.Status, completion.ErrorCode, completion.ErrorMessage = domain.GovernanceChangeRollbackFailed, managementTaskErrorCode(err), truncateApprovalError(err.Error())
		completion.Result = map[string]any{"rollback": "failed"}
	}
	s.completeGovernanceChange(logger, completion)
	if err != nil && change.IncidentID != "" {
		s.queueRunbookFailure(logger, change.IncidentID)
	}
}

func (s *Service) completeGovernanceFailure(logger *slog.Logger, worker string, change domain.GovernanceChange, code, message string, rollback bool) {
	status := domain.GovernanceChangeFailed
	if rollback {
		status = domain.GovernanceChangeRollbackPending
	}
	s.completeGovernanceChange(logger, domain.GovernanceChangeCompletion{ID: change.ID, Worker: worker,
		Status: status, Actor: "governance-worker", Result: map[string]any{}, ErrorCode: code,
		ErrorMessage: message, FinishedAt: s.now()})
	if !rollback && change.IncidentID != "" {
		s.queueRunbookFailure(logger, change.IncidentID)
	}
}

func (s *Service) completeGovernanceChange(logger *slog.Logger, completion domain.GovernanceChangeCompletion) {
	ctx, cancel := context.WithTimeout(context.Background(), managementCompletionTimeout)
	defer cancel()
	if _, err := s.store.CompleteGovernanceChange(ctx, completion); err != nil {
		logger.Error("complete governance change", "changeId", completion.ID, "error", err)
	}
}

func (s *Service) queueRunbookFailure(logger *slog.Logger, incidentID string) {
	ctx, cancel := context.WithTimeout(context.Background(), managementCompletionTimeout)
	defer cancel()
	if err := s.store.QueueRunbookFailureNotification(ctx, incidentID, s.now()); err != nil {
		logger.Error("queue runbook failure notification", "incidentId", incidentID, "error", err)
	}
}

func validateDesiredValues(platform domain.PlatformKind, resourceKind, formID string, values map[string]any) (map[string]any, error) {
	if len(values) == 0 {
		return nil, errors.New("desiredValues must contain at least one fixed field")
	}
	allowed := map[string]string{}
	switch {
	case platform == domain.PlatformNewAPI && resourceKind == "channel" && formID == "channel-routing":
		allowed = map[string]string{"weight": "weight", "priority": "priority", "models": "list", "groups": "list"}
	case platform == domain.PlatformCLIProxyAPI && resourceKind == "cli_config" && formID == "configuration":
		allowed = map[string]string{
			"usageStatisticsEnabled": "bool", "requestRetry": "retry", "maxRetryIntervalSeconds": "interval",
			"forceModelPrefix": "bool", "websocketAuth": "bool", "routingStrategy": "strategy",
			"quotaSwitchProject": "bool", "quotaSwitchPreviewModel": "bool",
		}
	case platform == domain.PlatformSub2API && resourceKind == "account" && formID == "account-groups":
		allowed = map[string]string{"groupIds": "id_list"}
	case platform == domain.PlatformSub2API && resourceKind == "group" && formID == "group-settings":
		allowed = map[string]string{"status": "status"}
	default:
		return nil, errors.New("desired state template does not map to a supported fixed form")
	}
	result := make(map[string]any, len(values))
	for key, value := range values {
		kind, exists := allowed[key]
		if !exists {
			return nil, fmt.Errorf("desired field %s is not allowed", key)
		}
		switch kind {
		case "bool":
			boolean, ok := value.(bool)
			if !ok {
				return nil, fmt.Errorf("desired field %s must be boolean", key)
			}
			result[key] = boolean
		case "weight", "priority", "retry", "interval":
			number, ok := governanceInteger(value)
			if !ok {
				return nil, fmt.Errorf("desired field %s must be an integer", key)
			}
			minimum, maximum := int64(0), int64(1_000_000)
			if kind == "priority" {
				minimum = -999
			}
			if kind == "retry" {
				maximum = 10
			}
			if kind == "interval" {
				maximum = 3600
			}
			if number < minimum || number > maximum {
				return nil, fmt.Errorf("desired field %s is outside the fixed form range", key)
			}
			result[key] = number
		case "list", "id_list":
			items, err := governanceStringList(value)
			if err != nil {
				return nil, fmt.Errorf("desired field %s: %w", key, err)
			}
			result[key] = items
		case "strategy":
			text, _ := value.(string)
			if text != "round-robin" && text != "fill-first" {
				return nil, errors.New("routingStrategy must be round-robin or fill-first")
			}
			result[key] = text
		case "status":
			text, _ := value.(string)
			if text != "active" && text != "inactive" {
				return nil, errors.New("Sub2API group status must be active or inactive")
			}
			result[key] = text
		}
	}
	return result, nil
}

func governanceInteger(value any) (int64, bool) {
	switch number := value.(type) {
	case int:
		return int64(number), true
	case int64:
		return number, true
	case float64:
		if math.Trunc(number) == number && number >= math.MinInt64 && number <= math.MaxInt64 {
			return int64(number), true
		}
	}
	return 0, false
}

func governanceStringList(value any) ([]string, error) {
	items := make([]string, 0)
	switch values := value.(type) {
	case []string:
		items = append(items, values...)
	case []any:
		for _, raw := range values {
			item, ok := raw.(string)
			if !ok {
				return nil, errors.New("must be a string array")
			}
			items = append(items, item)
		}
	default:
		return nil, errors.New("must be a string array")
	}
	seen := map[string]bool{}
	clean := items[:0]
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || len(item) > 255 {
			return nil, errors.New("contains an invalid item")
		}
		if !seen[item] {
			seen[item] = true
			clean = append(clean, item)
		}
	}
	sort.Strings(clean)
	return clean, nil
}

func normalizeWeekdays(values []int) ([]int, error) {
	if len(values) < 1 || len(values) > 7 {
		return nil, errors.New("weekdays must contain between 1 and 7 days")
	}
	seen := map[int]bool{}
	result := make([]int, 0, len(values))
	for _, value := range values {
		if value < 0 || value > 6 {
			return nil, errors.New("weekdays must use 0 (Sunday) through 6 (Saturday)")
		}
		if !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	sort.Ints(result)
	return result, nil
}

func nextMaintenanceTime(window domain.MaintenanceWindow, from time.Time) (time.Time, error) {
	location, err := time.LoadLocation(window.Timezone)
	if err != nil {
		return time.Time{}, errors.New("maintenance window timezone is invalid")
	}
	local := from.In(location)
	for offset := -1; offset <= 8; offset++ {
		date := local.AddDate(0, 0, offset)
		if !containsWeekday(window.Weekdays, int(date.Weekday())) {
			continue
		}
		start := time.Date(date.Year(), date.Month(), date.Day(), window.StartMinute/60, window.StartMinute%60, 0, 0, location)
		end := start.Add(time.Duration(window.DurationMinutes) * time.Minute)
		if !local.Before(start) && local.Before(end) {
			return from.UTC(), nil
		}
		if !start.Before(local) {
			return start.UTC(), nil
		}
	}
	return time.Time{}, errors.New("maintenance window has no occurrence in the next week")
}

func maintenanceWindowContains(window domain.MaintenanceWindow, at time.Time) (bool, error) {
	next, err := nextMaintenanceTime(window, at)
	return err == nil && !next.After(at.UTC()), err
}

func containsWeekday(values []int, wanted int) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func knownRunbookAction(value string) bool {
	switch value {
	case "recover_state", "refresh_credential", "refresh_balance", "test_connection":
		return true
	default:
		return false
	}
}

func cloneApplicationMap(value map[string]any) map[string]any {
	result := make(map[string]any, len(value))
	for key, item := range value {
		result[key] = item
	}
	return result
}
