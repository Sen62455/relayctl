package application

import (
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestBuildTenantOperationsReportAttributesRevenueCostBudgetAndBurnRate(t *testing.T) {
	to := time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC)
	from := to.AddDate(0, 0, -30)
	resources := []domain.ExternalResource{
		{ID: "tenant-resource", InstanceID: "instance-1", Kind: domain.TenantResourceUser, ExternalID: "42", DisplayName: "Acme", Status: "active", Attributes: map[string]any{"balanceMicrounits": int64(7_000_000), "currency": "USD"}, LastSeenAt: to.Add(-time.Hour)},
		{ID: "token-resource", InstanceID: "instance-1", Kind: domain.TenantResourceToken, ExternalID: "9", DisplayName: "Production", Status: "active", Attributes: map[string]any{"tenantExternalId": "42"}, LastSeenAt: to.Add(-time.Hour)},
		{ID: "subscription-resource", InstanceID: "instance-1", Kind: domain.TenantResourceSubscription, ExternalID: "3", DisplayName: "Subscription 3", Status: "active", Attributes: map[string]any{"tenantExternalId": "42"}, LastSeenAt: to.Add(-time.Hour)},
	}
	signals := []domain.TenantEconomicSignal{{
		InstanceID: "instance-1", TenantExternalID: "42", CredentialID: "9", Source: domain.TenantSourceDaily,
		BucketStart: to.AddDate(0, 0, -1), BucketEnd: to, Requests: 100, Errors: 10,
		ChargeMicrounits: 10_000_000, CostMicrounits: 6_000_000, ChargeAvailable: true, CostAvailable: true, Currency: "USD",
	}}
	budgets := []domain.TenantBudget{{
		ResourceID: "tenant-resource", InstanceID: "instance-1", TenantExternalID: "42",
		AmountMicrounits: 8_000_000, Currency: "USD", Period: "rolling_30d", WarningPercent: 80, Revision: 1,
	}}
	report := buildTenantOperationsReport(
		domain.TenantOperationsFilter{From: from, To: to}, to,
		[]domain.Instance{{ID: "instance-1", Name: "NewAPI", Kind: domain.PlatformNewAPI}}, resources, budgets, signals,
		[]domain.ManagementApproval{{Status: domain.ManagementApprovalPending}},
	)
	if report.Summary.Tenants != 1 || report.Summary.Credentials != 1 || report.Summary.ActiveSubscriptions != 1 || report.Summary.PendingApprovals != 1 || report.Summary.BudgetsAtRisk != 1 {
		t.Fatalf("unexpected tenant summary counts: %+v", report.Summary)
	}
	if report.Summary.Revenue.Microunits != 10_000_000 || report.Summary.Cost.Microunits != 6_000_000 || report.Summary.GrossMargin.Microunits != 4_000_000 {
		t.Fatalf("unexpected financial attribution: %+v", report.Summary)
	}
	if len(report.Tenants) != 1 {
		t.Fatalf("unexpected tenant rows: %+v", report.Tenants)
	}
	tenant := report.Tenants[0]
	if tenant.ErrorRatePercent == nil || *tenant.ErrorRatePercent != 10 || tenant.GrossMarginPercent == nil || *tenant.GrossMarginPercent != 40 {
		t.Fatalf("unexpected tenant rates: %+v", tenant)
	}
	if tenant.Budget == nil || tenant.Budget.State != "exceeded" || tenant.Budget.UtilizationPercent == nil || *tenant.Budget.UtilizationPercent != 125 {
		t.Fatalf("unexpected budget state: %+v", tenant.Budget)
	}
	if tenant.BurnRate7dMicrounits == nil || *tenant.BurnRate7dMicrounits != 10_000_000/7 || tenant.EstimatedExhaustionAt == nil {
		t.Fatalf("burn-rate or exhaustion forecast missing: %+v", tenant)
	}
	if len(report.Catalog) != 3 || len(report.Coverage) != 1 {
		t.Fatalf("catalog or coverage missing: catalog=%+v coverage=%+v", report.Catalog, report.Coverage)
	}
}
