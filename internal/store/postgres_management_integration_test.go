package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresManagementOperationLifecycle(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect to postgres: %v", err)
	}
	t.Cleanup(pool.Close)
	dataStore := NewPostgres(pool)

	instanceID := "8a328a2f-4158-431e-85c5-ad338ddf4e29"
	resourceID := "b19cf5cc-c85c-4f25-b8dc-29a58d60e84f"
	operationID := "3df7a50f-c026-4ce7-9d63-ef29775286d6"
	_ = dataStore.DeleteInstance(ctx, instanceID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = dataStore.DeleteInstance(cleanupCtx, instanceID)
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := dataStore.CreateInstance(ctx, domain.Instance{
		ID:                  instanceID,
		Kind:                domain.PlatformNewAPI,
		MeasurementLayer:    domain.MeasurementEdge,
		Name:                "Management operation integration",
		BaseURL:             "https://management-operation.example.invalid",
		Enabled:             true,
		VerifyTLS:           true,
		TimeoutMS:           8000,
		CollectionIntervalS: 60,
		Status:              domain.HealthHealthy,
		ConfigRevision:      1,
		CreatedAt:           now,
		UpdatedAt:           now,
	}, nil); err != nil {
		t.Fatalf("create instance: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO external_resources (
			id, instance_id, kind, external_id, display_name, status,
			attributes, first_seen_at, last_seen_at
		)
		VALUES ($1, $2, 'channel', '7', 'Primary channel', 'enabled', '{}', $3, $3)`,
		resourceID, instanceID, now); err != nil {
		t.Fatalf("insert resource: %v", err)
	}

	operation := domain.ManagementOperation{
		ID:          operationID,
		InstanceID:  instanceID,
		ResourceID:  resourceID,
		Actor:       "relayctl-local",
		Action:      "channel.balance.refresh",
		ActionLabel: "刷新余额",
		StartedAt:   now,
	}
	if err := dataStore.StartManagementOperation(ctx, operation); err != nil {
		t.Fatalf("start operation: %v", err)
	}
	concurrent := operation
	concurrent.ID = "5a3f4139-f73e-49b0-9583-a2fcfbb45df1"
	if err := dataStore.StartManagementOperation(ctx, concurrent); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected running resource conflict, got %v", err)
	}
	httpStatus := 200
	changed := true
	balance := 23.5
	if err := dataStore.CompleteManagementOperation(ctx, domain.ManagementOperationCompletion{
		OperationID: operationID,
		Status:      domain.ManagementOperationSucceeded,
		HTTPStatus:  &httpStatus,
		FinishedAt:  now.Add(750 * time.Millisecond),
		Result: domain.ManagementActionResult{
			Changed:     &changed,
			Balance:     &balance,
			BalanceUnit: "USD",
			BalanceUSD:  &balance,
		},
	}); err != nil {
		t.Fatalf("complete operation: %v", err)
	}
	if err := dataStore.CompleteManagementOperation(ctx, domain.ManagementOperationCompletion{
		OperationID: operationID,
		Status:      domain.ManagementOperationFailed,
		FinishedAt:  now.Add(time.Second),
		ErrorCode:   "duplicate_completion",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected duplicate completion conflict, got %v", err)
	}

	operations, err := dataStore.ListManagementOperations(ctx, resourceID, 100)
	if err != nil || len(operations) != 1 {
		t.Fatalf("list operations: operations=%+v err=%v", operations, err)
	}
	stored := operations[0]
	if stored.Status != domain.ManagementOperationSucceeded || stored.HTTPStatus == nil || *stored.HTTPStatus != 200 ||
		stored.DurationMS == nil || *stored.DurationMS != 750 || stored.Result.Changed == nil || !*stored.Result.Changed ||
		stored.Result.Balance == nil || *stored.Result.Balance != 23.5 || stored.Result.BalanceUnit != "USD" ||
		stored.Result.BalanceUSD == nil || *stored.Result.BalanceUSD != 23.5 {
		t.Fatalf("unexpected stored operation: %+v", stored)
	}

	readRecovered := operation
	readRecovered.ID = "2ef2117f-85b0-4f83-af35-e997a605ef86"
	readRecovered.StartedAt = now.Add(-managementOperationStaleAfter - 2*time.Second)
	if err := dataStore.StartManagementOperation(ctx, readRecovered); err != nil {
		t.Fatalf("start read-recovered operation: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE management_operations SET result = '{"changed":true}'::jsonb WHERE id = $1`, readRecovered.ID); err != nil {
		t.Fatalf("seed abandoned operation result: %v", err)
	}
	operations, err = dataStore.ListManagementOperations(ctx, resourceID, 100)
	if err != nil {
		t.Fatalf("recover operation while listing: %v", err)
	}
	var recoveredOnRead bool
	for _, candidate := range operations {
		if candidate.ID != readRecovered.ID {
			continue
		}
		recoveredOnRead = candidate.Status == domain.ManagementOperationFailed &&
			candidate.ErrorCode == "operation_abandoned" && candidate.FinishedAt != nil &&
			candidate.DurationMS != nil && *candidate.DurationMS >= managementOperationStaleAfter.Milliseconds() &&
			candidate.Result == (domain.ManagementActionResult{})
	}
	if !recoveredOnRead {
		t.Fatalf("list did not recover abandoned operation: %+v", operations)
	}

	abandoned := operation
	abandoned.ID = "119390f8-f084-4ce7-b142-8e0c94ae91b0"
	abandoned.StartedAt = now.Add(-managementOperationStaleAfter - time.Second)
	if err := dataStore.StartManagementOperation(ctx, abandoned); err != nil {
		t.Fatalf("start abandoned operation: %v", err)
	}
	replacement := operation
	replacement.ID = "7cccf7d6-987a-4813-af00-255eab39e893"
	replacement.StartedAt = now
	if err := dataStore.StartManagementOperation(ctx, replacement); err != nil {
		t.Fatalf("recover abandoned operation: %v", err)
	}
	if err := dataStore.CompleteManagementOperation(ctx, domain.ManagementOperationCompletion{
		OperationID: replacement.ID,
		Status:      domain.ManagementOperationSucceeded,
		FinishedAt:  now.Add(time.Second),
	}); err != nil {
		t.Fatalf("complete replacement operation: %v", err)
	}
	operations, err = dataStore.ListManagementOperations(ctx, resourceID, 100)
	if err != nil || len(operations) != 4 {
		t.Fatalf("list recovered operations: operations=%+v err=%v", operations, err)
	}
	var recovered bool
	for _, candidate := range operations {
		if candidate.ID == abandoned.ID {
			recovered = candidate.Status == domain.ManagementOperationFailed && candidate.ErrorCode == "operation_abandoned"
		}
	}
	if !recovered {
		t.Fatalf("abandoned operation was not marked failed: %+v", operations)
	}

	if err := dataStore.DeleteInstance(ctx, instanceID); err != nil {
		t.Fatalf("delete instance: %v", err)
	}
	var operationCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM management_operations WHERE id = $1`, operationID).Scan(&operationCount); err != nil {
		t.Fatalf("count cascaded operations: %v", err)
	}
	if operationCount != 0 {
		t.Fatalf("management operation was not cascade deleted: %d", operationCount)
	}
}
