package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func (m *Memory) CreateManagementTask(_ context.Context, task domain.ManagementTask, items []domain.ManagementTaskItem) (domain.ManagementTask, error) {
	if err := prepareManagementTask(&task, items); err != nil {
		return domain.ManagementTask{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.managementTasks[task.ID]; exists {
		return domain.ManagementTask{}, ErrConflict
	}
	for index := range items {
		resource, exists := m.findResourceByIDLocked(items[index].ResourceID)
		if !exists {
			return domain.ManagementTask{}, ErrNotFound
		}
		instance, exists := m.instances[resource.InstanceID]
		if !exists {
			return domain.ManagementTask{}, ErrNotFound
		}
		items[index].ResourceName = resource.DisplayName
		items[index].ResourceKind = resource.Kind
		items[index].InstanceID = resource.InstanceID
		items[index].InstanceName = instance.Name
		items[index].Platform = string(instance.Kind)
	}
	task.Items = append([]domain.ManagementTaskItem(nil), items...)
	m.managementTasks[task.ID] = cloneManagementTask(task)
	return cloneManagementTask(task), nil
}

func (m *Memory) ListManagementTasks(_ context.Context, limit int) ([]domain.ManagementTask, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	limit = normalizeManagementTaskLimit(limit)
	tasks := make([]domain.ManagementTask, 0, min(limit, len(m.managementTasks)))
	for _, task := range m.managementTasks {
		copy := cloneManagementTask(task)
		copy.Summary = summarizeManagementTaskItems(copy.Items)
		copy.Items = nil
		tasks = append(tasks, copy)
	}
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].CreatedAt.Equal(tasks[j].CreatedAt) {
			return tasks[i].ID > tasks[j].ID
		}
		return tasks[i].CreatedAt.After(tasks[j].CreatedAt)
	})
	if len(tasks) > limit {
		tasks = tasks[:limit]
	}
	return tasks, nil
}

func (m *Memory) GetManagementTask(_ context.Context, id string) (domain.ManagementTask, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	task, exists := m.managementTasks[id]
	if !exists {
		return domain.ManagementTask{}, ErrNotFound
	}
	task = cloneManagementTask(task)
	task.Summary = summarizeManagementTaskItems(task.Items)
	m.enrichManagementItemsLocked(task.Items)
	return task, nil
}

func (m *Memory) ClaimManagementTask(_ context.Context, worker string, lease time.Duration) (domain.ManagementTask, error) {
	worker = strings.TrimSpace(worker)
	if worker == "" || lease <= 0 {
		return domain.ManagementTask{}, ErrConflict
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.managementTasks))
	for id, task := range m.managementTasks {
		if task.Status != domain.ManagementTaskQueued && task.Status != domain.ManagementTaskRunning && task.Status != domain.ManagementTaskCancelRequested {
			continue
		}
		if task.LeaseUntil != nil && task.LeaseUntil.After(now) {
			continue
		}
		for index := range task.Items {
			item := &task.Items[index]
			_, resourceExists := m.findResourceByIDLocked(item.ResourceID)
			if task.Status == domain.ManagementTaskCancelRequested {
				cancelQueuedManagementTaskItem(item, now)
				if item.Status == domain.ManagementTaskItemRunning && (item.LeaseUntil == nil || !item.LeaseUntil.After(now)) {
					failUnknownManagementTaskItem(item, now)
				}
				continue
			}
			if !resourceExists {
				cancelQueuedManagementTaskItem(item, now)
				if item.Status == domain.ManagementTaskItemRunning && (item.LeaseUntil == nil || !item.LeaseUntil.After(now)) {
					failUnknownManagementTaskItem(item, now)
				}
				continue
			}
			recoverExpiredManagementTaskItem(item, task.Action, now)
			failExhaustedManagementTaskItem(item, now)
		}
		summary := summarizeManagementTaskItems(task.Items)
		if summary.Queued == 0 && summary.Running == 0 {
			finishedAt := now
			task.Status = terminalManagementTaskStatus(summary)
			task.FinishedAt = &finishedAt
			task.LeaseOwner = ""
			task.LeaseUntil = nil
			task.Summary = summary
			m.managementTasks[id] = cloneManagementTask(task)
			continue
		}
		if task.Status == domain.ManagementTaskCancelRequested {
			m.managementTasks[id] = cloneManagementTask(task)
			continue
		}
		if summary.Queued > 0 {
			m.managementTasks[id] = cloneManagementTask(task)
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return domain.ManagementTask{}, ErrNotFound
	}
	sort.Slice(ids, func(i, j int) bool {
		left, right := m.managementTasks[ids[i]], m.managementTasks[ids[j]]
		if left.CreatedAt.Equal(right.CreatedAt) {
			return left.ID < right.ID
		}
		return left.CreatedAt.Before(right.CreatedAt)
	})
	task := m.managementTasks[ids[0]]
	task.Status = domain.ManagementTaskRunning
	if task.StartedAt == nil {
		startedAt := now
		task.StartedAt = &startedAt
	}
	leaseUntil := now.Add(lease)
	task.LeaseOwner = worker
	task.LeaseUntil = &leaseUntil
	m.managementTasks[task.ID] = cloneManagementTask(task)
	task.Items = nil
	return cloneManagementTask(task), nil
}

