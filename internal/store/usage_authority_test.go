package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMemoryManagedUsageAuthorityPreventsDoubleCounting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataStore := NewMemory()
	now := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	manager := createMemoryUsageAuthorityInstance(t, dataStore, "cpamp-authority", domain.PlatformCPAMP, "CPAMP")
	target := createMemoryUsageAuthorityInstance(t, dataStore, "cpa-managed", domain.PlatformCLIProxyAPI, "CLIProxyAPI")
	relation, err := dataStore.CreateTopologyRelation(ctx, domain.TopologyRelation{
		ID: "usage-authority", Type: domain.TopologyRelationManages,
		SourceInstanceID: manager.ID, TargetInstanceID: target.ID, Enabled: true,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	dataStore.mu.Lock()
	dataStore.usage["manager"] = authorityUsageBucket(manager.ID, domain.CollectionStreamUsage, now, 11, "cpamp")
	dataStore.usage["target"] = authorityUsageBucket(target.ID, "cliproxyapi_api_key_usage", now, 23, "openai")
	dataStore.mu.Unlock()

	filter := domain.UsageFilter{
		Layer: domain.MeasurementUpstream, From: now.Add(-time.Hour), To: now.Add(time.Hour),
		PreviousFrom: now.Add(-2 * time.Hour), PreviousTo: now.Add(-time.Hour),
	}
	report, err := dataStore.AggregateUsage(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	if report.Summaries[1].Attempts != 11 || len(report.Sources) != 1 || report.Sources[0].InstanceID != manager.ID {
		t.Fatalf("managed target was double-counted: %+v", report)
	}
	breakdownFilter := domain.UsageBreakdownFilter{
		Layer: domain.MeasurementUpstream, Dimension: "provider", Metric: "attempts", Limit: 10,
		From: filter.From, To: filter.To, PreviousFrom: filter.PreviousFrom, PreviousTo: filter.PreviousTo,
	}
	breakdown, err := dataStore.AggregateUsageBreakdown(ctx, breakdownFilter)
	if err != nil {
		t.Fatal(err)
	}
	if breakdown.State != "unavailable" || len(breakdown.Items) != 0 {
		t.Fatalf("managed target leaked into global breakdown: %+v", breakdown)
	}

	filter.InstanceID = target.ID
	report, err = dataStore.AggregateUsage(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	if report.Summaries[1].Attempts != 23 || len(report.Sources) != 1 || report.Sources[0].InstanceID != target.ID {
		t.Fatalf("explicit target inspection did not return raw usage: %+v", report)
	}
	breakdownFilter.InstanceID = target.ID
	breakdown, err = dataStore.AggregateUsageBreakdown(ctx, breakdownFilter)
	if err != nil {
		t.Fatal(err)
	}
	if breakdown.State != "available" || breakdown.CurrentTotal.Attempts != 23 {
		t.Fatalf("explicit target breakdown was not available: %+v", breakdown)
	}

	relation.Enabled = false
	relation.UpdatedAt = now.Add(time.Minute)
	if _, err := dataStore.UpdateTopologyRelation(ctx, relation); err != nil {
		t.Fatal(err)
	}
	filter.InstanceID = ""
	report, err = dataStore.AggregateUsage(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	if report.Summaries[1].Attempts != 34 || len(report.Sources) != 2 {
		t.Fatalf("disabled manages relation still affected usage: %+v", report)
	}
	breakdownFilter.InstanceID = ""
	breakdown, err = dataStore.AggregateUsageBreakdown(ctx, breakdownFilter)
	if err != nil {
		t.Fatal(err)
	}
	if breakdown.State != "available" || breakdown.CurrentTotal.Attempts != 23 {
		t.Fatalf("disabled manages relation still affected breakdown: %+v", breakdown)
	}
}

func TestPostgresManagedUsageAuthorityPreventsDoubleCounting(t *testing.T) {
	databaseURL := os.Getenv("APIM_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("APIM_TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	dataStore := NewPostgres(pool)
	// Use a deterministic future window so this test remains isolated even when
	// APIM_TEST_DATABASE_URL points at a populated local development database.
	now := time.Date(2096, 7, 15, 12, 0, 0, 0, time.UTC)
	manager := postgresUsageAuthorityInstance("4a8c3621-95c2-4d9d-b265-79fc16a51001", domain.PlatformCPAMP, "CPAMP authority", now)
	target := postgresUsageAuthorityInstance("4a8c3621-95c2-4d9d-b265-79fc16a51002", domain.PlatformCLIProxyAPI, "CPA managed", now)
	for _, instance := range []domain.Instance{manager, target} {
		_ = dataStore.DeleteInstance(ctx, instance.ID)
		if _, err := dataStore.CreateInstance(ctx, instance, nil); err != nil {
			t.Fatalf("create %s: %v", instance.Name, err)
		}
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = dataStore.DeleteInstance(cleanupCtx, manager.ID)
		_ = dataStore.DeleteInstance(cleanupCtx, target.ID)
	})
	relation, err := dataStore.CreateTopologyRelation(ctx, domain.TopologyRelation{
		ID: "4a8c3621-95c2-4d9d-b265-79fc16a51003", Type: domain.TopologyRelationManages,
		SourceInstanceID: manager.ID, TargetInstanceID: target.ID, Enabled: true,
		TrafficSharePercent: 100, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := completePostgresUsageCollection(ctx, pool, dataStore, manager, "authority-manager", domain.UsageCollection{
		Buckets: []domain.UsageBucket{authorityUsageBucket(manager.ID, domain.CollectionStreamUsage, now, 11, "cpamp")}, CollectedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := completePostgresUsageCollection(ctx, pool, dataStore, target, "authority-target", domain.UsageCollection{
		Buckets: []domain.UsageBucket{authorityUsageBucket(target.ID, "cliproxyapi_api_key_usage", now, 23, "openai")}, CollectedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	filter := domain.UsageFilter{
		Layer: domain.MeasurementUpstream, From: now.Add(-time.Hour), To: now.Add(time.Hour),
		PreviousFrom: now.Add(-2 * time.Hour), PreviousTo: now.Add(-time.Hour),
	}
	report, err := dataStore.AggregateUsage(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	managerSource, managerExists := usageSourceForInstance(report.Sources, manager.ID)
	_, targetExists := usageSourceForInstance(report.Sources, target.ID)
	if report.Summaries[1].Attempts != 11 || !managerExists || managerSource.Current.Attempts != 11 || targetExists {
		t.Fatalf("PostgreSQL managed target was double-counted: %+v", report)
	}
	breakdownFilter := domain.UsageBreakdownFilter{
		Layer: domain.MeasurementUpstream, Dimension: "provider", Metric: "attempts", Limit: 10,
		From: filter.From, To: filter.To, PreviousFrom: filter.PreviousFrom, PreviousTo: filter.PreviousTo,
	}
	breakdown, err := dataStore.AggregateUsageBreakdown(ctx, breakdownFilter)
	if err != nil {
		t.Fatal(err)
	}
	if len(breakdown.Items) != 0 || breakdown.CurrentTotal.Attempts != 0 {
		t.Fatalf("PostgreSQL managed target leaked into global breakdown: %+v", breakdown)
	}

	filter.InstanceID = target.ID
	report, err = dataStore.AggregateUsage(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	if report.Summaries[1].Attempts != 23 || len(report.Sources) != 1 || report.Sources[0].InstanceID != target.ID {
		t.Fatalf("PostgreSQL explicit target inspection failed: %+v", report)
	}
	relation.Enabled = false
	relation.UpdatedAt = now.Add(time.Minute)
	if _, err := dataStore.UpdateTopologyRelation(ctx, relation); err != nil {
		t.Fatal(err)
	}
	filter.InstanceID = ""
	report, err = dataStore.AggregateUsage(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	managerSource, managerExists = usageSourceForInstance(report.Sources, manager.ID)
	targetSource, targetExists := usageSourceForInstance(report.Sources, target.ID)
	if report.Summaries[1].Attempts != 34 || !managerExists || !targetExists ||
		managerSource.Current.Attempts != 11 || targetSource.Current.Attempts != 23 {
		t.Fatalf("disabled PostgreSQL manages relation still affected usage: %+v", report)
	}
	breakdown, err = dataStore.AggregateUsageBreakdown(ctx, breakdownFilter)
	if err != nil {
		t.Fatal(err)
	}
	if breakdown.State != "available" || breakdown.CurrentTotal.Attempts != 23 {
		t.Fatalf("disabled PostgreSQL manages relation still affected breakdown: %+v", breakdown)
	}
}

func usageSourceForInstance(sources []domain.UsageSourceSummary, instanceID string) (domain.UsageSourceSummary, bool) {
	for _, source := range sources {
		if source.InstanceID == instanceID {
			return source, true
		}
	}
	return domain.UsageSourceSummary{}, false
}

func postgresUsageAuthorityInstance(id string, kind domain.PlatformKind, name string, now time.Time) domain.Instance {
	return domain.Instance{
		ID: id, Kind: kind, MeasurementLayer: domain.MeasurementUpstream, Name: name,
		BaseURL: "https://" + id + ".example.test", Enabled: true, VerifyTLS: true,
		TimeoutMS: 8000, CollectionIntervalS: 60, Status: domain.HealthHealthy,
		ConfigRevision: 1, CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
	}
}

func createMemoryUsageAuthorityInstance(t *testing.T, dataStore *Memory, id string, kind domain.PlatformKind, name string) domain.Instance {
	t.Helper()
	now := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC)
	instance, err := dataStore.CreateInstance(context.Background(), domain.Instance{
		ID: id, Kind: kind, MeasurementLayer: domain.MeasurementUpstream, Name: name,
		BaseURL: "https://" + id + ".example.test", Enabled: true, VerifyTLS: true,
		TimeoutMS: 8000, CollectionIntervalS: 60, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return instance
}

func authorityUsageBucket(instanceID, source string, now time.Time, attempts int64, provider string) domain.UsageBucket {
	return domain.UsageBucket{
		InstanceID: instanceID, MeasurementLayer: domain.MeasurementUpstream,
		SourceStream: source, SourceKey: instanceID, BucketStart: now.Add(-30 * time.Minute), BucketEnd: now,
		Attempts: attempts, Successes: attempts, TotalTokens: attempts * 100,
		AvailableMetrics: []string{"attempts", "successes", "total_tokens"},
		Dimensions:       map[string]any{"provider": provider}, QualityFlags: map[string]any{}, SourceNativeUnits: map[string]any{},
	}
}
