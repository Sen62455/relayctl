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

func TestPostgresTenantBudgetAndApprovalConcurrency(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect to postgres: %v", err)
	}
	defer pool.Close()

	dataStore := NewPostgres(pool)
	instanceID := "9d53e427-79a0-4d38-b09f-a3cae9280f61"
	resourceID := "ef021ae5-0d17-4cf4-a4c4-aa3793280615"
	now := time.Now().UTC().Truncate(time.Microsecond)
	_ = dataStore.DeleteInstance(ctx, instanceID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = dataStore.DeleteInstance(cleanupCtx, instanceID)
	})

	_, err = dataStore.CreateInstance(ctx, domain.Instance{
		ID: instanceID, Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge,
		Name: "Tenant billing integration", BaseURL: "https://tenant-billing-integration.example.invalid",
		Enabled: true, VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60,
		Status: domain.HealthHealthy, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}, nil)
	if err != nil {
		t.Fatalf("create instance: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO external_resources (
			id, instance_id, kind, external_id, display_name, status,
			attributes, first_seen_at, last_seen_at
		) VALUES ($1, $2, 'tenant_user', '42', 'Tenant 42', 'active',
			'{"currency":"USD"}'::jsonb, $3, $3)`, resourceID, instanceID, now); err != nil {
		t.Fatalf("create tenant resource: %v", err)
	}

	createdBudget, err := dataStore.UpsertTenantBudget(ctx, domain.TenantBudget{
		ResourceID: resourceID, AmountMicrounits: 10_000_000, Currency: "USD",
		Period: "monthly", WarningPercent: 80, UpdatedBy: "integration", UpdatedAt: now,
	})
	if err != nil || createdBudget.Revision != 1 || createdBudget.InstanceID != instanceID || createdBudget.TenantExternalID != "42" {
		t.Fatalf("unexpected created budget: %+v err=%v", createdBudget, err)
	}

	type budgetResult struct {
		budget domain.TenantBudget
		err    error
	}
	budgetResults := make(chan budgetResult, 2)
	for _, amount := range []int64{20_000_000, 30_000_000} {
		amount := amount
		go func() {
			budget, updateErr := dataStore.UpsertTenantBudget(ctx, domain.TenantBudget{
				ResourceID: resourceID, AmountMicrounits: amount, Currency: "USD",
				Period: "monthly", WarningPercent: 75, Revision: 1,
				UpdatedBy: "integration", UpdatedAt: now.Add(time.Second),
			})
			budgetResults <- budgetResult{budget: budget, err: updateErr}
		}()
	}
	succeededBudgets, conflictedBudgets := 0, 0
	for range 2 {
		result := <-budgetResults
		switch {
		case result.err == nil && result.budget.Revision == 2:
			succeededBudgets++
		case errors.Is(result.err, ErrConflict):
			conflictedBudgets++
		default:
			t.Fatalf("unexpected concurrent budget result: %+v err=%v", result.budget, result.err)
		}
	}
	if succeededBudgets != 1 || conflictedBudgets != 1 {
		t.Fatalf("budget revision guard failed: succeeded=%d conflicted=%d", succeededBudgets, conflictedBudgets)
	}

	makeApproval := func(id string, requestedAt time.Time) domain.ManagementApproval {
		return domain.ManagementApproval{
			ID: id, InstanceID: instanceID, ResourceID: resourceID,
			ResourceName: "Tenant 42", FormID: "user-quota", FormLabel: "用户额度",
			RequestedBy: "integration", ExpectedRevision: "revision-1",
			Values: map[string]any{"quotaUsd": 25.0},
			Preview: domain.ManagementMutationPreview{
				FormID: "user-quota", ActionLabel: "用户额度", Revision: "revision-1", Changed: true,
				ChangedFields: []string{"quotaUsd"}, Before: map[string]any{"quotaUsd": 10.0},
				After: map[string]any{"quotaUsd": 25.0}, Impact: map[string]any{"approvalRequired": true},
				Warnings: []string{},
			},
			RequestedAt: requestedAt,
		}
	}

	type approvalResult struct {
		approval domain.ManagementApproval
		err      error
	}
	approvalResults := make(chan approvalResult, 2)
	for _, id := range []string{"7bd0e926-233d-48d5-8c4d-a5268de84510", "cc3d942c-a534-4e55-aef0-b4a70df85ed3"} {
		id := id
		go func() {
			approval, createErr := dataStore.CreateManagementApproval(ctx, makeApproval(id, now.Add(2*time.Second)))
			approvalResults <- approvalResult{approval: approval, err: createErr}
		}()
	}
	var openApproval domain.ManagementApproval
	succeededApprovals, conflictedApprovals := 0, 0
	for range 2 {
		result := <-approvalResults
		switch {
		case result.err == nil:
			succeededApprovals++
			openApproval = result.approval
		case errors.Is(result.err, ErrConflict):
			conflictedApprovals++
		default:
			t.Fatalf("unexpected concurrent approval result: %+v err=%v", result.approval, result.err)
		}
	}
	if succeededApprovals != 1 || conflictedApprovals != 1 || len(openApproval.Timeline) != 1 {
		t.Fatalf("open approval uniqueness failed: succeeded=%d conflicted=%d approval=%+v", succeededApprovals, conflictedApprovals, openApproval)
	}

	rejected, err := dataStore.DecideManagementApproval(ctx, openApproval.ID, domain.ManagementApprovalRejected, "reviewer", now.Add(3*time.Second))
	if err != nil || rejected.Status != domain.ManagementApprovalRejected || len(rejected.Timeline) != 2 {
		t.Fatalf("reject approval: %+v err=%v", rejected, err)
	}

	nextApproval, err := dataStore.CreateManagementApproval(ctx, makeApproval("8791d6d3-9c4d-48ce-a49b-5c9ead58464d", now.Add(4*time.Second)))
	if err != nil {
		t.Fatalf("create approval after terminal decision: %v", err)
	}
	approved, err := dataStore.DecideManagementApproval(ctx, nextApproval.ID, domain.ManagementApprovalApproved, "reviewer", now.Add(5*time.Second))
	if err != nil || approved.Status != domain.ManagementApprovalApproved {
		t.Fatalf("approve management approval: %+v err=%v", approved, err)
	}
	executing, err := dataStore.BeginManagementApprovalExecution(ctx, nextApproval.ID, "reviewer", now.Add(6*time.Second))
	if err != nil || executing.Status != domain.ManagementApprovalExecuting {
		t.Fatalf("begin management approval: %+v err=%v", executing, err)
	}
	completed, err := dataStore.CompleteManagementApproval(ctx, domain.ManagementApprovalCompletion{
		ID: nextApproval.ID, Status: domain.ManagementApprovalSucceeded, Actor: "reviewer",
		Result: map[string]any{"changed": true}, FinishedAt: now.Add(7 * time.Second),
	})
	if err != nil || completed.Status != domain.ManagementApprovalSucceeded || completed.Revision != 4 || len(completed.Timeline) != 4 {
		t.Fatalf("complete management approval: %+v err=%v", completed, err)
	}
	if _, err := dataStore.DecideManagementApproval(ctx, nextApproval.ID, domain.ManagementApprovalRejected, "reviewer", now.Add(8*time.Second)); !errors.Is(err, ErrConflict) {
		t.Fatalf("terminal approval accepted another decision: %v", err)
	}
}
