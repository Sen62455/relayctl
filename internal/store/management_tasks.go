package store

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Sen62455/relayctl/internal/domain"
)

const (
	managementTaskListLimit   = 50
	managementTaskMaxItems    = 100
	managementTaskMaxAttempts = 100
)

var managementTaskReplaySafeActions = [...]string{
	"enable",
	"disable",
	"pause_scheduling",
	"resume_scheduling",
	"recover_state",
	"reset_quota",
	"refresh_balance",
}

func prepareManagementTask(task *domain.ManagementTask, items []domain.ManagementTaskItem) error {
	task.ID = strings.TrimSpace(task.ID)
	task.Actor = strings.TrimSpace(task.Actor)
	task.Action = strings.TrimSpace(task.Action)
	task.ActionLabel = strings.TrimSpace(task.ActionLabel)
	if task.ID == "" || !validManagementText(task.Actor, 128) ||
		!validManagementText(task.Action, 128) || !validManagementText(task.ActionLabel, 200) {
		return fmt.Errorf("%w: management task metadata", ErrConflict)
	}
	if task.ConcurrencyLimit < 1 || task.ConcurrencyLimit > 8 || len(items) < 1 || len(items) > managementTaskMaxItems {
		return fmt.Errorf("%w: management task limits", ErrConflict)
	}
	task.Status = domain.ManagementTaskQueued
	task.CreatedAt = nonZeroTime(task.CreatedAt).UTC()
	task.StartedAt = nil
	task.FinishedAt = nil
	task.LeaseOwner = ""
	task.LeaseUntil = nil
	task.Items = nil
	task.Summary = domain.ManagementTaskSummary{Total: len(items), Queued: len(items)}
	seenResources := make(map[string]struct{}, len(items))
	seenPositions := make(map[int]struct{}, len(items))
	for index := range items {
		item := &items[index]
		item.ID = strings.TrimSpace(item.ID)
		item.TaskID = task.ID
		item.ResourceID = strings.TrimSpace(item.ResourceID)
		if item.ID == "" || item.ResourceID == "" || item.Position < 0 || item.Position >= managementTaskMaxItems {
			return fmt.Errorf("%w: management task item", ErrConflict)
		}
		if _, exists := seenResources[item.ResourceID]; exists {
			return fmt.Errorf("%w: duplicate management task resource", ErrConflict)
		}
		if _, exists := seenPositions[item.Position]; exists {
			return fmt.Errorf("%w: duplicate management task position", ErrConflict)
		}
		seenResources[item.ResourceID] = struct{}{}
		seenPositions[item.Position] = struct{}{}
		item.Status = domain.ManagementTaskItemQueued
		item.Attempts = 0
		item.StartedAt = nil
		item.FinishedAt = nil
		item.ErrorCode = ""
		item.LeaseOwner = ""
		item.LeaseUntil = nil
	}
	return nil
}

func prepareManagementTaskCompletion(completion *domain.ManagementTaskItemCompletion) error {
	completion.ItemID = strings.TrimSpace(completion.ItemID)
	completion.Worker = strings.TrimSpace(completion.Worker)
	completion.ErrorCode = strings.TrimSpace(completion.ErrorCode)
	if completion.ItemID == "" || completion.Worker == "" {
		return fmt.Errorf("%w: management task completion identity", ErrConflict)
	}
	if completion.Status != domain.ManagementTaskItemSucceeded && completion.Status != domain.ManagementTaskItemFailed {
		return fmt.Errorf("%w: management task completion status", ErrConflict)
	}
	if completion.Status == domain.ManagementTaskItemSucceeded {
		completion.ErrorCode = ""
	} else if completion.ErrorCode == "" || utf8.RuneCountInString(completion.ErrorCode) > 128 {
		return fmt.Errorf("%w: management task completion error", ErrConflict)
	}
	completion.FinishedAt = nonZeroTime(completion.FinishedAt).UTC()
	return nil
}

func normalizeManagementTaskLimit(limit int) int {
	if limit <= 0 || limit > managementTaskListLimit {
		return managementTaskListLimit
	}
	return limit
}