func (m *Memory) ClaimManagementTaskItems(_ context.Context, taskID, worker string, limit int, lease time.Duration) ([]domain.ManagementTaskItem, error) {
	if limit < 1 || lease <= 0 {
		return nil, ErrConflict
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	task, exists := m.managementTasks[taskID]
	if !exists {
		return nil, ErrNotFound
	}
	if task.Status != domain.ManagementTaskRunning || task.LeaseOwner != worker || task.LeaseUntil == nil || !task.LeaseUntil.After(now) {
		return nil, ErrLeaseLost
	}
	for index := range task.Items {
		item := &task.Items[index]
		if _, exists := m.findResourceByIDLocked(item.ResourceID); !exists {
			cancelQueuedManagementTaskItem(item, now)
			if item.Status == domain.ManagementTaskItemRunning && (item.LeaseUntil == nil || !item.LeaseUntil.After(now)) {
				failUnknownManagementTaskItem(item, now)
			}
			continue
		}
		recoverExpiredManagementTaskItem(item, task.Action, now)
		failExhaustedManagementTaskItem(item, now)
	}
	summary := summarizeManagementTaskItems(task.Items)
	if summary.Queued == 0 && summary.Running == 0 {
		finishedAt := now
		task.Status = terminalManagementTaskStatus(summary)
		task.FinishedAt = &finishedAt
		task.LeaseOwner = ""
		task.LeaseUntil = nil
		task.Summary = summary
		m.managementTasks[task.ID] = cloneManagementTask(task)
		return []domain.ManagementTaskItem{}, nil
	}
	running := 0
	for _, item := range task.Items {
		if item.Status == domain.ManagementTaskItemRunning {
			running++
		}
	}
	limit = min(limit, task.ConcurrencyLimit-running)
	claimed := make([]domain.ManagementTaskItem, 0, max(limit, 0))
	for index := range task.Items {
		if len(claimed) >= limit {
			break
		}
		item := &task.Items[index]
		if item.Status != domain.ManagementTaskItemQueued {
			continue
		}
		startedAt := now
		leaseUntil := now.Add(lease)
		item.Status = domain.ManagementTaskItemRunning
		item.Attempts++
		item.StartedAt = &startedAt
		item.FinishedAt = nil
		item.ErrorCode = ""
		item.LeaseOwner = worker
		item.LeaseUntil = &leaseUntil
		claimed = append(claimed, *item)
	}
	leaseUntil := now.Add(lease)
	task.LeaseUntil = &leaseUntil
	m.managementTasks[task.ID] = cloneManagementTask(task)
	m.enrichManagementItemsLocked(claimed)
	return claimed, nil
}

func (m *Memory) CompleteManagementTaskItem(_ context.Context, completion domain.ManagementTaskItemCompletion) error {
	if err := prepareManagementTaskCompletion(&completion); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for taskID, task := range m.managementTasks {
		for index := range task.Items {
			item := &task.Items[index]
			if item.ID != completion.ItemID {
				continue
			}
			if item.Status != domain.ManagementTaskItemRunning || item.LeaseOwner != completion.Worker {
				return ErrLeaseLost
			}
			finishedAt := completion.FinishedAt
			item.Status = completion.Status
			item.FinishedAt = &finishedAt
			item.ErrorCode = completion.ErrorCode
			item.LeaseOwner = ""
			item.LeaseUntil = nil
			summary := summarizeManagementTaskItems(task.Items)
			task.Summary = summary
			if task.Status != domain.ManagementTaskCanceled && summary.Queued == 0 && summary.Running == 0 {
				task.Status = terminalManagementTaskStatus(summary)
				task.FinishedAt = &finishedAt
				task.LeaseOwner = ""
				task.LeaseUntil = nil
			}
			m.managementTasks[taskID] = cloneManagementTask(task)
			return nil
		}
	}
	return ErrNotFound
}

func (m *Memory) RetryManagementTask(_ context.Context, id string, now time.Time) (domain.ManagementTask, error) {
	now = nonZeroTime(now).UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	task, exists := m.managementTasks[id]
	if !exists {
		return domain.ManagementTask{}, ErrNotFound
	}
	if task.Status != domain.ManagementTaskFailed && task.Status != domain.ManagementTaskPartial {
		return domain.ManagementTask{}, fmt.Errorf("%w: management task is not retryable", ErrConflict)
	}
	reset := 0
	for index := range task.Items {
		item := &task.Items[index]
		if item.Status != domain.ManagementTaskItemFailed || item.Attempts >= managementTaskMaxAttempts {
			continue
		}
		item.Status = domain.ManagementTaskItemQueued
		item.StartedAt = nil
		item.FinishedAt = nil
		item.ErrorCode = ""
		item.LeaseOwner = ""
		item.LeaseUntil = nil
		reset++
	}
	if reset == 0 {
		return domain.ManagementTask{}, fmt.Errorf("%w: management task has no failed items", ErrConflict)
	}
	task.Status = domain.ManagementTaskQueued
	task.FinishedAt = nil
	task.LeaseOwner = ""
	task.LeaseUntil = nil
	task.Summary = summarizeManagementTaskItems(task.Items)
	m.managementTasks[id] = cloneManagementTask(task)
	return cloneManagementTask(task), nil
}

func (m *Memory) CancelManagementTask(_ context.Context, id string, now time.Time) (domain.ManagementTask, error) {
	now = nonZeroTime(now).UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	task, exists := m.managementTasks[id]
	if !exists {
		return domain.ManagementTask{}, ErrNotFound
	}
	if task.Status == domain.ManagementTaskCancelRequested {
		copy := cloneManagementTask(task)
		copy.Summary = summarizeManagementTaskItems(copy.Items)
		m.enrichManagementItemsLocked(copy.Items)
		return copy, nil
	}
	if task.Status != domain.ManagementTaskQueued && task.Status != domain.ManagementTaskRunning {
		return domain.ManagementTask{}, fmt.Errorf("%w: management task is already finished", ErrConflict)
	}
	for index := range task.Items {
		item := &task.Items[index]
		cancelQueuedManagementTaskItem(item, now)
	}
	task.Summary = summarizeManagementTaskItems(task.Items)
	if task.Summary.Running > 0 {
		task.Status = domain.ManagementTaskCancelRequested
	} else {
		task.Status = terminalManagementTaskStatus(task.Summary)
		task.FinishedAt = &now
		task.LeaseOwner = ""
		task.LeaseUntil = nil
	}
	m.managementTasks[id] = cloneManagementTask(task)
	copy := cloneManagementTask(task)
	m.enrichManagementItemsLocked(copy.Items)
	return copy, nil
}

func (m *Memory) findResourceByIDLocked(id string) (domain.ExternalResource, bool) {
	for _, resource := range m.resources {
		if resource.ID == id {
			return resource, true
		}
	}
	return domain.ExternalResource{}, false
}

func (m *Memory) enrichManagementItemsLocked(items []domain.ManagementTaskItem) {
	for index := range items {
		resource, exists := m.findResourceByIDLocked(items[index].ResourceID)
		if !exists {
			continue
		}
		instance := m.instances[resource.InstanceID]
		if items[index].ResourceName == "" {
			items[index].ResourceName = resource.DisplayName
		}
		if items[index].ResourceKind == "" {
			items[index].ResourceKind = resource.Kind
		}
		if items[index].InstanceID == "" {
			items[index].InstanceID = resource.InstanceID
		}
		if items[index].InstanceName == "" {
			items[index].InstanceName = instance.Name
		}
		if items[index].Platform == "" {
			items[index].Platform = string(instance.Kind)
		}
	}
}
