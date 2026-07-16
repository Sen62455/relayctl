package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestMemoryTenantBudgetDerivesResourceIdentityAndEnforcesRevision(t *testing.T) {
	memory := NewMemory()
	memory.instances["instance-1"] = domain.Instance{ID: "instance-1", Name: "NewAPI", Kind: domain.PlatformNewAPI}
	memory.resources["instance-1:tenant_user:42"] = domain.ExternalResource{
		ID: "resource-1", InstanceID: "instance-1", Kind: domain.TenantResourceUser, ExternalID: "42", DisplayName: "Tenant 42",
	}
	now := time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC)
	created, err := memory.UpsertTenantBudget(context.Background(), domain.TenantBudget{
		ResourceID: "resource-1", AmountMicrounits: 10_000_000, Currency: "USD", Period: "monthly", WarningPercent: 80, UpdatedBy: "operator", UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.InstanceID != "instance-1" || created.TenantExternalID != "42" || created.Revision != 1 {
		t.Fatalf("budget identity was not derived from resource: %+v", created)
	}
	updated, err := memory.UpsertTenantBudget(context.Background(), domain.TenantBudget{
		ResourceID: "resource-1", AmountMicrounits: 20_000_000, Currency: "USD", Period: "monthly", WarningPercent: 75, Revision: 1, UpdatedBy: "operator", UpdatedAt: now.Add(time.Minute),
	})
	if err != nil || updated.Revision != 2 {
		t.Fatalf("budget revision update failed: %+v err=%v", updated, err)
	}
	_, err = memory.UpsertTenantBudget(context.Background(), domain.TenantBudget{
		ResourceID: "resource-1", AmountMicrounits: 30_000_000, Currency: "USD", Period: "monthly", WarningPercent: 75, Revision: 1, UpdatedBy: "operator", UpdatedAt: now.Add(2 * time.Minute),
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("stale tenant budget revision was accepted: %v", err)
	}
}
