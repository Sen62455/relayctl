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

func TestPostgresCollectionLifecycle(t *testing.T) {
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
	t.Cleanup(pool.Close)
	dataStore := NewPostgres(pool)

	instance := domain.Instance{
		ID:                  "37bea755-f69a-47d1-9ddd-cc853ad6dce1",
		Kind:                domain.PlatformSub2API,
		MeasurementLayer:    domain.MeasurementUpstream,
		Name:                "Sub2API collection integration",
		BaseURL:             "https://sub2api-collection.example.invalid",
		Enabled:             true,
		VerifyTLS:           true,
		TimeoutMS:           8000,
		CollectionIntervalS: 60,
		Status:              domain.HealthHealthy,
		ConfigRevision:      1,
		CreatedAt:           time.Now().UTC().Add(-time.Minute),
		UpdatedAt:           time.Now().UTC().Add(-time.Minute),
	}
	_ = dataStore.DeleteInstance(ctx, instance.ID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = dataStore.DeleteInstance(cleanupCtx, instance.ID)
	})
	if _, err := dataStore.CreateInstance(ctx, instance, nil); err != nil {
		t.Fatalf("create instance: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE collector_states
		SET next_run_at = now() + interval '1 hour', lease_owner = NULL, lease_until = NULL
		WHERE instance_id = $1`, instance.ID); err != nil {
		t.Fatalf("prepare collector states: %v", err)
	}

	firstCollectedAt := time.Now().UTC().Truncate(time.Microsecond)
	resourceJob := claimIntegrationJob(t, ctx, dataStore, instance.ID, domain.CollectionStreamResources)
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job:        resourceJob,
		Worker:     resourceJob.LeaseOwner,
		StartedAt:  firstCollectedAt.Add(-time.Second),
		FinishedAt: firstCollectedAt,
		Resources: &domain.ResourceCollection{
			Kind:        "account",
			CollectedAt: firstCollectedAt,
			ETag:        `"resources-v1"`,
			Resources: []domain.ExternalResource{
				{Kind: "account", ExternalID: "1", DisplayName: "Alpha", Status: "active", Attributes: map[string]any{"schedulable": true}},
				{Kind: "account", ExternalID: "2", DisplayName: "Beta", Status: "active", Attributes: map[string]any{"schedulable": false}},
			},
		},
	}); err != nil {
		t.Fatalf("complete first resource snapshot: %v", err)
	}
	page, err := dataStore.ListResources(ctx, domain.ResourceFilter{InstanceID: instance.ID, Limit: 10})
	if err != nil || page.Total != 2 || len(page.Items) != 2 {
		t.Fatalf("unexpected first resource page: %+v err=%v", page, err)
	}
	if page.Summary.Available != 1 || page.Summary.Unavailable != 1 || page.Summary.Attention != 1 || page.Pagination.Total != 2 {
		t.Fatalf("unexpected resource monitoring metadata: %+v", page)
	}
	if page.Items[1].Assessment.Availability != "unavailable" || !hasString(page.Items[1].Assessment.Reasons, "not_schedulable") {
		t.Fatalf("unexpected resource assessment reason: %+v", page.Items[1].Assessment)
	}
	detail, err := dataStore.GetResourceDetail(ctx, page.Items[0].ID)
	if err != nil || detail.Instance.ID != instance.ID || detail.CollectionStream == nil || detail.CollectionStream.State != "fresh" {
		t.Fatalf("unexpected resource detail: %+v err=%v", detail, err)
	}
	streams, err := dataStore.ListCollectionStreams(ctx, domain.CollectionStreamFilter{InstanceID: instance.ID, Stream: domain.CollectionStreamResources})
	if err != nil || len(streams) != 1 || streams[0].LatestRun == nil || streams[0].LatestRun.Status != "succeeded" {
		t.Fatalf("unexpected collection stream monitoring: %+v err=%v", streams, err)
	}

	secondCollectedAt := firstCollectedAt.Add(time.Minute)
	resourceJob = claimIntegrationJob(t, ctx, dataStore, instance.ID, domain.CollectionStreamResources)
	if resourceJob.ETag != `"resources-v1"` {
		t.Fatalf("resource ETag was not retained: %+v", resourceJob)
	}
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job:        resourceJob,
		Worker:     resourceJob.LeaseOwner,
		StartedAt:  secondCollectedAt.Add(-time.Second),
		FinishedAt: secondCollectedAt,
		Resources: &domain.ResourceCollection{
			Kind:        "account",
			CollectedAt: secondCollectedAt,
			ETag:        `"resources-v2"`,
			Resources: []domain.ExternalResource{
				{Kind: "account", ExternalID: "1", DisplayName: "Alpha updated", Status: "active", Attributes: map[string]any{"schedulable": true}},
			},
		},
	}); err != nil {
		t.Fatalf("complete second resource snapshot: %v", err)
	}
	active, err := dataStore.ListResources(ctx, domain.ResourceFilter{InstanceID: instance.ID, Limit: 10})
	if err != nil || active.Total != 1 || active.Items[0].DisplayName != "Alpha updated" {
		t.Fatalf("unexpected active resources: %+v err=%v", active, err)
	}
	if active.Summary.Total != 1 || active.Summary.Retired != 1 {
		t.Fatalf("resource summary mixed active and retired totals: %+v", active.Summary)
	}
	all, err := dataStore.ListResources(ctx, domain.ResourceFilter{InstanceID: instance.ID, IncludeDeleted: true, Limit: 10})
	if err != nil || all.Total != 2 {
		t.Fatalf("unexpected complete resource page: %+v err=%v", all, err)
	}
	var retired bool
	for _, resource := range all.Items {
		if resource.ExternalID == "2" {
			retired = resource.DeletedAt != nil
		}
	}
	if !retired {
		t.Fatalf("missing resource was not soft deleted: %+v", all.Items)
	}

	resourceJob = claimIntegrationJob(t, ctx, dataStore, instance.ID, domain.CollectionStreamResources)
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job:        resourceJob,
		Worker:     resourceJob.LeaseOwner,
		StartedAt:  secondCollectedAt,
		FinishedAt: secondCollectedAt.Add(time.Second),
		Resources:  &domain.ResourceCollection{Kind: "account", ETag: `"resources-v2"`, NotModified: true},
	}); err != nil {
		t.Fatalf("complete not-modified resource snapshot: %v", err)
	}
	unchanged, err := dataStore.ListResources(ctx, domain.ResourceFilter{InstanceID: instance.ID, IncludeDeleted: true, Limit: 10})
	if err != nil || unchanged.Total != 2 {
		t.Fatalf("304 changed resources: %+v err=%v", unchanged, err)
	}

	bucketStart := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)
	usageJob := claimIntegrationJob(t, ctx, dataStore, instance.ID, domain.CollectionStreamUsage)
	usageCollection := domain.UsageCollection{
		CollectedAt: time.Now().UTC(),
		ETag:        `"usage-v1"`,
		Buckets: []domain.UsageBucket{{
			MeasurementLayer:  domain.MeasurementUpstream,
			SourceStream:      domain.CollectionStreamUsage,
			SourceKey:         "2026-07-13",
			BucketStart:       bucketStart,
			BucketEnd:         bucketStart.Add(24 * time.Hour),
			Attempts:          10,
			InputTokens:       100,
			TotalTokens:       150,
			CostMicrounits:    500_000,
			Currency:          "USD",
			SourceNativeUnits: map[string]any{},
			AvailableMetrics:  []string{"attempts"},
			QualityFlags:      map[string]any{},
			Dimensions:        map[string]any{"granularity": "day"},
		}},
	}
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job: usageJob, Worker: usageJob.LeaseOwner, StartedAt: time.Now().Add(-time.Second), FinishedAt: time.Now(), Usage: &usageCollection,
	}); err != nil {
		t.Fatalf("complete usage collection: %v", err)
	}
	usageCollection.Buckets[0].Attempts = 12
	usageCollection.Buckets[0].MergeMaxCounters = true
	usageJob = claimIntegrationJob(t, ctx, dataStore, instance.ID, domain.CollectionStreamUsage)
	if usageJob.ETag != `"usage-v1"` {
		t.Fatalf("usage ETag was not retained: %+v", usageJob)
	}
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job: usageJob, Worker: usageJob.LeaseOwner, StartedAt: time.Now().Add(-time.Second), FinishedAt: time.Now(), Usage: &usageCollection,
	}); err != nil {
		t.Fatalf("replay usage collection: %v", err)
	}
	usageCollection.Buckets[0].Attempts = 8
	usageJob = claimIntegrationJob(t, ctx, dataStore, instance.ID, domain.CollectionStreamUsage)
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job: usageJob, Worker: usageJob.LeaseOwner, StartedAt: time.Now().Add(-time.Second), FinishedAt: time.Now(), Usage: &usageCollection,
	}); err != nil {
		t.Fatalf("replay lower monotonic usage collection: %v", err)
	}
	buckets, err := dataStore.ListUsageBuckets(ctx, domain.UsageFilter{
		InstanceID: instance.ID,
		From:       bucketStart,
		To:         bucketStart.Add(24 * time.Hour),
	})
	if err != nil || len(buckets) != 1 || buckets[0].Attempts != 12 || buckets[0].TotalTokens != 150 {
		t.Fatalf("usage replay was not idempotent: %+v err=%v", buckets, err)
	}
	aggregate, err := dataStore.AggregateUsage(ctx, domain.UsageFilter{
		InstanceID:   instance.ID,
		Layer:        domain.MeasurementUpstream,
		From:         bucketStart,
		To:           bucketStart.Add(24 * time.Hour),
		PreviousFrom: bucketStart.Add(-24 * time.Hour),
		PreviousTo:   bucketStart,
	})
	if err != nil {
		t.Fatalf("aggregate usage: %v", err)
	}
	if aggregate.Summaries[1].Attempts != 12 || len(aggregate.Sources) != 1 || aggregate.Sources[0].Current.Attempts != 12 || aggregate.Sources[0].MetricBuckets["attempts"] != 1 {
		t.Fatalf("unexpected usage aggregate: %+v", aggregate)
	}

	var activeLeases, collectionRuns int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collector_states WHERE instance_id = $1 AND lease_owner IS NOT NULL`, instance.ID).Scan(&activeLeases); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collection_runs WHERE instance_id = $1 AND stream IN ('resources', 'usage')`, instance.ID).Scan(&collectionRuns); err != nil {
		t.Fatal(err)
	}
	if activeLeases != 0 || collectionRuns < 6 {
		t.Fatalf("unexpected collector completion state: leases=%d runs=%d", activeLeases, collectionRuns)
	}
}

func TestPostgresUsageBreakdownAggregation(t *testing.T) {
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
	now := time.Now().UTC()
	newAPI := domain.Instance{
		ID: "91526ee8-d01b-44d9-9b8c-fddf51c647a1", Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge,
		Name: "NewAPI breakdown integration", BaseURL: "https://newapi-breakdown-integration.example.invalid", Enabled: true,
		VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60, Status: domain.HealthHealthy, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}
	newAPIModelOnly := domain.Instance{
		ID: "8b99e01d-9605-4ab0-a17f-77dc4c827a8a", Kind: domain.PlatformNewAPI, MeasurementLayer: domain.MeasurementEdge,
		Name: "NewAPI model-only breakdown integration", BaseURL: "https://newapi-model-only-breakdown-integration.example.invalid", Enabled: true,
		VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60, Status: domain.HealthHealthy, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}
	cpa := domain.Instance{
		ID: "28dfaf53-74f6-4344-88d8-b8a4238657ed", Kind: domain.PlatformCLIProxyAPI, MeasurementLayer: domain.MeasurementUpstream,
		Name: "CPA breakdown integration", BaseURL: "https://cpa-breakdown-integration.example.invalid", Enabled: true,
		VerifyTLS: true, TimeoutMS: 8000, CollectionIntervalS: 60, Status: domain.HealthHealthy, ConfigRevision: 1, CreatedAt: now, UpdatedAt: now,
	}
	for _, instance := range []domain.Instance{newAPI, newAPIModelOnly, cpa} {
		_ = dataStore.DeleteInstance(ctx, instance.ID)
		if _, err := dataStore.CreateInstance(ctx, instance, nil); err != nil {
			t.Fatalf("create %s: %v", instance.Name, err)
		}
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = dataStore.DeleteInstance(cleanupCtx, newAPI.ID)
		_ = dataStore.DeleteInstance(cleanupCtx, newAPIModelOnly.ID)
		_ = dataStore.DeleteInstance(cleanupCtx, cpa.ID)
	})
	current := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)
	previous := current.Add(-24 * time.Hour)
	resourceJob := claimIntegrationJob(t, ctx, dataStore, newAPI.ID, domain.CollectionStreamResources)
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job: resourceJob, Worker: resourceJob.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now,
		Resources: &domain.ResourceCollection{Kind: "channel", CollectedAt: now, Resources: []domain.ExternalResource{
			{Kind: "channel", ExternalID: "7", DisplayName: "Integrated channel", Status: "enabled", Attributes: map[string]any{"enabled": true}},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	usageJob := claimIntegrationJob(t, ctx, dataStore, newAPI.ID, domain.CollectionStreamUsage)
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job: usageJob, Worker: usageJob.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now,
		Usage: &domain.UsageCollection{CollectedAt: now, Buckets: []domain.UsageBucket{
			integrationNewAPIBreakdown(previous, 5), integrationNewAPIBreakdown(current, 12),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	usageJob = claimIntegrationJob(t, ctx, dataStore, newAPIModelOnly.ID, domain.CollectionStreamUsage)
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job: usageJob, Worker: usageJob.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now,
		Usage: &domain.UsageCollection{CollectedAt: now, Buckets: []domain.UsageBucket{
			integrationNewAPIModelOnlyBreakdown(current, 11),
		}},
	}); err != nil {
		t.Fatal(err)
	}
	usageJob = claimIntegrationJob(t, ctx, dataStore, cpa.ID, domain.CollectionStreamUsage)
	if err := dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job: usageJob, Worker: usageJob.LeaseOwner, StartedAt: now.Add(-time.Second), FinishedAt: now,
		Usage: &domain.UsageCollection{CollectedAt: now, Buckets: []domain.UsageBucket{
			integrationCPABreakdown(current, 9, 8, 1),
		}},
	}); err != nil {
		t.Fatal(err)
	}

	channel, err := dataStore.AggregateUsageBreakdown(ctx, domain.UsageBreakdownFilter{
		InstanceID: newAPI.ID, Layer: domain.MeasurementEdge, Dimension: "channel", Metric: "requests",
		From: current, To: current.Add(24 * time.Hour), PreviousFrom: previous, PreviousTo: current, Limit: 10,
	})
	if err != nil {
		t.Fatalf("aggregate channel breakdown: %v", err)
	}
	if channel.State != "available" || channel.TotalItems != 1 || channel.CurrentTotal.Requests != 12 || channel.Items[0].Label != "Integrated channel" || channel.Items[0].Previous.Requests != 5 {
		t.Fatalf("unexpected channel breakdown: %+v", channel)
	}
	if channel.Items[0].Key == "newapi-internal-source" {
		t.Fatal("breakdown exposed usage source key")
	}
	model, err := dataStore.AggregateUsageBreakdown(ctx, domain.UsageBreakdownFilter{
		InstanceID: newAPIModelOnly.ID, Layer: domain.MeasurementEdge, Dimension: "model", Metric: "requests",
		From: current, To: current.Add(24 * time.Hour), PreviousFrom: previous, PreviousTo: current, Limit: 10,
	})
	if err != nil {
		t.Fatalf("aggregate model-only model breakdown: %v", err)
	}
	if model.State != "available" || model.TotalItems != 1 || len(model.Items) != 1 || model.Items[0].Label != "gpt-5.1" || model.CurrentTotal.Requests != 11 {
		t.Fatalf("unexpected model-only model breakdown: %+v", model)
	}
	for _, dimension := range []string{"channel", "group"} {
		report, err := dataStore.AggregateUsageBreakdown(ctx, domain.UsageBreakdownFilter{
			InstanceID: newAPIModelOnly.ID, Layer: domain.MeasurementEdge, Dimension: dimension, Metric: "requests",
			From: current, To: current.Add(24 * time.Hour), PreviousFrom: previous, PreviousTo: current, Limit: 10,
		})
		if err != nil {
			t.Fatalf("aggregate model-only %s breakdown: %v", dimension, err)
		}
		if report.State != "supported_no_data" || report.TotalItems != 0 || len(report.Items) != 0 {
			t.Fatalf("unexpected model-only %s breakdown: %+v", dimension, report)
		}
	}
	provider, err := dataStore.AggregateUsageBreakdown(ctx, domain.UsageBreakdownFilter{
		InstanceID: cpa.ID, Layer: domain.MeasurementUpstream, Dimension: "provider", Metric: "attempts",
		From: current, To: current.Add(24 * time.Hour), PreviousFrom: previous, PreviousTo: current, Limit: 10,
	})
	if err != nil {
		t.Fatalf("aggregate provider breakdown: %v", err)
	}
	if provider.State != "available" || provider.CurrentTotal.Attempts != 9 || provider.Items[0].Label != "openai" || provider.Items[0].Current.Errors != 1 {
		t.Fatalf("unexpected provider breakdown: %+v", provider)
	}
}

func TestPostgresUsageDimensionSnapshotsReplaceAtomicallyAndClear(t *testing.T) {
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
	t.Cleanup(pool.Close)
	dataStore := NewPostgres(pool)
	instance := domain.Instance{
		ID:                  "46103754-aee3-494e-b219-8af90f1f6ab9",
		Kind:                domain.PlatformNewAPI,
		MeasurementLayer:    domain.MeasurementEdge,
		Name:                "NewAPI usage snapshot integration",
		BaseURL:             "https://newapi-snapshot-integration.example.invalid",
		Enabled:             true,
		VerifyTLS:           true,
		TimeoutMS:           8000,
		CollectionIntervalS: 60,
		Status:              domain.HealthHealthy,
		ConfigRevision:      1,
		CreatedAt:           time.Now().UTC(),
		UpdatedAt:           time.Now().UTC(),
	}
	_ = dataStore.DeleteInstance(ctx, instance.ID)
	if _, err := dataStore.CreateInstance(ctx, instance, nil); err != nil {
		t.Fatalf("create instance: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = dataStore.DeleteInstance(cleanupCtx, instance.ID)
	})

	day := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)
	snapshotRanges := []domain.UsageSnapshotRange{{
		SourceStream: replaceableUsageSnapshotStream,
		From:         day,
		To:           day.Add(24 * time.Hour),
	}}
	primary := memoryNewAPIDailyBucket(day, 10)
	if err := completePostgresUsageCollection(ctx, pool, dataStore, instance, "snapshot-a", domain.UsageCollection{
		Buckets: []domain.UsageBucket{
			primary,
			memoryNewAPIDimensionBucket(day, "pg-dimension-a", "model-a", 10),
		},
		SnapshotRanges: snapshotRanges,
		CollectedAt:    day.Add(12 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := completePostgresUsageCollection(ctx, pool, dataStore, instance, "snapshot-b", domain.UsageCollection{
		Buckets: []domain.UsageBucket{
			primary,
			memoryNewAPIDimensionBucket(day, "pg-dimension-b", "model-b", 10),
		},
		SnapshotRanges: snapshotRanges,
		CollectedAt:    day.Add(13 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	assertPostgresUsageSnapshot(t, ctx, dataStore, instance.ID, day, "model-b", 2)

	invalid := memoryNewAPIDimensionBucket(day, "pg-invalid-dimension", "model-invalid", 10)
	invalid.MeasurementLayer = ""
	err = completePostgresUsageCollection(ctx, pool, dataStore, instance, "snapshot-invalid", domain.UsageCollection{
		Buckets:        []domain.UsageBucket{invalid},
		SnapshotRanges: snapshotRanges,
		CollectedAt:    day.Add(14 * time.Hour),
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected invalid snapshot upsert to fail, got %v", err)
	}
	assertPostgresUsageSnapshot(t, ctx, dataStore, instance.ID, day, "model-b", 2)

	if err := completePostgresUsageCollection(ctx, pool, dataStore, instance, "snapshot-empty", domain.UsageCollection{
		Buckets:        []domain.UsageBucket{primary},
		SnapshotRanges: snapshotRanges,
		CollectedAt:    day.Add(15 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	buckets, err := dataStore.ListUsageBuckets(ctx, domain.UsageFilter{
		InstanceID: instance.ID,
		From:       day,
		To:         day.Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(buckets) != 1 || buckets[0].SourceStream != domain.CollectionStreamUsage || buckets[0].Requests != 10 {
		t.Fatalf("empty snapshot did not preserve only the daily total: %+v", buckets)
	}
	breakdown, err := dataStore.AggregateUsageBreakdown(ctx, domain.UsageBreakdownFilter{
		InstanceID:   instance.ID,
		Layer:        domain.MeasurementEdge,
		Dimension:    "model",
		Metric:       "requests",
		From:         day,
		To:           day.Add(24 * time.Hour),
		PreviousFrom: day.Add(-24 * time.Hour),
		PreviousTo:   day,
		Limit:        10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if breakdown.State != "supported_no_data" || breakdown.TotalItems != 0 {
		t.Fatalf("empty snapshot left PostgreSQL breakdown data: %+v", breakdown)
	}
}

func completePostgresUsageCollection(
	ctx context.Context,
	pool *pgxpool.Pool,
	dataStore *Postgres,
	instance domain.Instance,
	worker string,
	collection domain.UsageCollection,
) error {
	leaseOwner := "usage-snapshot-integration:" + worker
	if _, err := pool.Exec(ctx, `
		UPDATE collector_states
		SET lease_owner = $3,
			lease_until = now() + interval '1 minute'
		WHERE instance_id = $1
		  AND stream = $2`, instance.ID, domain.CollectionStreamUsage, leaseOwner); err != nil {
		return err
	}
	now := time.Now().UTC()
	return dataStore.CompleteDataCollection(ctx, domain.DataCollectionCompletion{
		Job: domain.CollectionJob{
			InstanceID:             instance.ID,
			Stream:                 domain.CollectionStreamUsage,
			ExpectedConfigRevision: instance.ConfigRevision,
			LeaseOwner:             leaseOwner,
		},
		Worker:     leaseOwner,
		StartedAt:  now.Add(-time.Second),
		FinishedAt: now,
		Usage:      &collection,
	})
}

func assertPostgresUsageSnapshot(t *testing.T, ctx context.Context, dataStore *Postgres, instanceID string, day time.Time, expectedModel string, expectedBucketCount int) {
	t.Helper()
	buckets, err := dataStore.ListUsageBuckets(ctx, domain.UsageFilter{
		InstanceID: instanceID,
		From:       day,
		To:         day.Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(buckets) != expectedBucketCount {
		t.Fatalf("unexpected PostgreSQL snapshot buckets: %+v", buckets)
	}
	for _, bucket := range buckets {
		if bucket.SourceStream == replaceableUsageSnapshotStream && bucket.Model != expectedModel {
			t.Fatalf("stale PostgreSQL dimension survived snapshot replacement: %+v", bucket)
		}
	}
	report, err := dataStore.AggregateUsage(ctx, domain.UsageFilter{
		InstanceID:   instanceID,
		Layer:        domain.MeasurementEdge,
		From:         day,
		To:           day.Add(24 * time.Hour),
		PreviousFrom: day.Add(-24 * time.Hour),
		PreviousTo:   day,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Summaries[0].Requests != 10 {
		t.Fatalf("PostgreSQL headline double-counted dimensions: %+v", report.Summaries)
	}
	breakdown, err := dataStore.AggregateUsageBreakdown(ctx, domain.UsageBreakdownFilter{
		InstanceID:   instanceID,
		Layer:        domain.MeasurementEdge,
		Dimension:    "model",
		Metric:       "requests",
		From:         day,
		To:           day.Add(24 * time.Hour),
		PreviousFrom: day.Add(-24 * time.Hour),
		PreviousTo:   day,
		Limit:        10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if breakdown.State != "available" || breakdown.TotalItems != 1 || breakdown.Items[0].Label != expectedModel || breakdown.CurrentTotal.Requests != 10 {
		t.Fatalf("unexpected PostgreSQL model snapshot: %+v", breakdown)
	}
}

func integrationNewAPIBreakdown(start time.Time, requests int64) domain.UsageBucket {
	return domain.UsageBucket{
		MeasurementLayer: domain.MeasurementEdge, SourceStream: "usage_dimensions", SourceKey: "newapi-internal-source:" + start.Format("2006-01-02"),
		BucketStart: start, BucketEnd: start.Add(24 * time.Hour), Model: "gpt-5", Requests: requests,
		TotalTokens: requests * 100, CostMicrounits: requests * 10_000, Currency: "USD",
		SourceNativeUnits: map[string]any{}, AvailableMetrics: []string{"requests", "successes", "total_tokens", "cost_microunits"},
		QualityFlags: map[string]any{}, Dimensions: map[string]any{"channelExternalId": "7", "group": "paid", "breakdown": true},
	}
}

func integrationNewAPIModelOnlyBreakdown(start time.Time, requests int64) domain.UsageBucket {
	return domain.UsageBucket{
		MeasurementLayer: domain.MeasurementEdge, SourceStream: "usage_dimensions", SourceKey: "newapi-model-only-internal-source:" + start.Format("2006-01-02"),
		BucketStart: start, BucketEnd: start.Add(24 * time.Hour), Model: "gpt-5.1", Requests: requests,
		TotalTokens: requests * 100, CostMicrounits: requests * 10_000, Currency: "USD",
		SourceNativeUnits: map[string]any{}, AvailableMetrics: []string{"requests", "successes", "total_tokens", "cost_microunits"},
		QualityFlags: map[string]any{}, Dimensions: map[string]any{"channelExternalId": "0", "group": "", "breakdown": true},
	}
}

func integrationCPABreakdown(start time.Time, attempts, successes, failures int64) domain.UsageBucket {
	return domain.UsageBucket{
		MeasurementLayer: domain.MeasurementUpstream, SourceStream: "cliproxyapi_api_key_usage", SourceKey: "cpa-internal-source:" + start.Format(time.RFC3339),
		BucketStart: start, BucketEnd: start.Add(10 * time.Minute), Attempts: attempts, Successes: successes, Errors: failures,
		SourceNativeUnits: map[string]any{}, AvailableMetrics: []string{"attempts", "successes", "errors"}, QualityFlags: map[string]any{},
		Dimensions: map[string]any{"provider": "openai", "upstreamHost": "api.openai.com", "apiKeyFingerprint": "deadbeefcafebabe"},
	}
}

func claimIntegrationJob(t *testing.T, ctx context.Context, dataStore *Postgres, instanceID, stream string) domain.CollectionJob {
	t.Helper()
	if err := dataStore.ScheduleCollections(ctx, instanceID, []string{stream}, time.Unix(1, 0).UTC()); err != nil {
		t.Fatalf("schedule %s: %v", stream, err)
	}
	jobs, err := dataStore.ClaimCollectionJobs(ctx, "collection-integration", 1, 90*time.Second)
	if err != nil {
		t.Fatalf("claim %s: %v", stream, err)
	}
	if len(jobs) != 1 || jobs[0].Stream != stream {
		t.Fatalf("unexpected claimed %s job: %+v", stream, jobs)
	}
	return jobs[0]
}
