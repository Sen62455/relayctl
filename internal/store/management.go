package store

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Sen62455/relayctl/internal/domain"
)

const managementOperationListLimit = 20
const managementOperationStaleAfter = 2 * time.Minute

func prepareManagementOperation(operation *domain.ManagementOperation) error {
	operation.ID = strings.TrimSpace(operation.ID)
	operation.InstanceID = strings.TrimSpace(operation.InstanceID)
	operation.ResourceID = strings.TrimSpace(operation.ResourceID)
	operation.Actor = strings.TrimSpace(operation.Actor)
	operation.Action = strings.TrimSpace(operation.Action)
	operation.ActionLabel = strings.TrimSpace(operation.ActionLabel)
	if operation.ID == "" || operation.InstanceID == "" || operation.ResourceID == "" {
		return fmt.Errorf("%w: management operation identity", ErrConflict)
	}
	if !validManagementText(operation.Actor, 128) ||
		!validManagementText(operation.Action, 128) ||
		!validManagementText(operation.ActionLabel, 200) {
		return fmt.Errorf("%w: management operation metadata", ErrConflict)
	}
	if operation.Status != "" && operation.Status != domain.ManagementOperationRunning {
		return fmt.Errorf("%w: management operation status", ErrConflict)
	}
	operation.Status = domain.ManagementOperationRunning
	operation.StartedAt = nonZeroTime(operation.StartedAt).UTC()
	operation.HTTPStatus = nil
	operation.FinishedAt = nil
	operation.DurationMS = nil
	operation.ErrorCode = ""
	operation.Result = domain.ManagementActionResult{}
	return nil
}

func prepareManagementOperationCompletion(completion *domain.ManagementOperationCompletion) error {
	completion.OperationID = strings.TrimSpace(completion.OperationID)
	completion.ErrorCode = strings.TrimSpace(completion.ErrorCode)
	if completion.OperationID == "" {
		return fmt.Errorf("%w: management operation identity", ErrConflict)
	}
	if completion.Status != domain.ManagementOperationSucceeded && completion.Status != domain.ManagementOperationFailed {
		return fmt.Errorf("%w: management operation completion status", ErrConflict)
	}
	if completion.HTTPStatus != nil && (*completion.HTTPStatus < 100 || *completion.HTTPStatus > 599) {
		return fmt.Errorf("%w: management operation HTTP status", ErrConflict)
	}
	if completion.ErrorCode != "" && !validManagementText(completion.ErrorCode, 128) {
		return fmt.Errorf("%w: management operation error code", ErrConflict)
	}
	if completion.Status == domain.ManagementOperationSucceeded {
		completion.ErrorCode = ""
	}
	completion.FinishedAt = nonZeroTime(completion.FinishedAt).UTC()
	completion.HTTPStatus = cloneIntPointer(completion.HTTPStatus)
	completion.Result = cloneManagementActionResult(completion.Result)
	return nil
}

func normalizeManagementOperationLimit(limit int) int {
	if limit <= 0 || limit > managementOperationListLimit {
		return managementOperationListLimit
	}
	return limit
}

func validManagementText(value string, max int) bool {
	length := utf8.RuneCountInString(value)
	return length > 0 && length <= max
}

func cloneManagementOperation(operation domain.ManagementOperation) domain.ManagementOperation {
	operation.HTTPStatus = cloneIntPointer(operation.HTTPStatus)
	operation.FinishedAt = cloneTimePointer(operation.FinishedAt)
	operation.DurationMS = cloneInt64Pointer(operation.DurationMS)
	operation.Result = cloneManagementActionResult(operation.Result)
	return operation
}

func cloneManagementActionResult(result domain.ManagementActionResult) domain.ManagementActionResult {
	result.Changed = cloneBoolPointer(result.Changed)
	result.LatencyMS = cloneInt64Pointer(result.LatencyMS)
	result.Balance = cloneFloat64Pointer(result.Balance)
	result.BalanceUSD = cloneFloat64Pointer(result.BalanceUSD)
	return result
}

func cloneBoolPointer(value *bool) *bool {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func cloneIntPointer(value *int) *int {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func cloneInt64Pointer(value *int64) *int64 {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func cloneFloat64Pointer(value *float64) *float64 {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}
