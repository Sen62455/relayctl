package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Sen62455/relayctl/internal/connectors"
	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/Sen62455/relayctl/internal/identity"
	"github.com/Sen62455/relayctl/internal/store"
)

const (
	managementTaskMaxResources = 100
	managementTaskLease        = 60 * time.Second
	managementTaskPollInterval = time.Second
)

type PreviewManagementInput struct {
	Action      string   `json:"action"`
	ResourceIDs []string `json:"resourceIds"`
}

type CreateManagementTaskInput struct {
	Action           string   `json:"action"`
	ResourceIDs      []string `json:"resourceIds"`
	ConcurrencyLimit int      `json:"concurrencyLimit"`
	Confirmed        bool     `json:"confirmed"`
}

func (s *Service) PreviewManagementTask(ctx context.Context, input PreviewManagementInput) (domain.ManagementPreview, error) {
	action, resourceIDs, err := normalizeManagementSelection(input.Action, input.ResourceIDs)
	if err != nil {
		return domain.ManagementPreview{}, err
	}
	preview := domain.ManagementPreview{
		Action: action,
		Impact: domain.ManagementImpact{
			Platforms:     map[string]int{},
			ResourceKinds: map[string]int{},
		},
		Items: make([]domain.ManagementPreviewItem, 0, len(resourceIDs)),
	}
	instances := make(map[string]struct{}, len(resourceIDs))
	scopePlatform := ""
	scopeKind := ""
	for _, resourceID := range resourceIDs {
		item, label, itemErr := s.previewManagementResource(ctx, resourceID, action)
		if itemErr != nil {
			return domain.ManagementPreview{}, itemErr
		}
		if item.Eligible && scopePlatform == "" {
			scopePlatform = item.Platform
			scopeKind = item.ResourceKind
			preview.ActionLabel = label
		}
		if item.Eligible && (item.Platform != scopePlatform || item.ResourceKind != scopeKind || label != preview.ActionLabel) {
			item.Eligible = false
			item.Reason = "action_scope_mismatch"
		}
		if item.Eligible {
			preview.Eligible++
			preview.Impact.ResourceCount++
			instances[item.InstanceID] = struct{}{}
			preview.Impact.Platforms[item.Platform]++
			preview.Impact.ResourceKinds[item.ResourceKind]++
		} else {
			preview.Blocked++
		}
		preview.Items = append(preview.Items, item)
	}
	preview.Impact.InstanceCount = len(instances)
	return preview, nil
}

func (s *Service) previewManagementResource(ctx context.Context, resourceID, action string) (domain.ManagementPreviewItem, string, error) {
	item := domain.ManagementPreviewItem{ResourceID: resourceID}
	detail, err := s.store.GetResourceDetail(ctx, resourceID)
	if errors.Is(err, store.ErrNotFound) {
		item.Reason = "resource_not_found"
		return item, "", nil
	}
	if err != nil {
		return domain.ManagementPreviewItem{}, "", err
	}
	item.ResourceName = detail.Resource.DisplayName
	item.InstanceID = detail.Instance.ID
	item.InstanceName = detail.Instance.Name
	item.Platform = string(detail.Instance.Kind)
	item.ResourceKind = detail.Resource.Kind
	switch {
	case detail.Resource.DeletedAt != nil:
		item.Reason = "resource_retired"
	case !detail.Instance.Enabled:
		item.Reason = "instance_disabled"
	case !detail.Instance.CredentialConfigured:
		item.Reason = "credential_missing"
	case s.connectors == nil:
		item.Reason = "connector_unavailable"
	default:
		connector, exists := s.connectors.Get(detail.Instance.Kind)
		if !exists {
			item.Reason = "connector_unavailable"
			break
		}
		executor, supported := connector.(connectors.ResourceActionExecutor)
		if !supported {
			item.Reason = "management_unsupported"
			break
		}
		available := executor.ResourceActions(connectors.ResourceActionContext{
			InstanceVersion: detail.Instance.Version,
			Capabilities:    append([]string(nil), detail.Instance.Capabilities...),
		}, detail.Resource)
		for _, candidate := range available {
			if candidate.ID == action {
				item.Eligible = true
				return item, candidate.Label, nil
			}
		}
		item.Reason = "action_unavailable"
	}
	return item, "", nil
}

func (s *Service) CreateManagementTask(ctx context.Context, input CreateManagementTaskInput) (domain.ManagementTask, error) {
	if !input.Confirmed {
		return domain.ManagementTask{}, errors.New("management task must be confirmed after preview")
	}
	if input.ConcurrencyLimit < 1 || input.ConcurrencyLimit > 8 {
		return domain.ManagementTask{}, errors.New("concurrencyLimit must be between 1 and 8")
	}
	preview, err := s.PreviewManagementTask(ctx, PreviewManagementInput{
		Action: input.Action, ResourceIDs: input.ResourceIDs,
	})
	if err != nil {
		return domain.ManagementTask{}, err
	}
	if preview.Eligible == 0 || preview.Blocked > 0 {
		return domain.ManagementTask{}, fmt.Errorf("management preview contains %d blocked resources", preview.Blocked)
	}
	now := s.now()
	task := domain.ManagementTask{
		ID:               newID(),
		Actor:            identity.Actor(ctx),
		Action:           preview.Action,
		ActionLabel:      preview.ActionLabel,
		Status:           domain.ManagementTaskQueued,
		ConcurrencyLimit: input.ConcurrencyLimit,
		CreatedAt:        now,
	}
	items := make([]domain.ManagementTaskItem, 0, len(preview.Items))
	for position, item := range preview.Items {
		items = append(items, domain.ManagementTaskItem{
			ID:         newID(),
			TaskID:     task.ID,
			ResourceID: item.ResourceID,
			Position:   position,
			Status:     domain.ManagementTaskItemQueued,
		})
	}
	return s.store.CreateManagementTask(ctx, task, items)
}

