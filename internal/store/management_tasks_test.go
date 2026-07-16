package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestMemoryManagementTaskLifecycleAndFailedOnlyRetry(t *testing.T) {
	memory, resourceIDs := managementTaskMemoryFixture(t, 3)
	now := time.Now().UTC()
	task := domain.ManagementTask{
		ID: "task-1", Actor: "operator", Action: "enable", ActionLabel: "启用",
		ConcurrencyLimit: 2, CreatedAt: now,
	}
	items := managementTaskItems(task.ID, resourceIDs)
	created, err := memory.CreateManagementTask(context.Background(), task, items)
	if err != nil {
		t.Fatal(err)
	}
	if created.Status != domain.ManagementTaskQueued || created.Summary.Queued != 3 {
		t.Fatalf("unexpected created task: %#v", created)
	}

	claimedTask, err := memory.ClaimManagementTask(context.Background(), "worker-a", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := memory.ClaimManagementTaskItems(context.Background(), claimedTask.ID, "worker-a", 8, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 2 {
		t.Fatalf("concurrency limit was not enforced: got %d items", len(claimed))
	}
	if err := memory.CompleteManagementTaskItem(context.Background(), domain.ManagementTaskItemCompletion{
		ItemID: claimed[0].ID, Worker: "worker-a", Status: domain.ManagementTaskItemSucceeded, FinishedAt: now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if err := memory.CompleteManagementTaskItem(context.Background(), domain.ManagementTaskItemCompletion{
		ItemID: claimed[1].ID, Worker: "worker-a", Status: domain.ManagementTaskItemFailed,
		FinishedAt: now.Add(time.Second), ErrorCode: "upstream_timeout",
	}); err != nil {
		t.Fatal(err)
	}
	remaining, err := memory.ClaimManagementTaskItems(context.Background(), claimedTask.ID, "worker-a", 8, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 {
		t.Fatalf("expected one remaining item, got %d", len(remaining))
	}
	if err := memory.CompleteManagementTaskItem(context.Background(), domain.ManagementTaskItemCompletion{
		ItemID: remaining[0].ID, Worker: "worker-a", Status: domain.ManagementTaskItemSucceeded, FinishedAt: now.Add(2 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	partial, err := memory.GetManagementTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if partial.Status != domain.ManagementTaskPartial || partial.Summary.Succeeded != 2 || partial.Summary.Failed != 1 {
		t.Fatalf("unexpected partial task: %#v", partial)
	}
	retried, err := memory.RetryManagementTask(context.Background(), task.ID, now.Add(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if retried.Summary.Queued != 1 || retried.Summary.Succeeded != 2 || retried.Summary.Failed != 0 {
		t.Fatalf("retry reset more than failed items: %#v", retried.Summary)
	}
	claimedTask, err = memory.ClaimManagementTask(context.Background(), "worker-b", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	retryItems, err := memory.ClaimManagementTaskItems(context.Background(), claimedTask.ID, "worker-b", 8, time.Minute)
	if err != nil || len(retryItems) != 1 {
		t.Fatalf("claim retry: items=%d err=%v", len(retryItems), err)
	}
	if retryItems[0].Attempts != 2 {
		t.Fatalf("retry attempts = %d, want 2", retryItems[0].Attempts)
	}
	if err := memory.CompleteManagementTaskItem(context.Background(), domain.ManagementTaskItemCompletion{
		ItemID: retryItems[0].ID, Worker: "worker-b", Status: domain.ManagementTaskItemSucceeded, FinishedAt: now.Add(4 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	finished, err := memory.GetManagementTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != domain.ManagementTaskSucceeded || finished.Summary.Succeeded != 3 {
		t.Fatalf("unexpected finished task: %#v", finished)
	}
}

func TestMemoryManagementTaskCancelWaitsForRunningItems(t *testing.T) {
	memory, resourceIDs := managementTaskMemoryFixture(t, 2)
	now := time.Now().UTC()
	task := domain.ManagementTask{
		ID: "task-cancel", Actor: "operator", Action: "disable", ActionLabel: "停用",
		ConcurrencyLimit: 1, CreatedAt: now,
	}
	if _, err := memory.CreateManagementTask(context.Background(), task, managementTaskItems(task.ID, resourceIDs)); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.ClaimManagementTask(context.Background(), "worker", time.Minute); err != nil {
		t.Fatal(err)
	}
	claimed, err := memory.ClaimManagementTaskItems(context.Background(), task.ID, "worker", 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed items = %d, want 1", len(claimed))
	}
	canceling, err := memory.CancelManagementTask(context.Background(), task.ID, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if canceling.Status != domain.ManagementTaskCancelRequested || canceling.Summary.Canceled != 1 || canceling.Summary.Running != 1 || canceling.Summary.Queued != 0 || canceling.FinishedAt != nil {
		t.Fatalf("unexpected cancel-requested task: %#v", canceling)
	}
	duplicate, err := memory.CancelManagementTask(context.Background(), task.ID, now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if duplicate.Status != domain.ManagementTaskCancelRequested || duplicate.Summary != canceling.Summary {
		t.Fatalf("duplicate cancellation changed task: %#v", duplicate)
	}
	if err := memory.CompleteManagementTaskItem(context.Background(), domain.ManagementTaskItemCompletion{
		ItemID: claimed[0].ID, Worker: "worker", Status: domain.ManagementTaskItemSucceeded,
		FinishedAt: now.Add(3 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	finished, err := memory.GetManagementTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != domain.ManagementTaskPartial || finished.Summary.Succeeded != 1 || finished.Summary.Canceled != 1 || finished.Summary.Running != 0 || finished.FinishedAt == nil {
		t.Fatalf("unexpected finished task: %#v", finished)
	}
}

func TestMemoryManagementTaskHistorySurvivesInstanceDeletion(t *testing.T) {
	memory, resourceIDs := managementTaskMemoryFixture(t, 1)
	now := time.Now().UTC()
	task := domain.ManagementTask{
		ID: "task-history", Actor: "operator", Action: "enable", ActionLabel: "启用",
		ConcurrencyLimit: 1, CreatedAt: now,
	}
	created, err := memory.CreateManagementTask(context.Background(), task, managementTaskItems(task.ID, resourceIDs))
	if err != nil {
		t.Fatal(err)
	}
	if err := memory.DeleteInstance(context.Background(), "instance-1"); err != nil {
		t.Fatal(err)
	}
	retained, err := memory.GetManagementTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if retained.Summary.Total != 1 || len(retained.Items) != 1 ||
		retained.Items[0].ResourceID != created.Items[0].ResourceID ||
		retained.Items[0].ResourceName != "Channel" || retained.Items[0].InstanceName != "Edge" ||
		retained.Items[0].Platform != string(domain.PlatformNewAPI) || retained.Items[0].ResourceKind != "channel" {
		t.Fatalf("management task history lost its snapshot: %#v", retained)
	}
	if _, err := memory.ClaimManagementTask(context.Background(), "worker", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claim orphaned task error = %v, want ErrNotFound", err)
	}
	finished, err := memory.GetManagementTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.Status != domain.ManagementTaskCanceled || finished.Summary.Total != 1 || finished.Summary.Canceled != 1 || finished.FinishedAt == nil {
		t.Fatalf("orphaned task was not finalized with history intact: %#v", finished)
	}
}

func TestMemoryManagementTaskLeaseRecoveryRequeuesReplaySafeAction(t *testing.T) {
	memory, resourceIDs := managementTaskMemoryFixture(t, 1)
	now := time.Now().UTC()
	task := domain.ManagementTask{
		ID: "task-replay-safe", Actor: "operator", Action: "enable", ActionLabel: "启用",
		ConcurrencyLimit: 1, CreatedAt: now,
	}
	if _, err := memory.CreateManagementTask(context.Background(), task, managementTaskItems(task.ID, resourceIDs)); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.ClaimManagementTask(context.Background(), "worker-a", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.ClaimManagementTaskItems(context.Background(), task.ID, "worker-a", 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	expireMemoryManagementTaskLease(memory, task.ID)

	reclaimed, err := memory.ClaimManagementTask(context.Background(), "worker-b", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	items, err := memory.ClaimManagementTaskItems(context.Background(), reclaimed.ID, "worker-b", 1, time.Minute)
	if err != nil || len(items) != 1 {
		t.Fatalf("claim recovered item: items=%d err=%v", len(items), err)
	}
	if items[0].Attempts != 2 {
		t.Fatalf("recovered item attempts = %d, want 2", items[0].Attempts)
	}
}

func TestMemoryManagementTaskLeaseRecoveryDoesNotReplayNonIdempotentAction(t *testing.T) {
	memory, resourceIDs := managementTaskMemoryFixture(t, 1)
	now := time.Now().UTC()
	task := domain.ManagementTask{
		ID: "task-no-replay", Actor: "operator", Action: "refresh_credential", ActionLabel: "刷新凭据",
		ConcurrencyLimit: 1, CreatedAt: now,
	}
	if _, err := memory.CreateManagementTask(context.Background(), task, managementTaskItems(task.ID, resourceIDs)); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.ClaimManagementTask(context.Background(), "worker-a", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.ClaimManagementTaskItems(context.Background(), task.ID, "worker-a", 1, time.Minute); err != nil {
		t.Fatal(err)
	}
	expireMemoryManagementTaskLease(memory, task.ID)

	if _, err := memory.ClaimManagementTask(context.Background(), "worker-b", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claim after non-idempotent timeout error = %v, want ErrNotFound", err)
	}
	recovered, err := memory.GetManagementTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Status != domain.ManagementTaskFailed || recovered.Summary.Failed != 1 ||
		len(recovered.Items) != 1 || recovered.Items[0].ErrorCode != "execution_outcome_unknown" || recovered.Items[0].Attempts != 1 {
		t.Fatalf("unexpected non-idempotent recovery: %#v", recovered)
	}

	if _, err := memory.RetryManagementTask(context.Background(), task.ID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.ClaimManagementTask(context.Background(), "worker-b", time.Minute); err != nil {
		t.Fatal(err)
	}
	items, err := memory.ClaimManagementTaskItems(context.Background(), task.ID, "worker-b", 1, time.Minute)
	if err != nil || len(items) != 1 || items[0].Attempts != 2 {
		t.Fatalf("explicit retry did not reclaim item: items=%#v err=%v", items, err)
	}
}

func TestMemoryManagementTaskAttemptLimitFinalizesQueuedItem(t *testing.T) {
	memory, resourceIDs := managementTaskMemoryFixture(t, 1)
	now := time.Now().UTC()
	task := domain.ManagementTask{
		ID: "task-attempt-limit", Actor: "operator", Action: "enable", ActionLabel: "启用",
		ConcurrencyLimit: 1, CreatedAt: now,
	}
	if _, err := memory.CreateManagementTask(context.Background(), task, managementTaskItems(task.ID, resourceIDs)); err != nil {
		t.Fatal(err)
	}
	memory.mu.Lock()
	stored := memory.managementTasks[task.ID]
	stored.Items[0].Attempts = managementTaskMaxAttempts
	memory.managementTasks[task.ID] = stored
	memory.mu.Unlock()

	if _, err := memory.ClaimManagementTask(context.Background(), "worker", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claim exhausted task error = %v, want ErrNotFound", err)
	}
	exhausted, err := memory.GetManagementTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if exhausted.Status != domain.ManagementTaskFailed || exhausted.Summary.Failed != 1 ||
		exhausted.Items[0].ErrorCode != "retry_limit_exceeded" || exhausted.Items[0].Attempts != managementTaskMaxAttempts {
		t.Fatalf("unexpected exhausted task: %#v", exhausted)
	}
	if _, err := memory.RetryManagementTask(context.Background(), task.ID, now.Add(time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry exhausted task error = %v, want ErrConflict", err)
	}
}

func expireMemoryManagementTaskLease(memory *Memory, taskID string) {
	expired := time.Now().UTC().Add(-time.Minute)
	memory.mu.Lock()
	defer memory.mu.Unlock()
	task := memory.managementTasks[taskID]
	task.LeaseUntil = &expired
	for index := range task.Items {
		if task.Items[index].Status == domain.ManagementTaskItemRunning {
			task.Items[index].LeaseUntil = &expired
		}
	}
	memory.managementTasks[taskID] = task
}

func managementTaskMemoryFixture(t *testing.T, count int) (*Memory, []string) {
	t.Helper()
	memory := NewMemory()
	now := time.Now().UTC()
	instance := domain.Instance{ID: "instance-1", Kind: domain.PlatformNewAPI, Name: "Edge", Enabled: true, CreatedAt: now, UpdatedAt: now}
	memory.instances[instance.ID] = instance
	resourceIDs := make([]string, 0, count)
	for index := 0; index < count; index++ {
		key := memoryResourceKey(instance.ID, "channel", string(rune('a'+index)))
		resource := domain.ExternalResource{
			ID: memoryResourceID(key), InstanceID: instance.ID, Kind: "channel",
			ExternalID: string(rune('a' + index)), DisplayName: "Channel", FirstSeenAt: now, LastSeenAt: now,
		}
		memory.resources[key] = resource
		resourceIDs = append(resourceIDs, resource.ID)
	}
	return memory, resourceIDs
}

func managementTaskItems(taskID string, resourceIDs []string) []domain.ManagementTaskItem {
	items := make([]domain.ManagementTaskItem, len(resourceIDs))
	for index, resourceID := range resourceIDs {
		items[index] = domain.ManagementTaskItem{
			ID: "item-" + string(rune('a'+index)), TaskID: taskID, ResourceID: resourceID, Position: index,
		}
	}
	return items
}
