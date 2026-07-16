package store

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresManagementTaskLifecycle(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	dataStore := NewPostgres(pool)
	instanceID := "6d7be62a-51d7-46b6-a9f1-b2a09310e55c"
	resourceIDs := []string{
		"50c0f7d7-08d1-4519-b04e-35fa8dfdca50",
		"e84aaf83-bbd8-4e34-bbc4-d215ba1a4190",
	}
	taskID := "6d3109d0-c56a-449c-8be0-8d342ed74521"
	if _, err := pool.Exec(ctx, `DELETE FROM management_tasks WHERE id = $1`, taskID); err != nil {
		t.Fatal(err)
	}
	_ = dataStore.DeleteInstance(ctx, instanceID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM management_tasks WHERE id = $1`, taskID)
		_ = dataStore.DeleteInstance(cleanupCtx, instanceID)
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := dataStore.CreateInstance(ctx, domain.Instance{
		ID: instanceID, Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge,
		Name: "Management task integration", BaseURL: "https://task.example.invalid",
		Enabled: true, VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60,
		Status: domain.HealthHealthy, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}, nil); err != nil {
		t.Fatal(err)
	}
	for index, resourceID := range resourceIDs {
		if _, err := pool.Exec(ctx, `
			INSERT INTO external_resources (
				id, instance_id, kind, external_id, display_name, status,
				attributes, first_seen_at, last_seen_at
			) VALUES ($1, $2, 'channel', $3, $4, 'disabled', '{}', $5, $5)`,
			resourceID, instanceID, strconv.Itoa(index+1), "Task channel", now,
		); err != nil {
			t.Fatal(err)
		}
	}
	task, err := dataStore.CreateManagementTask(ctx, domain.ManagementTask{
		ID: taskID, Actor: "integration", Action: "enable", ActionLabel: "启用渠道",
		ConcurrencyLimit: 2, CreatedAt: now,
	}, []domain.ManagementTaskItem{
		{ID: "e098c746-32f9-482d-9f12-b7a97150733c", ResourceID: resourceIDs[0], Position: 0},
		{ID: "f2e4e6b0-4100-4ae7-ad89-c9a074b127e6", ResourceID: resourceIDs[1], Position: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if task.Summary.Queued != 2 {
		t.Fatalf("unexpected created summary: %#v", task.Summary)
	}
	claimedTask, err := dataStore.ClaimManagementTask(ctx, "integration-worker", time.Minute)
	if err != nil || claimedTask.ID != taskID {
		t.Fatalf("claim task: %#v err=%v", claimedTask, err)
	}
	items, err := dataStore.ClaimManagementTaskItems(ctx, taskID, "integration-worker", 8, time.Minute)
	if err != nil || len(items) != 2 {
		t.Fatalf("claim items: %d err=%v", len(items), err)
	}
	if err := dataStore.CompleteManagementTaskItem(ctx, domain.ManagementTaskItemCompletion{
		ItemID: items[0].ID, Worker: "integration-worker", Status: domain.ManagementTaskItemSucceeded, FinishedAt: now.Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if err := dataStore.CompleteManagementTaskItem(ctx, domain.ManagementTaskItemCompletion{
		ItemID: items[1].ID, Worker: "integration-worker", Status: domain.ManagementTaskItemFailed,
		FinishedAt: now.Add(time.Second), ErrorCode: "upstream_timeout",
	}); err != nil {
		t.Fatal(err)
	}
	partial, err := dataStore.GetManagementTask(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if partial.Status != domain.ManagementTaskPartial || partial.Summary.Succeeded != 1 || partial.Summary.Failed != 1 {
		t.Fatalf("unexpected partial task: %#v", partial)
	}
	retried, err := dataStore.RetryManagementTask(ctx, taskID, now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if retried.Summary.Queued != 1 || retried.Summary.Succeeded != 1 {
		t.Fatalf("retry changed successful items: %#v", retried.Summary)
	}
	if _, err := dataStore.CancelManagementTask(ctx, taskID, now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	canceled, err := dataStore.GetManagementTask(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if canceled.Status != domain.ManagementTaskPartial || canceled.Summary.Canceled != 1 || canceled.Summary.Succeeded != 1 {
		t.Fatalf("unexpected canceled task: %#v", canceled)
	}
}

func TestPostgresManagementTaskCancelRequestedPreservesRunningOutcome(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	dataStore := NewPostgres(pool)
	instanceID := "df6cc132-f46c-4ab5-95dc-58f20fc5bea9"
	resourceIDs := []string{
		"3077ac65-935c-4c77-9737-8d0380905fb0",
		"896a0a42-2789-499d-a89c-f624463c7037",
	}
	taskID := "b0ad032d-7e52-410e-a619-9f52f82bb6a3"
	if _, err := pool.Exec(ctx, `DELETE FROM management_tasks WHERE id = $1`, taskID); err != nil {
		t.Fatal(err)
	}
	_ = dataStore.DeleteInstance(ctx, instanceID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM management_tasks WHERE id = $1`, taskID)
		_ = dataStore.DeleteInstance(cleanupCtx, instanceID)
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := dataStore.CreateInstance(ctx, domain.Instance{
		ID: instanceID, Kind: domain.PlatformSub2API, MeasurementLayer: domain.MeasurementUpstream,
		Name: "Cancel requested integration", BaseURL: "https://cancel-requested.example.invalid",
		Enabled: true, VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60,
		Status: domain.HealthHealthy, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}, nil); err != nil {
		t.Fatal(err)
	}
	for index, resourceID := range resourceIDs {
		if _, err := pool.Exec(ctx, `
			INSERT INTO external_resources (
				id, instance_id, kind, external_id, display_name, status,
				attributes, first_seen_at, last_seen_at
			) VALUES ($1, $2, 'account', $3, $4, 'active', '{}', $5, $5)`,
			resourceID, instanceID, strconv.Itoa(index+1), "Cancelable account "+strconv.Itoa(index+1), now,
		); err != nil {
			t.Fatal(err)
		}
	}
	task, err := dataStore.CreateManagementTask(ctx, domain.ManagementTask{
		ID: taskID, Actor: "integration-cancel", Action: "disable", ActionLabel: "停用账号",
		ConcurrencyLimit: 1, CreatedAt: now.AddDate(-10, 0, 0),
	}, []domain.ManagementTaskItem{
		{ID: "8fbbf539-ab35-4f83-9278-7d90648fbd46", ResourceID: resourceIDs[0], Position: 0},
		{ID: "6655f59b-15b5-4d27-844c-360d6314edca", ResourceID: resourceIDs[1], Position: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if task.Summary.Total != 2 || task.Summary.Queued != 2 {
		t.Fatalf("unexpected created cancel task: %#v", task)
	}
	claimedTask, err := dataStore.ClaimManagementTask(ctx, "cancel-worker", time.Minute)
	if err != nil || claimedTask.ID != taskID {
		t.Fatalf("claim cancel task: %#v err=%v", claimedTask, err)
	}
	items, err := dataStore.ClaimManagementTaskItems(ctx, taskID, "cancel-worker", 1, time.Minute)
	if err != nil || len(items) != 1 {
		t.Fatalf("claim running cancel item: %#v err=%v", items, err)
	}
	cancelRequested, err := dataStore.CancelManagementTask(ctx, taskID, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if cancelRequested.Status != domain.ManagementTaskCancelRequested || cancelRequested.FinishedAt != nil ||
		cancelRequested.Summary.Total != 2 || cancelRequested.Summary.Running != 1 || cancelRequested.Summary.Canceled != 1 {
		t.Fatalf("unexpected cancel-requested task: %#v", cancelRequested)
	}
	if len(cancelRequested.Items) != 2 || cancelRequested.Items[0].Status != domain.ManagementTaskItemRunning ||
		cancelRequested.Items[1].Status != domain.ManagementTaskItemCanceled {
		t.Fatalf("cancel request did not preserve the running item: %#v", cancelRequested.Items)
	}

	finishedAt := now.Add(2 * time.Second)
	if err := dataStore.CompleteManagementTaskItem(ctx, domain.ManagementTaskItemCompletion{
		ItemID: items[0].ID, Worker: "cancel-worker", Status: domain.ManagementTaskItemSucceeded, FinishedAt: finishedAt,
	}); err != nil {
		t.Fatal(err)
	}
	completed, err := dataStore.GetManagementTask(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != domain.ManagementTaskPartial || completed.FinishedAt == nil || !completed.FinishedAt.Equal(finishedAt) ||
		completed.Summary.Total != 2 || completed.Summary.Succeeded != 1 || completed.Summary.Canceled != 1 || completed.Summary.Running != 0 {
		t.Fatalf("unexpected completed cancel-requested task: %#v", completed)
	}
	if len(completed.Items) != 2 || completed.Items[0].Status != domain.ManagementTaskItemSucceeded ||
		completed.Items[1].Status != domain.ManagementTaskItemCanceled {
		t.Fatalf("running outcome was not retained after cancellation: %#v", completed.Items)
	}
}

func TestPostgresManagementTaskClaimSkipsLockedTask(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	dataStore := NewPostgres(pool)
	instanceID := "34fd791a-c8ce-4bb3-87f1-9aa5bea07655"
	resourceIDs := []string{
		"f1daefad-ebec-4219-a57c-d357c5d8545f",
		"23223649-31f0-422e-b44f-9db9a3f68b85",
	}
	taskIDs := []string{
		"fe554b74-ef73-45ec-984c-c287bdd91ebc",
		"0cf48711-7005-4786-8aa8-66fb9cc2a4f2",
	}
	itemIDs := []string{
		"79e335c9-6a77-499d-bd86-aad7a9d133ee",
		"3a2e3576-ed3f-4e75-a69f-a08560be09e3",
	}
	for _, taskID := range taskIDs {
		if _, err := pool.Exec(ctx, `DELETE FROM management_tasks WHERE id = $1`, taskID); err != nil {
			t.Fatal(err)
		}
	}
	_ = dataStore.DeleteInstance(ctx, instanceID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		for _, taskID := range taskIDs {
			_, _ = pool.Exec(cleanupCtx, `DELETE FROM management_tasks WHERE id = $1`, taskID)
		}
		_ = dataStore.DeleteInstance(cleanupCtx, instanceID)
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := dataStore.CreateInstance(ctx, domain.Instance{
		ID: instanceID, Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge,
		Name: "Skip locked integration", BaseURL: "https://skip-locked.example.invalid",
		Enabled: true, VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60,
		Status: domain.HealthHealthy, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}, nil); err != nil {
		t.Fatal(err)
	}
	for index, resourceID := range resourceIDs {
		if _, err := pool.Exec(ctx, `
			INSERT INTO external_resources (
				id, instance_id, kind, external_id, display_name, status,
				attributes, first_seen_at, last_seen_at
			) VALUES ($1, $2, 'channel', $3, $4, 'enabled', '{}', $5, $5)`,
			resourceID, instanceID, strconv.Itoa(index+1), "Skip locked channel "+strconv.Itoa(index+1), now,
		); err != nil {
			t.Fatal(err)
		}
		if _, err := dataStore.CreateManagementTask(ctx, domain.ManagementTask{
			ID: taskIDs[index], Actor: "integration-lock", Action: "enable", ActionLabel: "启用渠道",
			ConcurrencyLimit: 1, CreatedAt: now.AddDate(-80+index, 0, 0),
		}, []domain.ManagementTaskItem{{ID: itemIDs[index], ResourceID: resourceID, Position: 0}}); err != nil {
			t.Fatal(err)
		}
	}

	lockTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lockTx.Rollback(context.Background()) }()
	if _, err := lockTx.Exec(ctx, `SELECT id FROM management_tasks WHERE id = $1 FOR UPDATE`, taskIDs[0]); err != nil {
		t.Fatal(err)
	}
	claimCtx, claimCancel := context.WithTimeout(ctx, 2*time.Second)
	defer claimCancel()
	claimed, err := dataStore.ClaimManagementTask(claimCtx, "skip-locked-worker", time.Minute)
	if err != nil {
		t.Fatalf("claim while older task is locked: %v", err)
	}
	if claimed.ID != taskIDs[1] {
		t.Fatalf("claimed task = %s, want unlocked task %s", claimed.ID, taskIDs[1])
	}
	if err := lockTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CancelManagementTask(ctx, taskIDs[0], time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CancelManagementTask(ctx, taskIDs[1], time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresManagementTaskLeaseRecovery(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	dataStore := NewPostgres(pool)
	instanceID := "3ab8d7e5-9589-4434-bb59-b8a916152956"
	resourceID := "8c50515e-789c-40ba-b53d-342f2630fb03"
	taskIDs := []string{
		"c88a18b2-3e07-448c-9397-b3e9b9dc0d3d",
		"24f3279a-e13f-46e8-8828-81721cc89ead",
		"5f583870-37f9-49ee-9ffc-a1e6e063643a",
		"25f02a44-26e9-44f0-91f9-1563d6e4ef25",
		"214dca54-f2b9-421c-a196-66f081d24b45",
	}
	itemIDs := []string{
		"b388c0b1-3d23-4e54-98c2-8a944aa949ae",
		"3bfab066-6d2f-4c8f-95bb-b1676ad93fea",
		"41d3f873-2ccd-49e9-b2dc-5bf869a2b94a",
		"07d6f208-a69e-4b89-ad2e-5359fa7fb919",
		"d583d20e-d012-4703-84fd-0653af7e5967",
	}
	for _, taskID := range taskIDs {
		if _, err := pool.Exec(ctx, `DELETE FROM management_tasks WHERE id = $1`, taskID); err != nil {
			t.Fatal(err)
		}
	}
	_ = dataStore.DeleteInstance(ctx, instanceID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		for _, taskID := range taskIDs {
			_, _ = pool.Exec(cleanupCtx, `DELETE FROM management_tasks WHERE id = $1`, taskID)
		}
		_ = dataStore.DeleteInstance(cleanupCtx, instanceID)
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := dataStore.CreateInstance(ctx, domain.Instance{
		ID: instanceID, Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge,
		Name: "Management recovery integration", BaseURL: "https://recovery.example.invalid",
		Enabled: true, VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60,
		Status: domain.HealthHealthy, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO external_resources (
			id, instance_id, kind, external_id, display_name, status,
			attributes, first_seen_at, last_seen_at
		) VALUES ($1, $2, 'channel', 'recovery', 'Recovery channel', 'enabled', '{}', $3, $3)`,
		resourceID, instanceID, now,
	); err != nil {
		t.Fatal(err)
	}

	if _, err := dataStore.CreateManagementTask(ctx, domain.ManagementTask{
		ID: taskIDs[0], Actor: "integration-recovery", Action: "refresh_credential", ActionLabel: "刷新凭据",
		ConcurrencyLimit: 1, CreatedAt: now,
	}, []domain.ManagementTaskItem{{ID: itemIDs[0], ResourceID: resourceID, Position: 0}}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := dataStore.ClaimManagementTask(ctx, "worker-a", time.Minute); err != nil || claimed.ID != taskIDs[0] {
		t.Fatalf("claim non-idempotent task: %#v err=%v", claimed, err)
	}
	if items, err := dataStore.ClaimManagementTaskItems(ctx, taskIDs[0], "worker-a", 1, time.Minute); err != nil || len(items) != 1 {
		t.Fatalf("claim non-idempotent item: %#v err=%v", items, err)
	}
	expirePostgresManagementTaskLease(t, ctx, pool, taskIDs[0])
	if _, err := dataStore.ClaimManagementTask(ctx, "worker-b", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claim after non-idempotent timeout error = %v, want ErrNotFound", err)
	}
	recovered, err := dataStore.GetManagementTask(ctx, taskIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Status != domain.ManagementTaskFailed || recovered.Summary.Failed != 1 ||
		len(recovered.Items) != 1 || recovered.Items[0].ErrorCode != "execution_outcome_unknown" || recovered.Items[0].Attempts != 1 {
		t.Fatalf("unexpected non-idempotent recovery: %#v", recovered)
	}
	if _, err := dataStore.RetryManagementTask(ctx, taskIDs[0], now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if claimed, err := dataStore.ClaimManagementTask(ctx, "worker-b", time.Minute); err != nil || claimed.ID != taskIDs[0] {
		t.Fatalf("claim explicit retry: %#v err=%v", claimed, err)
	}
	if items, err := dataStore.ClaimManagementTaskItems(ctx, taskIDs[0], "worker-b", 1, time.Minute); err != nil || len(items) != 1 || items[0].Attempts != 2 {
		t.Fatalf("claim explicit retry item: %#v err=%v", items, err)
	}
	if _, err := dataStore.CancelManagementTask(ctx, taskIDs[0], now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}

	if _, err := dataStore.CreateManagementTask(ctx, domain.ManagementTask{
		ID: taskIDs[1], Actor: "integration-recovery", Action: "enable", ActionLabel: "启用",
		ConcurrencyLimit: 1, CreatedAt: time.Now().UTC(),
	}, []domain.ManagementTaskItem{{ID: itemIDs[1], ResourceID: resourceID, Position: 0}}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := dataStore.ClaimManagementTask(ctx, "worker-c", time.Minute); err != nil || claimed.ID != taskIDs[1] {
		t.Fatalf("claim replay-safe task: %#v err=%v", claimed, err)
	}
	if items, err := dataStore.ClaimManagementTaskItems(ctx, taskIDs[1], "worker-c", 1, time.Minute); err != nil || len(items) != 1 {
		t.Fatalf("claim replay-safe item: %#v err=%v", items, err)
	}
	expirePostgresManagementTaskLease(t, ctx, pool, taskIDs[1])
	if claimed, err := dataStore.ClaimManagementTask(ctx, "worker-d", time.Minute); err != nil || claimed.ID != taskIDs[1] {
		t.Fatalf("reclaim replay-safe task: %#v err=%v", claimed, err)
	}
	items, err := dataStore.ClaimManagementTaskItems(ctx, taskIDs[1], "worker-d", 1, time.Minute)
	if err != nil || len(items) != 1 || items[0].Attempts != 2 {
		t.Fatalf("reclaim replay-safe item: %#v err=%v", items, err)
	}
	if _, err := dataStore.CancelManagementTask(ctx, taskIDs[1], time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	if _, err := dataStore.CreateManagementTask(ctx, domain.ManagementTask{
		ID: taskIDs[3], Actor: "integration-recovery", Action: "enable", ActionLabel: "启用",
		ConcurrencyLimit: 1, CreatedAt: time.Now().UTC(),
	}, []domain.ManagementTaskItem{{ID: itemIDs[3], ResourceID: resourceID, Position: 0}}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE management_task_items SET attempts = $2 WHERE task_id = $1`, taskIDs[3], managementTaskMaxAttempts); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.ClaimManagementTask(ctx, "worker-limit", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claim exhausted task error = %v, want ErrNotFound", err)
	}
	exhausted, err := dataStore.GetManagementTask(ctx, taskIDs[3])
	if err != nil {
		t.Fatal(err)
	}
	if exhausted.Status != domain.ManagementTaskFailed || exhausted.Summary.Failed != 1 ||
		len(exhausted.Items) != 1 || exhausted.Items[0].ErrorCode != "retry_limit_exceeded" || exhausted.Items[0].Attempts != managementTaskMaxAttempts {
		t.Fatalf("unexpected exhausted PostgreSQL task: %#v", exhausted)
	}
	if _, err := dataStore.RetryManagementTask(ctx, taskIDs[3], time.Now().UTC()); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry exhausted PostgreSQL task error = %v, want ErrConflict", err)
	}

	if _, err := dataStore.CreateManagementTask(ctx, domain.ManagementTask{
		ID: taskIDs[2], Actor: "integration-recovery", Action: "enable", ActionLabel: "启用",
		ConcurrencyLimit: 1, CreatedAt: time.Now().UTC(),
	}, []domain.ManagementTaskItem{{ID: itemIDs[2], ResourceID: resourceID, Position: 0}}); err != nil {
		t.Fatal(err)
	}
	if _, err := dataStore.CreateManagementTask(ctx, domain.ManagementTask{
		ID: taskIDs[4], Actor: "integration-recovery", Action: "enable", ActionLabel: "启用",
		ConcurrencyLimit: 1, CreatedAt: time.Now().UTC().Add(-time.Second),
	}, []domain.ManagementTaskItem{{ID: itemIDs[4], ResourceID: resourceID, Position: 0}}); err != nil {
		t.Fatal(err)
	}
	if claimed, err := dataStore.ClaimManagementTask(ctx, "worker-orphan-running", time.Minute); err != nil || claimed.ID != taskIDs[4] {
		t.Fatalf("claim future orphan task: %#v err=%v", claimed, err)
	}
	if items, err := dataStore.ClaimManagementTaskItems(ctx, taskIDs[4], "worker-orphan-running", 1, time.Minute); err != nil || len(items) != 1 || items[0].Attempts != 1 {
		t.Fatalf("claim future orphan item: %#v err=%v", items, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM external_resources WHERE id = $1`, resourceID); err != nil {
		t.Fatal(err)
	}
	expirePostgresManagementTaskLease(t, ctx, pool, taskIDs[4])
	if _, err := dataStore.ClaimManagementTask(ctx, "worker-e", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Fatalf("claim after task scope deletion error = %v, want ErrNotFound", err)
	}
	orphaned, err := dataStore.GetManagementTask(ctx, taskIDs[2])
	if err != nil {
		t.Fatal(err)
	}
	if orphaned.Status != domain.ManagementTaskCanceled || orphaned.Summary.Total != 1 || orphaned.Summary.Canceled != 1 ||
		orphaned.FinishedAt == nil || len(orphaned.Items) != 1 {
		t.Fatalf("orphaned task was not finalized with history: %#v", orphaned)
	}
	orphanedItem := orphaned.Items[0]
	if orphanedItem.ResourceID != resourceID || orphanedItem.ResourceName != "Recovery channel" ||
		orphanedItem.InstanceID != instanceID || orphanedItem.InstanceName != "Management recovery integration" ||
		orphanedItem.Platform != string(domain.PlatformNewAPI) || orphanedItem.ResourceKind != "channel" ||
		orphanedItem.Status != domain.ManagementTaskItemCanceled {
		t.Fatalf("orphaned task item lost its immutable scope snapshot: %#v", orphanedItem)
	}
	var resourceReferenceMissing bool
	if err := pool.QueryRow(ctx, `SELECT resource_id IS NULL FROM management_task_items WHERE id = $1`, itemIDs[2]).Scan(&resourceReferenceMissing); err != nil {
		t.Fatal(err)
	}
	if !resourceReferenceMissing {
		t.Fatal("deleted resource reference was not cleared")
	}
	unknown, err := dataStore.GetManagementTask(ctx, taskIDs[4])
	if err != nil {
		t.Fatal(err)
	}
	if unknown.Status != domain.ManagementTaskFailed || unknown.Summary.Failed != 1 || len(unknown.Items) != 1 ||
		unknown.Items[0].Status != domain.ManagementTaskItemFailed || unknown.Items[0].ErrorCode != "execution_outcome_unknown" ||
		unknown.Items[0].Attempts != 1 || unknown.Items[0].ResourceID != resourceID {
		t.Fatalf("expired running orphan did not preserve its unknown execution outcome: %#v", unknown)
	}
}

func expirePostgresManagementTaskLease(t *testing.T, ctx context.Context, pool *pgxpool.Pool, taskID string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		UPDATE management_task_items
		SET lease_until = now() - interval '1 minute'
		WHERE task_id = $1 AND status = 'running'`, taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE management_tasks
		SET lease_until = now() - interval '1 minute'
		WHERE id = $1 AND status = 'running'`, taskID); err != nil {
		t.Fatal(err)
	}
}