func (s *Service) ListManagementTasks(ctx context.Context, limit int) ([]domain.ManagementTask, error) {
	return s.store.ListManagementTasks(ctx, limit)
}

func (s *Service) GetManagementTask(ctx context.Context, id string) (domain.ManagementTask, error) {
	return s.store.GetManagementTask(ctx, strings.TrimSpace(id))
}

func (s *Service) RetryManagementTask(ctx context.Context, id string) (domain.ManagementTask, error) {
	return s.store.RetryManagementTask(ctx, strings.TrimSpace(id), s.now())
}

func (s *Service) CancelManagementTask(ctx context.Context, id string) (domain.ManagementTask, error) {
	return s.store.CancelManagementTask(ctx, strings.TrimSpace(id), s.now())
}

func normalizeManagementSelection(action string, resourceIDs []string) (string, []string, error) {
	action = strings.TrimSpace(action)
	if action == "" || len(action) > 64 {
		return "", nil, errors.New("management action is invalid")
	}
	if len(resourceIDs) < 1 || len(resourceIDs) > managementTaskMaxResources {
		return "", nil, fmt.Errorf("resourceIds must contain between 1 and %d resources", managementTaskMaxResources)
	}
	result := make([]string, 0, len(resourceIDs))
	seen := make(map[string]struct{}, len(resourceIDs))
	for _, resourceID := range resourceIDs {
		resourceID = strings.TrimSpace(resourceID)
		if resourceID == "" {
			return "", nil, errors.New("resourceIds must not contain empty values")
		}
		if _, duplicate := seen[resourceID]; duplicate {
			return "", nil, errors.New("resourceIds must not contain duplicates")
		}
		seen[resourceID] = struct{}{}
		result = append(result, resourceID)
	}
	return action, result, nil
}

// RunManagementWorker executes persistent tasks until ctx is canceled.
func (s *Service) RunManagementWorker(ctx context.Context, logger *slog.Logger) error {
	if ctx == nil {
		return errors.New("management worker context is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	worker := "management-" + newID()
	logger.InfoContext(ctx, "management worker started", "worker", worker)
	defer logger.Info("management worker stopped", "worker", worker)
	for ctx.Err() == nil {
		task, err := s.store.ClaimManagementTask(ctx, worker, managementTaskLease)
		if errors.Is(err, store.ErrNotFound) {
			if !waitManagementWorker(ctx, managementTaskPollInterval) {
				break
			}
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			logger.ErrorContext(ctx, "claim management task", "error", err)
			if !waitManagementWorker(ctx, managementTaskPollInterval) {
				break
			}
			continue
		}
		s.runManagementTask(ctx, logger, worker, task)
	}
	return nil
}

func (s *Service) runManagementTask(ctx context.Context, logger *slog.Logger, worker string, task domain.ManagementTask) {
	for ctx.Err() == nil {
		items, err := s.store.ClaimManagementTaskItems(ctx, task.ID, worker, task.ConcurrencyLimit, managementTaskLease)
		if errors.Is(err, store.ErrLeaseLost) || errors.Is(err, store.ErrNotFound) {
			return
		}
		if err != nil {
			logger.ErrorContext(ctx, "claim management task items", "taskId", task.ID, "error", err)
			return
		}
		if len(items) == 0 {
			return
		}
		var workers sync.WaitGroup
		workers.Add(len(items))
		for _, item := range items {
			item := item
			go func() {
				defer workers.Done()
				s.runManagementTaskItem(ctx, logger, worker, task, item)
			}()
		}
		workers.Wait()
	}
}

func (s *Service) runManagementTaskItem(
	ctx context.Context,
	logger *slog.Logger,
	worker string,
	task domain.ManagementTask,
	item domain.ManagementTaskItem,
) {
	_, actionErr := s.ExecuteResourceAction(ctx, item.ResourceID, task.Action)
	completion := domain.ManagementTaskItemCompletion{
		ItemID:     item.ID,
		Worker:     worker,
		Status:     domain.ManagementTaskItemSucceeded,
		FinishedAt: s.now(),
	}
	if actionErr != nil {
		completion.Status = domain.ManagementTaskItemFailed
		completion.ErrorCode = managementTaskErrorCode(actionErr)
	}
	completionCtx, cancel := context.WithTimeout(context.Background(), managementCompletionTimeout)
	defer cancel()
	if err := s.store.CompleteManagementTaskItem(completionCtx, completion); err != nil && !errors.Is(err, store.ErrLeaseLost) {
		logger.Error("complete management task item", "taskId", task.ID, "itemId", item.ID, "error", err)
	}
}

func managementTaskErrorCode(err error) string {
	var actionErr *ManagementActionError
	if errors.As(err, &actionErr) && strings.TrimSpace(actionErr.Code) != "" {
		return actionErr.Code
	}
	switch {
	case errors.Is(err, store.ErrConflict):
		return "resource_busy"
	case errors.Is(err, context.Canceled):
		return "request_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "request_timeout"
	default:
		return "execution_failed"
	}
}

func waitManagementWorker(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
