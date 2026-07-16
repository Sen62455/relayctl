package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestMemoryManagementOperationLifecycleAndDeepCopies(t *testing.T) {
	ctx := context.Background()
	memory, instanceID, resourceID := managementTestMemory()
	startedAt := time.Now().UTC()
	operation := domain.ManagementOperation{
		ID:          "e5955c7d-3d82-43ab-b01f-093731dfe486",
		InstanceID:  instanceID,
		ResourceID:  resourceID,
		Actor:       "relayctl-local",
		Action:      "channel.test",
		ActionLabel: "测试渠道",
		StartedAt:   startedAt,
	}
	if err := memory.StartManagementOperation(ctx, operation); err != nil {
		t.Fatalf("start management operation: %v", err)
	}
	concurrent := operation
	concurrent.ID = "445c0457-e58b-4cf8-a53a-08ef9aae25ef"
	if err := memory.StartManagementOperation(ctx, concurrent); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected running resource conflict, got %v", err)
	}

	operations, err := memory.ListManagementOperations(ctx, resourceID, 10)
	if err != nil || len(operations) != 1 {
		t.Fatalf("list running operation: operations=%+v err=%v", operations, err)
	}
	if operations[0].Status != domain.ManagementOperationRunning || operations[0].FinishedAt != nil || operations[0].Result.Changed != nil {
		t.Fatalf("unexpected running operation: %+v", operations[0])
	}

	httpStatus := 200
	changed := true
	latencyMS := int64(417)
	balance := 12.75
	balanceUSD := 12.75
	completion := domain.ManagementOperationCompletion{
		OperationID: operation.ID,
		Status:      domain.ManagementOperationFailed,
		HTTPStatus:  &httpStatus,
		FinishedAt:  startedAt.Add(1250 * time.Millisecond),
		ErrorCode:   "upstream_test_failed",
		Result: domain.ManagementActionResult{
			Changed:     &changed,
			LatencyMS:   &latencyMS,
			Balance:     &balance,
			BalanceUnit: "USD",
			BalanceUSD:  &balanceUSD,
		},
	}
	if err := memory.CompleteManagementOperation(ctx, completion); err != nil {
		t.Fatalf("complete management operation: %v", err)
	}
	httpStatus = 503
	changed = false
	latencyMS = 9999
	balance = 0
	balanceUSD = 0

	operations, err = memory.ListManagementOperations(ctx, resourceID, 10)
	if err != nil || len(operations) != 1 {
		t.Fatalf("list completed operation: operations=%+v err=%v", operations, err)
	}
	completed := operations[0]
	if completed.Status != domain.ManagementOperationFailed || completed.HTTPStatus == nil || *completed.HTTPStatus != 200 ||
		completed.DurationMS == nil || *completed.DurationMS != 1250 || completed.ErrorCode != "upstream_test_failed" {
		t.Fatalf("unexpected completion metadata: %+v", completed)
	}
	if completed.Result.Changed == nil || !*completed.Result.Changed || completed.Result.LatencyMS == nil || *completed.Result.LatencyMS != 417 ||
		completed.Result.Balance == nil || *completed.Result.Balance != 12.75 || completed.Result.BalanceUnit != "USD" ||
		completed.Result.BalanceUSD == nil || *completed.Result.BalanceUSD != 12.75 {
		t.Fatalf("completion result was not copied: %+v", completed.Result)
	}

	*operations[0].HTTPStatus = 418
	*operations[0].Result.LatencyMS = 1
	*operations[0].Result.Balance = 1
	again, err := memory.ListManagementOperations(ctx, resourceID, 10)
	if err != nil || *again[0].HTTPStatus != 200 || *again[0].Result.LatencyMS != 417 || *again[0].Result.Balance != 12.75 {
		t.Fatalf("listed operation aliases store state: operations=%+v err=%v", again, err)
	}
	if err := memory.CompleteManagementOperation(ctx, completion); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected duplicate completion conflict, got %v", err)
	}
}

