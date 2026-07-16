package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Sen62455/relayctl/internal/domain"
)

func TestMemoryUsageDimensionSnapshotReplacesAndClearsStaleBuckets(t *testing.T) {
	dataStore := NewMemory()
	instance := domain.Instance{
		ID:                  "newapi-snapshot-test",
		Kind:                domain.PlatformNewAPI,
		MeasurementLayer:    domain.MeasurementEdge,
		Name:                "NewAPI snapshot test",
		BaseURL:             "https://newapi-snapshot.example.test",
		Enabled:             true,
		VerifyTLS:           true,
		TimeoutMS:           8000,
		CollectionIntervalS: 60,
	}
	created, err := dataStore.CreateInstance(context.Background(), instance, nil)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)
	snapshot := []domain.UsageSnapshotRange{{
		SourceStream: replaceableUsageSnapshotStream,
		From:         day,
		To:           day.Add(24 * time.Hour),
	}}

	completeMemoryUsageCollection(t, dataStore, created, "snapshot-a", domain.UsageCollection{
		Buckets: []domain.UsageBucket{
			memoryNewAPIDailyBucket(day, 10),
			memoryNewAPIDimensionBucket(day, "dimension-a", "model-a", 10),
		},
		SnapshotRanges: snapshot,
		CollectedAt:    day.Add(12 * time.Hour),
	})
	completeMemoryUsageCollection(t, dataStore, created, "snapshot-b", domain.UsageCollection{
		Buckets: []domain.UsageBucket{
			memoryNewAPIDailyBucket(day, 10),
			memoryNewAPIDimensionBucket(day, "dimension-b", "model-b", 10),
		},
		SnapshotRanges: snapshot,
		CollectedAt:    day.Add(13 * time.Hour),
	})

	buckets, err := dataStore.ListUsageBuckets(context.Background(), domain.UsageFilter{
		InstanceID: created.ID,
		From:       day,
		To:         day.Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(buckets) != 2 {
		t.Fatalf("expected one daily and one replaced dimension bucket, got %+v", buckets)
	}
	for _, bucket := range buckets {
		if bucket.SourceKey == "dimension-a" || bucket.Model == "model-a" {
			t.Fatalf("stale dimension bucket survived replacement: %+v", bucket)
		}
	}
	report, err := dataStore.AggregateUsage(context.Background(), domain.UsageFilter{
		InstanceID:   created.ID,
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
		t.Fatalf("dimension bucket was double-counted in daily usage: %+v", report.Summaries)
	}
	breakdown, err := dataStore.AggregateUsageBreakdown(context.Background(), domain.UsageBreakdownFilter{
		InstanceID:   created.ID,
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
	if breakdown.State != "available" || breakdown.TotalItems != 1 || breakdown.Items[0].Label != "model-b" || breakdown.CurrentTotal.Requests != 10 {
		t.Fatalf("unexpected replaced model breakdown: %+v", breakdown)
	}

	completeMemoryUsageCollection(t, dataStore, created, "snapshot-empty", domain.UsageCollection{
		Buckets:        []domain.UsageBucket{memoryNewAPIDailyBucket(day, 10)},
		SnapshotRanges: snapshot,
		CollectedAt:    day.Add(14 * time.Hour),
	})
	buckets, err = dataStore.ListUsageBuckets(context.Background(), domain.UsageFilter{
		InstanceID: created.ID,
		From:       day,
		To:         day.Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(buckets) != 1 || buckets[0].SourceStream != domain.CollectionStreamUsage || buckets[0].Requests != 10 {
		t.Fatalf("empty dimension snapshot did not preserve only the daily total: %+v", buckets)
	}
	breakdown, err = dataStore.AggregateUsageBreakdown(context.Background(), domain.UsageBreakdownFilter{
		InstanceID:   created.ID,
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
		t.Fatalf("empty dimension snapshot left breakdown data: %+v", breakdown)
	}
}

func TestUsageSnapshotsAreAllowlistedAndDoNotChangeCPAMaxMerge(t *testing.T) {
	_, err := prepareUsageSnapshotPlans(domain.UsageCollection{SnapshotRanges: []domain.UsageSnapshotRange{{
		SourceStream: "cliproxyapi_api_key_usage",
		From:         time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		To:           time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC),
	}}})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected non-dimensional snapshot stream to be rejected, got %v", err)
	}

	dataStore := NewMemory()
	instance, err := dataStore.CreateInstance(context.Background(), domain.Instance{
		ID:                  "cpa-snapshot-test",
		Kind:                domain.PlatformCLIProxyAPI,
		MeasurementLayer:    domain.MeasurementUpstream,
		Name:                "CPA snapshot test",
		BaseURL:             "https://cpa-snapshot.example.test",
		Enabled:             true,
		VerifyTLS:           true,
		TimeoutMS:           8000,
		CollectionIntervalS: 60,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)
	cpaBucket := domain.UsageBucket{
		MeasurementLayer:  domain.MeasurementUpstream,
		SourceStream:      "cliproxyapi_api_key_usage",
		SourceKey:         "stable-cpa-key",
		BucketStart:       start,
		BucketEnd:         start.Add(10 * time.Minute),
		Attempts:          10,
		Successes:         9,
		Errors:            1,
		AvailableMetrics:  []string{"attempts", "successes", "errors"},
		SourceNativeUnits: map[string]any{},
		QualityFlags:      map[string]any{},
		Dimensions:        map[string]any{"provider": "openai"},
		MergeMaxCounters:  true,
	}
	completeMemoryUsageCollection(t, dataStore, instance, "cpa-high", domain.UsageCollection{Buckets: []domain.UsageBucket{cpaBucket}, CollectedAt: start})
	cpaBucket.Attempts = 4
	cpaBucket.Successes = 4
	cpaBucket.Errors = 0
	completeMemoryUsageCollection(t, dataStore, instance, "cpa-lower-replay", domain.UsageCollection{Buckets: []domain.UsageBucket{cpaBucket}, CollectedAt: start.Add(time.Hour)})
	buckets, err := dataStore.ListUsageBuckets(context.Background(), domain.UsageFilter{
		InstanceID: instance.ID,
		From:       start,
		To:         start.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(buckets) != 1 || buckets[0].Attempts != 10 || buckets[0].Successes != 9 || buckets[0].Errors != 1 {
		t.Fatalf("snapshot support changed CPA max-counter merge: %+v", buckets)
	}
}

func completeMemoryUsageCollection(t *testing.T, dataStore *Memory, instance domain.Instance, worker string, collection domain.UsageCollection) {
	t.Helper()
	now := time.Now().UTC()
	dataStore.mu.Lock()
	state := dataStore.collectors[collectorKey(instance.ID, domain.CollectionStreamUsage)]
	state.leaseOwner = worker
	state.leaseUntil = now.Add(time.Minute)
	dataStore.collectors[collectorKey(instance.ID, domain.CollectionStreamUsage)] = state
	dataStore.mu.Unlock()
	if err := dataStore.CompleteDataCollection(context.Background(), domain.DataCollectionCompletion{
		Job: domain.CollectionJob{
			InstanceID:             instance.ID,
			Stream:                 domain.CollectionStreamUsage,
			ExpectedConfigRevision: instance.ConfigRevision,
			LeaseOwner:             worker,
		},
		Worker:     worker,
		StartedAt:  now.Add(-time.Second),
		FinishedAt: now,
		Usage:      &collection,
	}); err != nil {
		t.Fatal(err)
	}
}

func memoryNewAPIDailyBucket(day time.Time, requests int64) domain.UsageBucket {
	return domain.UsageBucket{
		MeasurementLayer:  domain.MeasurementEdge,
		SourceStream:      domain.CollectionStreamUsage,
		SourceKey:         day.Format("2006-01-02"),
		BucketStart:       day,
		BucketEnd:         day.Add(24 * time.Hour),
		Requests:          requests,
		Successes:         requests,
		TotalTokens:       requests * 100,
		CostMicrounits:    requests * 10_000,
		Currency:          "USD",
		SourceNativeUnits: map[string]any{},
		AvailableMetrics:  []string{"requests", "successes", "total_tokens", "cost_microunits"},
		QualityFlags:      map[string]any{},
		Dimensions:        map[string]any{"provider": "newapi", "granularity": "day"},
	}
}

func memoryNewAPIDimensionBucket(day time.Time, sourceKey, model string, requests int64) domain.UsageBucket {
	return domain.UsageBucket{
		MeasurementLayer:  domain.MeasurementEdge,
		SourceStream:      replaceableUsageSnapshotStream,
		SourceKey:         sourceKey,
		BucketStart:       day,
		BucketEnd:         day.Add(24 * time.Hour),
		Model:             model,
		Requests:          requests,
		Successes:         requests,
		TotalTokens:       requests * 100,
		CostMicrounits:    requests * 10_000,
		Currency:          "USD",
		SourceNativeUnits: map[string]any{},
		AvailableMetrics:  []string{"requests", "successes", "total_tokens", "cost_microunits"},
		QualityFlags:      map[string]any{},
		Dimensions:        map[string]any{"provider": "newapi", "granularity": "day", "breakdown": true},
	}
}
