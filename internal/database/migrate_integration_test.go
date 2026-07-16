package database

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestMigratorIntegration(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	database, err := Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(database.Close)

	if err := database.Migrate(ctx); err != nil {
		t.Fatalf("first Migrate() error = %v", err)
	}
	if err := database.Ready(ctx); err != nil {
		t.Fatalf("Ready() after migration error = %v", err)
	}
	if err := database.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate() error = %v", err)
	}

	var approvalIndexExists, duplicateBudgetIndexExists bool
	if err := database.Pool().QueryRow(ctx, `
		SELECT to_regclass('public.management_approvals_instance_status_requested_idx') IS NOT NULL,
			to_regclass('public.tenant_budgets_instance_idx') IS NOT NULL`,
	).Scan(&approvalIndexExists, &duplicateBudgetIndexExists); err != nil {
		t.Fatalf("inspect tenant billing indexes: %v", err)
	}
	if !approvalIndexExists || duplicateBudgetIndexExists {
		t.Fatalf("unexpected tenant billing indexes: approval=%v duplicateBudget=%v", approvalIndexExists, duplicateBudgetIndexExists)
	}
	var adminCanManageUsers bool
	if err := database.Pool().QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM auth_role_permissions
			WHERE role_id = 'admin' AND permission_id = 'users.manage'
		)`,
	).Scan(&adminCanManageUsers); err != nil {
		t.Fatalf("inspect administrator permissions: %v", err)
	}
	if !adminCanManageUsers {
		t.Fatal("administrator cannot manage non-owner users")
	}
}