func TestMemoryManagementOperationsLimitOrderingAndValidation(t *testing.T) {
	ctx := context.Background()
	memory, instanceID, resourceID := managementTestMemory()
	baseTime := time.Date(2026, 7, 14, 11, 0, 0, 0, time.UTC)
	for index := 0; index < 25; index++ {
		operation := domain.ManagementOperation{
			ID:          fmt.Sprintf("00000000-0000-4000-8000-%012d", index+1),
			InstanceID:  instanceID,
			ResourceID:  resourceID,
			Actor:       "relayctl-local",
			Action:      "channel.balance.refresh",
			ActionLabel: "刷新余额",
			StartedAt:   baseTime.Add(time.Duration(index) * time.Second),
		}
		if err := memory.StartManagementOperation(ctx, operation); err != nil {
			t.Fatalf("start operation %d: %v", index, err)
		}
		if err := memory.CompleteManagementOperation(ctx, domain.ManagementOperationCompletion{
			OperationID: operation.ID,
			Status:      domain.ManagementOperationSucceeded,
			FinishedAt:  operation.StartedAt.Add(100 * time.Millisecond),
		}); err != nil {
			t.Fatalf("complete operation %d: %v", index, err)
		}
	}

	operations, err := memory.ListManagementOperations(ctx, resourceID, 0)
	if err != nil || len(operations) != managementOperationListLimit {
		t.Fatalf("default limit: len=%d err=%v", len(operations), err)
	}
	if operations[0].StartedAt != baseTime.Add(24*time.Second) || operations[19].StartedAt != baseTime.Add(5*time.Second) {
		t.Fatalf("operations are not newest first: first=%v last=%v", operations[0].StartedAt, operations[19].StartedAt)
	}
	operations, err = memory.ListManagementOperations(ctx, resourceID, 100)
	if err != nil || len(operations) != managementOperationListLimit {
		t.Fatalf("maximum limit: len=%d err=%v", len(operations), err)
	}
	operations, err = memory.ListManagementOperations(ctx, resourceID, 3)
	if err != nil || len(operations) != 3 {
		t.Fatalf("explicit limit: len=%d err=%v", len(operations), err)
	}

	duplicate := domain.ManagementOperation{
		ID:          "00000000-0000-4000-8000-000000000001",
		InstanceID:  instanceID,
		ResourceID:  resourceID,
		Actor:       "relayctl-local",
		Action:      "channel.test",
		ActionLabel: "测试渠道",
	}
	if err := memory.StartManagementOperation(ctx, duplicate); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected duplicate conflict, got %v", err)
	}
	missingResource := duplicate
	missingResource.ID = "46e33779-bd42-43a6-a138-5b0338acd116"
	missingResource.ResourceID = "ef718833-e7e6-4131-b21c-1067487952ec"
	if err := memory.StartManagementOperation(ctx, missingResource); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected missing resource error, got %v", err)
	}
	if err := memory.CompleteManagementOperation(ctx, domain.ManagementOperationCompletion{
		OperationID: "ef718833-e7e6-4131-b21c-1067487952ec",
		Status:      domain.ManagementOperationSucceeded,
		FinishedAt:  baseTime,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected missing completion conflict, got %v", err)
	}
}

func TestMemoryManagementOperationRecoversAbandonedRun(t *testing.T) {
	ctx := context.Background()
	memory, instanceID, resourceID := managementTestMemory()
	now := time.Now().UTC()
	startedAt := now.Add(-managementOperationStaleAfter - time.Second)
	abandoned := domain.ManagementOperation{
		ID:          "c984d017-b524-4fc1-97fa-6d57683c77dd",
		InstanceID:  instanceID,
		ResourceID:  resourceID,
		Actor:       "local-operator",
		Action:      "enable",
		ActionLabel: "启用渠道",
		StartedAt:   startedAt,
	}
	if err := memory.StartManagementOperation(ctx, abandoned); err != nil {
		t.Fatal(err)
	}
	replacement := abandoned
	replacement.ID = "78191ea7-72f5-47d4-833b-fb792224fb50"
	replacement.StartedAt = now
	if err := memory.StartManagementOperation(ctx, replacement); err != nil {
		t.Fatalf("start replacement operation: %v", err)
	}
	operations, err := memory.ListManagementOperations(ctx, resourceID, 10)
	if err != nil || len(operations) != 2 {
		t.Fatalf("unexpected operations: %+v err=%v", operations, err)
	}
	if operations[0].ID != replacement.ID || operations[0].Status != domain.ManagementOperationRunning {
		t.Fatalf("replacement operation was not running: %+v", operations[0])
	}
	if operations[1].Status != domain.ManagementOperationFailed || operations[1].ErrorCode != "operation_abandoned" || operations[1].FinishedAt == nil {
		t.Fatalf("abandoned operation was not recovered: %+v", operations[1])
	}
}

func TestMemoryManagementOperationListRecoversAbandonedRun(t *testing.T) {
	ctx := context.Background()
	memory, instanceID, resourceID := managementTestMemory()
	startedAt := time.Now().UTC().Add(-managementOperationStaleAfter - time.Second)
	operation := domain.ManagementOperation{
		ID:          "b1d264f9-50e5-4aeb-8029-02dfa9e74f7a",
		InstanceID:  instanceID,
		ResourceID:  resourceID,
		Actor:       "local-operator",
		Action:      "enable",
		ActionLabel: "启用渠道",
		StartedAt:   startedAt,
	}
	if err := memory.StartManagementOperation(ctx, operation); err != nil {
		t.Fatal(err)
	}
	operations, err := memory.ListManagementOperations(ctx, resourceID, 10)
	if err != nil || len(operations) != 1 {
		t.Fatalf("list abandoned operation: operations=%+v err=%v", operations, err)
	}
	recovered := operations[0]
	if recovered.Status != domain.ManagementOperationFailed || recovered.ErrorCode != "operation_abandoned" ||
		recovered.FinishedAt == nil || recovered.DurationMS == nil || *recovered.DurationMS < managementOperationStaleAfter.Milliseconds() ||
		recovered.Result != (domain.ManagementActionResult{}) {
		t.Fatalf("abandoned operation was not recovered on read: %+v", recovered)
	}
	stored, err := memory.ListManagementOperations(ctx, resourceID, 10)
	if err != nil || len(stored) != 1 || stored[0].Status != domain.ManagementOperationFailed {
		t.Fatalf("recovery was not persisted: operations=%+v err=%v", stored, err)
	}
}

func managementTestMemory() (*Memory, string, string) {
	memory := NewMemory()
	instanceID := "359e2686-b03f-4a01-8498-6887653ecf11"
	resourceID := "fb94d3d0-d759-40f3-9fec-b963b7a65459"
	memory.instances[instanceID] = domain.Instance{ID: instanceID}
	memory.resources["management-test-resource"] = domain.ExternalResource{ID: resourceID, InstanceID: instanceID}
	return memory, instanceID, resourceID
}
