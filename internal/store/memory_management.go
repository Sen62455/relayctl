package store

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func (m *Memory) StartManagementOperation(_ context.Context, operation domain.ManagementOperation) error {
	if err := prepareManagementOperation(&operation); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.operations[operation.ID]; exists {
		return fmt.Errorf("%w: start management operation", ErrConflict)
	}
	for id, current := range m.operations {
		if current.ResourceID == operation.ResourceID && current.Status == domain.ManagementOperationRunning {
			if current.StartedAt.After(operation.StartedAt.Add(-managementOperationStaleAfter)) {
				return fmt.Errorf("%w: resource management operation already running", ErrConflict)
			}
			finishedAt := operation.StartedAt
			durationMS := max(finishedAt.Sub(current.StartedAt).Milliseconds(), 0)
			current.Status = domain.ManagementOperationFailed
			current.FinishedAt = &finishedAt
			current.DurationMS = &durationMS
			current.ErrorCode = "operation_abandoned"
			current.Result = domain.ManagementActionResult{}
			m.operations[id] = cloneManagementOperation(current)
		}
	}
	if _, exists := m.instances[operation.InstanceID]; !exists {
		return ErrNotFound
	}
	resourceFound := false
	for _, resource := range m.resources {
		if resource.ID == operation.ResourceID && resource.InstanceID == operation.InstanceID {
			resourceFound = true
			break
		}
	}
	if !resourceFound {
		return ErrNotFound
	}
	m.operations[operation.ID] = cloneManagementOperation(operation)
	return nil
}

func (m *Memory) CompleteManagementOperation(_ context.Context, completion domain.ManagementOperationCompletion) error {
	if err := prepareManagementOperationCompletion(&completion); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	operation, exists := m.operations[completion.OperationID]
	if !exists || operation.Status != domain.ManagementOperationRunning {
		return fmt.Errorf("%w: complete management operation", ErrConflict)
	}
	if completion.FinishedAt.Before(operation.StartedAt) {
		return fmt.Errorf("%w: management operation completion time", ErrConflict)
	}
	duration := completion.FinishedAt.Sub(operation.StartedAt).Milliseconds()
	operation.Status = completion.Status
	operation.HTTPStatus = cloneIntPointer(completion.HTTPStatus)
	finishedAt := completion.FinishedAt
	operation.FinishedAt = &finishedAt
	operation.DurationMS = &duration
	operation.ErrorCode = completion.ErrorCode
	operation.Result = cloneManagementActionResult(completion.Result)
	m.operations[operation.ID] = cloneManagementOperation(operation)
	return nil
}

func (m *Memory) ListManagementOperations(_ context.Context, resourceID string, limit int) ([]domain.ManagementOperation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	staleBefore := now.Add(-managementOperationStaleAfter)
	limit = normalizeManagementOperationLimit(limit)
	operations := make([]domain.ManagementOperation, 0, limit)
	for id, operation := range m.operations {
		if operation.ResourceID == resourceID {
			if operation.Status == domain.ManagementOperationRunning && !operation.StartedAt.After(staleBefore) {
				finishedAt := now
				durationMS := max(finishedAt.Sub(operation.StartedAt).Milliseconds(), 0)
				operation.Status = domain.ManagementOperationFailed
				operation.FinishedAt = &finishedAt
				operation.DurationMS = &durationMS
				operation.ErrorCode = "operation_abandoned"
				operation.Result = domain.ManagementActionResult{}
				m.operations[id] = cloneManagementOperation(operation)
			}
			operations = append(operations, cloneManagementOperation(operation))
		}
	}
	sort.Slice(operations, func(i, j int) bool {
		if operations[i].StartedAt.Equal(operations[j].StartedAt) {
			return operations[i].ID > operations[j].ID
		}
		return operations[i].StartedAt.After(operations[j].StartedAt)
	})
	if len(operations) > limit {
		operations = operations[:limit]
	}
	return operations, nil
}