func summarizeManagementTaskItems(items []domain.ManagementTaskItem) domain.ManagementTaskSummary {
	summary := domain.ManagementTaskSummary{Total: len(items)}
	for _, item := range items {
		switch item.Status {
		case domain.ManagementTaskItemQueued:
			summary.Queued++
		case domain.ManagementTaskItemRunning:
			summary.Running++
		case domain.ManagementTaskItemSucceeded:
			summary.Succeeded++
		case domain.ManagementTaskItemFailed:
			summary.Failed++
		case domain.ManagementTaskItemCanceled:
			summary.Canceled++
		}
	}
	return summary
}

func terminalManagementTaskStatus(summary domain.ManagementTaskSummary) string {
	if summary.Total > 0 && summary.Canceled == summary.Total {
		return domain.ManagementTaskCanceled
	}
	if summary.Failed == 0 && summary.Canceled == 0 {
		return domain.ManagementTaskSucceeded
	}
	if summary.Succeeded == 0 && summary.Failed > 0 && summary.Canceled == 0 {
		return domain.ManagementTaskFailed
	}
	return domain.ManagementTaskPartial
}

func managementTaskReplaySafe(action string) bool {
	action = strings.TrimSpace(action)
	for _, candidate := range managementTaskReplaySafeActions {
		if action == candidate {
			return true
		}
	}
	return false
}

func recoverExpiredManagementTaskItem(item *domain.ManagementTaskItem, action string, now time.Time) bool {
	if item.Status != domain.ManagementTaskItemRunning || (item.LeaseUntil != nil && item.LeaseUntil.After(now)) {
		return false
	}
	if managementTaskReplaySafe(action) {
		item.Status = domain.ManagementTaskItemQueued
		item.StartedAt = nil
		item.FinishedAt = nil
		item.ErrorCode = ""
	} else {
		finishedAt := now
		item.Status = domain.ManagementTaskItemFailed
		item.FinishedAt = &finishedAt
		item.ErrorCode = "execution_outcome_unknown"
	}
	item.LeaseOwner = ""
	item.LeaseUntil = nil
	return true
}

func failExhaustedManagementTaskItem(item *domain.ManagementTaskItem, now time.Time) bool {
	if item.Status != domain.ManagementTaskItemQueued || item.Attempts < managementTaskMaxAttempts {
		return false
	}
	finishedAt := now
	item.Status = domain.ManagementTaskItemFailed
	item.FinishedAt = &finishedAt
	item.ErrorCode = "retry_limit_exceeded"
	item.LeaseOwner = ""
	item.LeaseUntil = nil
	return true
}

func cancelQueuedManagementTaskItem(item *domain.ManagementTaskItem, now time.Time) bool {
	if item.Status != domain.ManagementTaskItemQueued {
		return false
	}
	finishedAt := now
	item.Status = domain.ManagementTaskItemCanceled
	item.FinishedAt = &finishedAt
	item.ErrorCode = ""
	item.LeaseOwner = ""
	item.LeaseUntil = nil
	return true
}

func failUnknownManagementTaskItem(item *domain.ManagementTaskItem, now time.Time) bool {
	if item.Status != domain.ManagementTaskItemRunning {
		return false
	}
	finishedAt := now
	item.Status = domain.ManagementTaskItemFailed
	item.FinishedAt = &finishedAt
	item.ErrorCode = "execution_outcome_unknown"
	item.LeaseOwner = ""
	item.LeaseUntil = nil
	return true
}

func cloneManagementTask(task domain.ManagementTask) domain.ManagementTask {
	task.StartedAt = cloneTimePointer(task.StartedAt)
	task.FinishedAt = cloneTimePointer(task.FinishedAt)
	task.LeaseUntil = cloneTimePointer(task.LeaseUntil)
	task.Items = append([]domain.ManagementTaskItem(nil), task.Items...)
	for index := range task.Items {
		task.Items[index].StartedAt = cloneTimePointer(task.Items[index].StartedAt)
		task.Items[index].FinishedAt = cloneTimePointer(task.Items[index].FinishedAt)
		task.Items[index].LeaseUntil = cloneTimePointer(task.Items[index].LeaseUntil)
	}
	return task
}
